package automate

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
)

// Forcing a cask over an app that is not demonstrably older downgrades it.
func TestAdoptNeverForcesOverNewerOrEqualApp(t *testing.T) {
	for _, tc := range []struct {
		name, installed, build, cask string
		force                        bool // may the cask replace the app?
		why                          string
	}{
		{"older", "1.0", "", "2.0", true, ""},
		{"newer", "3.0", "", "2.0", false, "newer than"},
		{"equal", "2.0", "", "2.0", false, "matches"},
		{"older build", "2.0", "455", "2.0,456", true, ""},
		{"newer build", "2.0", "457", "2.0,456", false, "newer than"},
		{"opaque build", "2.0", "457", "2.0,9f3ac1", false, "matches"},
		{"bare numbers", "131", "", "130", false, "newer than"},
		{"unorderable", "r3222", "", "r3108", false, "cannot be ordered"},
		{"latest cask", "3.0", "", "latest", true, ""},
		{"unknown cask version", "3.0", "", "", false, "could not read"},
		{"unreadable app", "", "", "2.0", true, ""},
	} {
		for _, explicit := range []bool{true, false} {
			t.Run(tc.name+map[bool]string{true: "/force", false: "/retry"}[explicit], func(t *testing.T) {
				tx, app := newFaultCaskTx(t)
				tx.AppSys = &MacAppSystem{Runner: tx.Runner, AppRoots: []string{filepath.Dir(app)}}
				plist := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>CFBundleExecutable</key><string>Demo</string><key>CFBundleIdentifier</key><string>com.example.demo</string>`
				if tc.installed != "" {
					plist += `<key>CFBundleShortVersionString</key><string>` + tc.installed + `</string>`
				}
				if tc.build != "" {
					plist += `<key>CFBundleVersion</key><string>` + tc.build + `</string>`
				}
				if err := os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(plist+`</dict></plist>`), 0o644); err != nil {
					t.Fatal(err)
				}
				tx.LookupCask = func(string) (CaskMeta, bool) {
					return CaskMeta{AppName: "Demo.app", Version: tc.cask}, true
				}
				var flags []string
				tx.BrewExec = func(_ context.Context, args, _ []string) (string, int, bool) {
					if slices.Contains(args, "--force") {
						flags = append(flags, "--force")
						writeTxTestApp(t, app, "Demo", "com.example.demo", "9.0")
						return "", 0, false
					}
					flags = append(flags, "--adopt")
					return "Error: the bundle short version of the existing app differs", 1, false
				}
				res := tx.AdoptCask(t.Context(), AdoptReq{
					Token: "demo", AppName: "Demo.app", AppPath: app, Force: explicit, SmartVersionMismatchRetry: true,
				})
				if forced := slices.Contains(flags, "--force"); forced != tc.force {
					t.Fatalf("brew calls %v, result %+v; force = %v, want %v", flags, res, forced, tc.force)
				}
				if tc.force {
					return
				}
				if res.Status != "failed" || !res.VersionMismatch || res.UsedForce || !strings.Contains(res.Reason, tc.why) {
					t.Fatalf("result = %+v", res)
				}
				if !strings.Contains(res.Reason, tc.installed) || !strings.Contains(res.Reason, tc.cask) {
					t.Fatalf("reason must show both versions: %q", res.Reason)
				}
				if data, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist")); err != nil || !strings.Contains(string(data), tc.installed) {
					t.Fatalf("app was touched: %v", err)
				}
			})
		}
	}
}

// Third-party casks are missing from the cached catalog; Homebrew still knows them.
func TestAdoptAsksHomebrewForAnUncataloguedVersion(t *testing.T) {
	tx, app := newFaultCaskTx(t)
	tx.AppSys = &MacAppSystem{Runner: tx.Runner, AppRoots: []string{filepath.Dir(app)}}
	tx.BrewBin = "/fake/brew"
	tx.LookupCask = nil
	files := tx.Runner
	tx.Runner = &txMockRunner{runFn: func(ctx context.Context, spec runner.CmdSpec) runner.Result {
		if spec.Name == "/fake/brew" && len(spec.Args) > 0 && spec.Args[0] == "info" {
			out := `{"formulae":[],"casks":[{"token":"demo","version":"0.9"}]}`
			return runner.Result{Stdout: out, Output: out}
		}
		return files.Run(ctx, spec)
	}}
	forced := false
	tx.BrewExec = func(_ context.Context, args, _ []string) (string, int, bool) {
		forced = forced || slices.Contains(args, "--force")
		return "Error: the bundle short version of the existing app differs", 1, false
	}
	res := tx.AdoptCask(t.Context(), AdoptReq{Token: "demo", AppName: "Demo.app", AppPath: app, Force: true})
	if forced || res.CaskVersion != "0.9" || res.InstalledVersion != "1.0" {
		t.Fatalf("forced=%v result=%+v", forced, res)
	}
}
