package providers

import (
	"slices"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/automate"
)

func TestLoadHomebrewCaskMapsSkipsDisabled(t *testing.T) {
	cat := &Brew7Catalog{
		Casks: map[string]Brew7CaskMeta{
			"muse": {
				Token:         "muse",
				AppNames:      []string{"Muse.app"},
				QuitBundleIDs: []string{"com.museapp.Muse"},
				Disabled:      true,
				DisableDate:   "2026-10-01",
			},
			// Shorter disabled cask sharing an .app and BundleID with a longer live cask
			"app": {
				Token:         "app",
				AppNames:      []string{"Shared.app"},
				QuitBundleIDs: []string{"com.example.shared"},
				Disabled:      true,
				DisableDate:   "2026-08-01",
			},
			"shared-desktop": {
				Token:         "shared-desktop",
				AppNames:      []string{"Shared.app"},
				QuitBundleIDs: []string{"com.example.shared"},
				Disabled:      false,
			},
			// Shorter disabled cask sharing an .app and BundleID with a live variant
			"foo": {
				Token:         "foo",
				AppNames:      []string{"Foo.app"},
				QuitBundleIDs: []string{"com.example.foo"},
				Disabled:      true,
			},
			"foo-beta": {
				Token:         "foo-beta",
				AppNames:      []string{"Foo.app"},
				QuitBundleIDs: []string{"com.example.foo"},
				Disabled:      false,
			},
		},
	}

	// Repeat to verify independence from Go map iteration order.
	for range 20 {
		byApp, byBundle := loadHomebrewCaskMapsFrom(cat)

		if tok, ok := byApp["muse.app"]; ok {
			t.Fatalf("disabled cask muse must not be mapped in byApp, got %q", tok)
		}
		if tok, ok := byBundle["com.museapp.muse"]; ok {
			t.Fatalf("disabled cask muse must not be mapped in byBundle, got %q", tok)
		}
		if got := byApp["shared.app"]; got != "shared-desktop" {
			t.Fatalf("expected live longer cask shared-desktop to win over disabled app, got %q", got)
		}
		if got := byBundle["com.example.shared"]; got != "shared-desktop" {
			t.Fatalf("expected live longer cask shared-desktop in byBundle, got %q", got)
		}
		if got := byApp["foo.app"]; got != "foo-beta" {
			t.Fatalf("expected live variant foo-beta to win over disabled foo, got %q", got)
		}
		if got := byBundle["com.example.foo"]; got != "foo-beta" {
			t.Fatalf("expected live variant foo-beta in byBundle, got %q", got)
		}
	}

	// End-to-end with ParseBrew7CatalogSections: past disable_args skipped, future disable_args kept.
	casksJSON := []byte(`{
		"muse": {
			"raw_artifacts": [[":app", ["Muse.app"]], [":uninstall", {":quit": "com.museapp.Muse"}]],
			"disable_args": {":date": "2026-10-01", ":because": "requires a signed download URL"}
		},
		"future-disabled": {
			"raw_artifacts": [[":app", ["Future.app"]]],
			"disable_args": {":date": "2030-01-01", ":because": ":unmaintained"}
		}
	}`)
	parsed := ParseBrew7CatalogSections(casksJSON, []byte(`{}`), "2026-12-02")
	byApp, byBundle := loadHomebrewCaskMapsFrom(parsed)
	if _, ok := byApp["muse.app"]; ok {
		t.Fatal("expected parsed past-disabled muse.app to be excluded")
	}
	if _, ok := byBundle["com.museapp.muse"]; ok {
		t.Fatal("expected parsed past-disabled muse bundle ID to be excluded")
	}
	if got := byApp["future.app"]; got != "future-disabled" {
		t.Fatalf("expected future-disabled cask to remain mapped until its disable date, got %q", got)
	}
}

func TestParseRunningAppsPSIgnoresPlugInsAndXPCServices(t *testing.T) {
	ps := strings.Join([]string{
		"/Applications/Cursor.app/Contents/MacOS/Cursor",
		"/Applications/Slack.app/Contents/Frameworks/Slack Helper.app/Contents/MacOS/Slack Helper",
		"/Applications/CleanMyMac_5.app/Contents/PlugIns/CleanMyMac_5_FinderSyncExtension.appex/Contents/MacOS/CleanMyMac_5_FinderSyncExtension",
		"/Applications/Dropbox.app/Contents/PlugIns/garcon.appex/Contents/MacOS/garcon",
		"/Applications/1Password.app/Contents/XPCServices/com.1password.Helper.xpc/Contents/MacOS/Helper",
		"/Applications/MixedCase.APP/Contents/PlugIns/Widget.appex/Contents/MacOS/Widget",
		"/usr/libexec/logd",
	}, "\n")

	m := automate.ParseRunningApps(ps)
	if !m.IsRunning("Cursor.app") {
		t.Fatalf("expected cursor.app detected, got %+v", m)
	}
	if !m.IsRunning("Slack.app") {
		t.Fatalf("expected slack.app (Contents/Frameworks helper) detected, got %+v", m)
	}
	for _, ignored := range []string{"cleanmymac_5.app", "dropbox.app", "1password.app", "mixedcase.app", "slack helper.app"} {
		if m.IsRunning(ignored) {
			t.Fatalf("expected %q NOT to be flagged as running, got %+v", ignored, m)
		}
	}
}

func TestBrewDisabledErrorDetectionAndTriage(t *testing.T) {
	museOut := "Error: muse: Cask 'muse' has been disabled because it requires a signed download URL, which is not supported by Homebrew\n! It was disabled on 2026-10-01."

	if !automate.IsBrewDisabledError(museOut) {
		t.Fatal("expected IsBrewDisabledError to return true for real muse Homebrew output")
	}
	if automate.IsBrewDisabledError("Error: Cask 'muse' is not installed.") {
		t.Fatal("expected IsBrewDisabledError to return false for unrelated error")
	}

	summary := automate.ExtractBrewDisabledSummary("muse", museOut)
	if strings.ContainsAny(summary, "\r\n") {
		t.Fatalf("expected single-line summary, got %q", summary)
	}
	for _, wantSub := range []string{"muse", "disabled", "Homebrew", "2026-10-01", "in-app"} {
		if !strings.Contains(summary, wantSub) {
			t.Fatalf("expected summary %q to contain %q", summary, wantSub)
		}
	}

	tri := automate.ClassifyBrewError("muse", "cask", museOut, 1)
	if tri.Tag != "disabled" {
		t.Fatalf("expected Tag=%q, got %+v", "disabled", tri)
	}
	if tri.FixHint != "" {
		t.Fatalf("expected empty FixHint for disabled cask, got %+v", tri)
	}
	if tri.Summary != summary {
		t.Fatalf("expected ClassifyBrewError summary %q to match ExtractBrewDisabledSummary %q", tri.Summary, summary)
	}

	// Disabled formula with date should not claim "update in-app".
	formulaOut := "Error: Formula 'oldtool' has been disabled because it is unmaintained!\n! It was disabled on 2026-04-15."
	fTri := automate.ClassifyBrewError("oldtool", "formula", formulaOut, 1)
	if fTri.Tag != "disabled" || fTri.FixHint != "" {
		t.Fatalf("expected disabled triage for formula, got %+v", fTri)
	}
	if !strings.Contains(fTri.Summary, "2026-04-15") || strings.Contains(fTri.Summary, "in-app") {
		t.Fatalf("unexpected formula disabled summary: %q", fTri.Summary)
	}

	// Disabled cask without date & empty pkgName still yields a clean summary.
	noDate := automate.ExtractBrewDisabledSummary("", "Error: Cask 'foo' has been disabled because it is discontinued!")
	if !strings.Contains(noDate, "disabled by Homebrew") || strings.Contains(noDate, "()") {
		t.Fatalf("unexpected no-date disabled summary: %q", noDate)
	}

	// Secret and ANSI control sequence scrubbing in pkgName/output.
	dirty := automate.ExtractBrewDisabledSummary("ghp_123456789012345678901234567890123456\n\x1b[31m", museOut)
	if strings.Contains(dirty, "ghp_") || strings.ContainsAny(dirty, "\x1b\r\n") {
		t.Fatalf("expected secrets and control sequences scrubbed, got %q", dirty)
	}

	// Disabled errors mentioning "403", "timeout", "ghcr.io", or "sha256" must STILL classify as "disabled".
	tricky := []string{
		"Error: oldcask: Cask 'oldcask' has been disabled because upstream returns HTTP/2 403 Forbidden!\n! It was disabled on 2026-07-01.",
		"Error: oldpkg: Formula 'oldpkg' has been disabled because ghcr.io download timeout and sha256 mismatch!\n! It was disabled on 2026-08-15.",
	}
	for _, out := range tricky {
		tri := automate.ClassifyBrewError("oldpkg", "cask", out, 1)
		if tri.Tag != "disabled" || tri.FixHint != "" {
			t.Errorf("ClassifyBrewError must prioritize disabled over 403/timeout/sha256, got %+v for %q", tri, out)
		}
	}
}

func TestParsePSProcessesFilterAndAncestors(t *testing.T) {
	ps4 := strings.Join([]string{
		"  PID  PPID   UID COMM",
		"    1     0     0 /sbin/launchd",
		"  100     1   501 /Applications/Ghostty.app/Contents/MacOS/ghostty",
		"  150   100   501 /bin/zsh",
		"  200   150   501 /opt/homebrew/bin/macup",
		"  300     1   501 /Applications/Google Chrome.APP/Contents/MacOS/Google Chrome",
		"  301   300   501 /Applications/Google Chrome.APP/Contents/Frameworks/Google Chrome Framework.framework/Helpers/Google Chrome Helper.app/Contents/MacOS/Google Chrome Helper",
		"  302     1   501 /Applications/Google Chrome.APP/Contents/PlugIns/Share.appex/Contents/MacOS/Share",
		"  303     1   501 /Applications/Google Chrome.APP/Contents/XPCServices/svc.xpc/Contents/MacOS/svc",
		"  304     1   502 /Applications/Google Chrome.APP/Contents/MacOS/Google Chrome",
		"  500   501   501 /usr/local/bin/cycle-a",
		"  501   500   501 /usr/local/bin/cycle-b",
	}, "\n")

	table := automate.ParsePSProcesses(ps4)
	if len(table.Procs) != 11 {
		t.Fatalf("expected 11 parsed processes, got %d: %+v", len(table.Procs), table.Procs)
	}

	// Case-insensitive .APP/ path matching, UID filtering (OtherUserPIDs), and PlugIns/XPCServices exclusion.
	rep := table.InspectApp(501, 200, "/Applications/Google Chrome.app", "Google Chrome")
	if !slices.Equal(rep.MainPIDs, []int{300}) || !slices.Equal(rep.HelperPIDs, []int{301}) || !slices.Equal(rep.OtherUserPIDs, []int{304}) {
		t.Fatalf("InspectApp unexpected report: %+v", rep)
	}
	byName := table.InspectApp(501, 200, "", "google chrome")
	if !slices.Equal(byName.MainPIDs, []int{300}) {
		t.Fatalf("InspectApp byName case-insensitive: got %v, want [300]", byName.MainPIDs)
	}

	// AncestorPIDs walks macup (200) -> zsh (150) -> Ghostty (100), stopping before PID 1.
	anc := table.AncestorPIDs(200)
	for _, wantPID := range []int{200, 150, 100} {
		if !anc[wantPID] {
			t.Errorf("expected PID %d in AncestorPIDs, got %+v", wantPID, anc)
		}
	}
	if anc[1] || anc[0] || anc[300] {
		t.Errorf("unexpected PID in AncestorPIDs: %+v", anc)
	}

	// Cycle-safe AncestorPIDs terminates cleanly on cyclic parent links.
	cyc := table.AncestorPIDs(500)
	if !cyc[500] || !cyc[501] || len(cyc) != 2 {
		t.Errorf("expected cycle-safe AncestorPIDs={500,501}, got %+v", cyc)
	}
}
