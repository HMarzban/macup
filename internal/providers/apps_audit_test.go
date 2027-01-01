package providers

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const testAppcastURL = "https://updates.example.com/appcast.xml"

// auditApp writes one app into the temporary ~/Applications and runs the audit
// against feeds, returning that app's row.
func auditApp(t *testing.T, name, shortVer, buildVer string, feeds map[string]string) state.UnmanagedApp {
	t.Helper()
	home := isolateEcosystemEnv(t)
	return auditAppIn(t, home, name, shortVer, buildVer, feeds)
}

func auditAppIn(t *testing.T, home, name, shortVer, buildVer string, feeds map[string]string) state.UnmanagedApp {
	t.Helper()
	cfg := testIsolatedConfig(t)
	writeAuditPlist(t, filepath.Join(home, "Applications", name+".app"), shortVer, buildVer)
	apps := scanUnmanagedAppsWithFeeds(t.Context(), emptyRunner(), cfg, nil, true, jsonFeeds(feeds))
	i := slices.IndexFunc(apps, func(a state.UnmanagedApp) bool { return a.Name == name })
	if i < 0 {
		t.Fatalf("%s not listed", name)
	}
	return apps[i]
}

func writeAuditPlist(t *testing.T, appPath, shortVer, buildVer string) {
	t.Helper()
	build := ""
	if buildVer != "" {
		build = "<key>CFBundleVersion</key><string>" + buildVer + "</string>"
	}
	mkFile(t, filepath.Join(appPath, "Contents", "Info.plist"), `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>test.macup.`+filepath.Base(appPath)+`</string>
<key>CFBundleShortVersionString</key><string>`+shortVer+`</string>`+build+`
<key>SUFeedURL</key><string>`+testAppcastURL+`</string>
</dict></plist>`, 0o644)
}

func appcast(items ...string) string {
	out := `<?xml version="1.0" encoding="utf-8"?><rss version="2.0" xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle"><channel>`
	for _, it := range items {
		out += "<item>" + it + "</item>"
	}
	return out + "</channel></rss>"
}

func enclosure(short, build string) string {
	return `<enclosure url="https://updates.example.com/a.zip" sparkle:shortVersionString="` + short + `" sparkle:version="` + build + `"/>`
}

// A root-owned app is not evidence of MDM; it still has to be version-checked.
func TestRootOwnedAppIsCheckedAndLabelledNeedsAdmin(t *testing.T) {
	old := appNeedsAdmin
	appNeedsAdmin = func(p string) bool { return filepath.Base(p) == "Owned.app" }
	t.Cleanup(func() { appNeedsAdmin = old })

	a := auditApp(t, "Owned", "1.0", "100", map[string]string{testAppcastURL: appcast(enclosure("2.0", "200"))})
	if a.MDMManaged || a.UpdateSource == "mdm" {
		t.Errorf("root ownership reported as MDM: %+v", a)
	}
	if !a.NeedsAdmin {
		t.Errorf("want NeedsAdmin: %+v", a)
	}
	if !a.Outdated || a.Latest != "2.0" {
		t.Errorf("update not checked: %+v", a)
	}
	if a.HomebrewCask != "" {
		t.Errorf("a root-owned app must not be offered for adoption: %q", a.HomebrewCask)
	}
}

func TestSparkleSkipsBetaForeignAndTooNewItems(t *testing.T) {
	mac := `<sparkle:minimumSystemVersion>12.0</sparkle:minimumSystemVersion>` + enclosure("2.0", "200")
	for name, item := range map[string]string{
		"beta channel":        `<sparkle:channel>beta</sparkle:channel>` + enclosure("3.0", "300"),
		"Windows build":       `<enclosure url="https://updates.example.com/w.exe" sparkle:os="windows" sparkle:shortVersionString="3.0" sparkle:version="300"/>`,
		"macOS past its last": `<sparkle:maximumSystemVersion>14.9</sparkle:maximumSystemVersion>` + enclosure("3.0", "300"),
		"macOS too old":       `<sparkle:minimumSystemVersion>99.0</sparkle:minimumSystemVersion>` + enclosure("3.0", "300"),
	} {
		t.Run(name, func(t *testing.T) {
			ver := parseSparkleRelease([]byte(appcast(item, mac)), "15.2").Version
			if ver != "2.0" {
				t.Errorf("version = %q, want the macOS stable release 2.0", ver)
			}
		})
	}
	both := `<enclosure url="https://updates.example.com/a.zip" sparkle:shortVersionString="4.0" sparkle:version="400"/>` +
		`<enclosure url="https://updates.example.com/w.exe" sparkle:os="windows" sparkle:shortVersionString="9.0" sparkle:version="900"/>`
	rel := parseSparkleRelease([]byte(appcast(both)), "15.2")
	ver, dl := rel.Version, rel.DownloadURL
	if ver != "4.0" || dl != "https://updates.example.com/a.zip" {
		t.Errorf("got %q %q, want the macOS enclosure", ver, dl)
	}
}

// Sparkle's sparkle:version is the build number; it is compared with
// CFBundleVersion, never with the marketing version.
func TestSparkleComparesBuildNumbersWithCFBundleVersion(t *testing.T) {
	buildOnly := `<enclosure url="https://updates.example.com/a.zip" sparkle:version="4022"/>`
	for name, c := range map[string]struct {
		build, item, latest string
		outdated            bool
	}{
		"build-only feed, same build":   {"4022", buildOnly, "3.2", false},
		"build-only feed, older build":  {"4021", buildOnly, "3.2 (4022)", true},
		"rebuild of the same version":   {"4021", enclosure("3.2", "4022"), "3.2 (4022)", true},
		"new marketing version":         {"4021", enclosure("3.3", "4100"), "3.3", true},
		"installed is newer than feed":  {"4200", enclosure("3.3", "4100"), "3.2", false},
		"no installed build to compare": {"", enclosure("3.3", "4100"), "3.3", true},
	} {
		t.Run(name, func(t *testing.T) {
			a := auditApp(t, "Built", "3.2", c.build, map[string]string{testAppcastURL: appcast(c.item)})
			if a.Outdated != c.outdated || a.Latest != c.latest {
				t.Errorf("outdated = %v latest = %q, want %v %q", a.Outdated, a.Latest, c.outdated, c.latest)
			}
		})
	}
}

// A feed that stops answering must not erase the update already found.
func TestFailedFeedKeepsTheLastKnownUpdate(t *testing.T) {
	home := isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	writeAuditPlist(t, filepath.Join(home, "Applications", "Flaky.app"), "1.0", "100")
	scan := func(feeds map[string]string) state.UnmanagedApp {
		apps := scanUnmanagedAppsWithFeeds(t.Context(), emptyRunner(), cfg, nil, true, writableFeeds(feeds))
		i := slices.IndexFunc(apps, func(a state.UnmanagedApp) bool { return a.Name == "Flaky" })
		if i < 0 {
			t.Fatal("Flaky not listed")
		}
		return apps[i]
	}
	if a := scan(map[string]string{testAppcastURL: appcast(enclosure("2.0", "200"))}); !a.Outdated || a.CheckFailed {
		t.Fatalf("first scan: %+v", a)
	}
	expireFeedCache(t, feedCachePathForConfig(cfg))

	for name, feeds := range map[string]map[string]string{
		"feed gone":  nil,
		"not a feed": {testAppcastURL: "<html>maintenance</html>"},
	} {
		a := scan(feeds)
		if !a.Outdated || a.Latest != "2.0" || !a.CheckFailed {
			t.Errorf("%s: outdated=%v latest=%q failed=%v, want the stale 2.0 marked failed", name, a.Outdated, a.Latest, a.CheckFailed)
		}
	}
}

func expireFeedCache(t *testing.T, path string) {
	t.Helper()
	fc := LoadFeedCache(path)
	if len(fc.entries) == 0 {
		t.Fatalf("no feed cache at %s", path)
	}
	for url, e := range fc.entries {
		e.CheckedAt = e.CheckedAt.Add(-2 * feedCacheTTL)
		fc.Put(url, e)
	}
	if err := fc.Save(); err != nil {
		t.Fatal(err)
	}
}

func TestAppsAuditSaysWhenFeedsCouldNotBeChecked(t *testing.T) {
	home := isolateEcosystemEnv(t)
	writeAuditPlist(t, filepath.Join(home, "Applications", "Flaky.app"), "1.0", "100")
	cfg := testIsolatedConfig(t)
	cfg.AuditUnmanagedApps, cfg.CheckSparkleUpdates = true, true
	rec := execStepWithNeutralDir(t, appsAuditStep(nil), cfg, emptyRunner(), true, "")
	// The scan also reads the host's /Applications, so the count, and with it
	// singular or plural, depends on the machine.
	text := recordText(rec)
	if !strings.Contains(text, "app update feed") || !strings.Contains(text, "could not be checked") {
		t.Errorf("failed feeds are not reported:\n%s", text)
	}
}

// Casks often append the build to the version: 1.2.3 (456) is cask 1.2.3.456.
func TestCaskVersionWithAppendedBuildIsNotAnUpdate(t *testing.T) {
	for _, c := range []struct {
		short, build, cask string
		outdated           bool
	}{
		{"1.2.3", "456", "1.2.3.456", false},
		{"1.2.3", "455", "1.2.3.456", true},
		{"1.2.3", "456", "1.2.4.456", true},
		{"1.2", "3", "1.2.3", true}, // a two-part version may gain a real patch number
	} {
		u := state.UnmanagedApp{Name: "B", Version: c.short}
		cat := &Brew7Catalog{Casks: map[string]Brew7CaskMeta{"b": {Version: c.cask}}}
		populateUnmanagedAppLatest(t.Context(), nil, nil, nil, cat, t.TempDir(), "15.0", "b", false,
			plistMeta{ShortVersion: c.short, BuildVersion: c.build}, false, &u)
		if u.Outdated != c.outdated {
			t.Errorf("%s (%s) vs cask %s: outdated = %v, want %v", c.short, c.build, c.cask, u.Outdated, c.outdated)
		}
	}
}

// Toolbox also ships Android Studio, whose bundle ID is Google's.
func TestToolboxAndroidStudioIsToolboxOwned(t *testing.T) {
	home := isolateEcosystemEnv(t)
	app := filepath.Join(home, "Applications", "Android Studio.app")
	for _, id := range []string{"com.google.android.studio", "com.google.android.studio-EAP"} {
		if !isJetBrainsToolboxApp(app, id, home, true) {
			t.Errorf("%s under ~/Applications with Toolbox installed is Toolbox-owned", id)
		}
	}
	if isJetBrainsToolboxApp("/Applications/Android Studio.app", "com.google.android.studio", home, true) {
		t.Error("a standalone Android Studio in /Applications is not Toolbox-owned")
	}
	if isJetBrainsToolboxApp(app, "com.google.Chrome", home, true) {
		t.Error("another Google app is not Toolbox-owned")
	}
}

// Appcasts that append each release put the newest item last.
func TestLongOrLargeAppcastIsReadToTheEnd(t *testing.T) {
	old := make([]string, 0, 400)
	for i := range 400 {
		old = append(old, enclosure("1."+strconv.Itoa(i), strconv.Itoa(100+i)))
	}
	notes := `<description>` + strings.Repeat("x", 100<<10) + `</description>`
	large := make([]string, 0, 32)
	for i := range 30 {
		large = append(large, notes+enclosure("1."+strconv.Itoa(i), strconv.Itoa(100+i)))
	}
	for name, items := range map[string][]string{"400 items": old, "3 MiB": large} {
		t.Run(name, func(t *testing.T) {
			feed := appcast(append(items, enclosure("9.0", "9000"))...)
			a := auditApp(t, "Long", "1.0", "100", map[string]string{testAppcastURL: feed})
			if a.Latest != "9.0" || !a.Outdated || a.CheckFailed {
				t.Errorf("latest=%q outdated=%v failed=%v, want 9.0 from the last item", a.Latest, a.Outdated, a.CheckFailed)
			}
		})
	}
}

// An entry written by an older parser must not survive a 304.
func TestFeedCacheFromAnOlderParserIsReadAgain(t *testing.T) {
	const feedURL = "https://updates.example.com/appcast.xml"
	client := feedTestClient(t, feedURL, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Modified-Since") != "" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(appcast(enclosure("2.0", "200"), `<sparkle:channel>beta</sparkle:channel>`+enclosure("3.0", "300"))))
	})
	path := filepath.Join(t.TempDir(), "feeds.json")
	old, err := json.Marshal(map[string]FeedCacheEntry{feedURL: {ETag: `"old"`, Latest: "3.0", Build: "300", CheckedAt: time.Now()}})
	if err != nil {
		t.Fatal(err)
	}
	mkFile(t, path, string(old), 0o600)
	rel, ok, failed := fetchSparkleLatestCached(t.Context(), runner.NewFeedClient(runner.FeedClientOptions{HTTPClient: client}), LoadFeedCache(path), feedURL, "15.2")
	if !ok || failed || rel.Version != "2.0" {
		t.Fatalf("release = %+v ok=%v failed=%v, want 2.0 parsed again", rel, ok, failed)
	}
}
