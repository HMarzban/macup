package automate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
)

// Homebrew links a self-updating app whatever its version and then records the
// cask version, so linking an older app hides the update it still needs.
func TestAdoptWithoutForceDoesNotLinkAnOlderApp(t *testing.T) {
	for _, tc := range []struct {
		name, installed, build, cask string
		link                         bool
	}{
		{"older", "0.15.3", "", "0.29.0", false},
		{"older build", "2.0", "455", "2.0,456", false},
		{"older patch", "1.2", "", "1.2.1", false},
		{"equal", "2.0", "", "2.0", true},
		{"newer", "3.0", "", "2.0", true},
		{"cask version carries the build", "5.3.1", "2345", "5.3.1.2345", true},
		{"different numbering schemes", "24.1", "", "2024.2", true},
		{"unorderable", "r3222", "", "r3108", true},
		{"latest cask", "1.0", "", "latest", true},
		{"unknown cask version", "1.0", "", "", true},
		{"unreadable app", "", "", "2.0", true},
	} {
		for _, report := range []bool{false, true} {
			t.Run(tc.name+map[bool]string{true: "/report", false: "/cli"}[report], func(t *testing.T) {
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
					return CaskMeta{AppName: "Demo.app", Version: tc.cask, AutoUpdates: true}, true
				}
				var calls [][]string
				tx.BrewExec = func(_ context.Context, args, _ []string) (string, int, bool) {
					calls = append(calls, slices.Clone(args))
					return "", 0, false // what Homebrew does for auto_updates casks
				}
				res := tx.AdoptCask(t.Context(), AdoptReq{Token: "demo", AppName: "Demo.app", AppPath: app, SmartVersionMismatchRetry: report})
				if tc.link {
					if res.Status != "adopted" || res.UsedForce || len(calls) != 1 || !slices.Contains(calls[0], "--adopt") {
						t.Fatalf("result = %+v, brew calls %v", res, calls)
					}
					return
				}
				if len(calls) != 0 {
					t.Fatalf("brew must not run, got %v", calls)
				}
				if res.Status != "failed" || !res.KeptInstalled || res.VersionMismatch != report || res.UsedForce ||
					res.InstalledVersion == "" || res.CaskVersion != tc.cask {
					t.Fatalf("result = %+v", res)
				}
				for _, want := range []string{tc.installed, tc.cask, "macup adopt demo --force"} {
					if !strings.Contains(res.Reason, want) {
						t.Fatalf("reason %q must name %q", res.Reason, want)
					}
				}
			})
		}
	}
}

// Homebrew compares versions for every other cask, and says so itself. An
// unlisted cask is asked about, since it may update itself.
func TestAdoptOlderAppDependsOnWhetherHomebrewCompares(t *testing.T) {
	for _, tc := range []struct {
		name          string
		listed, selfs bool
	}{{"listed", true, false}, {"unlisted", false, false}, {"unlisted self-updating", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			tx, app := newFaultCaskTx(t)
			tx.AppSys = &MacAppSystem{Runner: tx.Runner, AppRoots: []string{filepath.Dir(app)}}
			tx.BrewBin = "/fake/brew"
			files := tx.Runner
			tx.Runner = &txMockRunner{runFn: func(ctx context.Context, spec runner.CmdSpec) runner.Result {
				if spec.Name == "/fake/brew" {
					return runner.Result{Stdout: fmt.Sprintf(`{"casks":[{"version":"2.0","auto_updates":%t}]}`, tc.selfs)}
				}
				return files.Run(ctx, spec)
			}}
			tx.LookupCask = func(string) (CaskMeta, bool) {
				if !tc.listed {
					return CaskMeta{}, false
				}
				return CaskMeta{Version: "2.0"}, true
			}
			ran := false
			tx.BrewExec = func(context.Context, []string, []string) (string, int, bool) {
				ran = true
				return "Error: the bundle short version differs", 1, false
			}
			res := tx.AdoptCask(t.Context(), AdoptReq{Token: "user/tap/demo", AppName: "Demo.app", AppPath: app})
			if ran == tc.selfs || res.Status != "failed" || res.KeptInstalled != tc.selfs || res.InstalledVersion != "1.0" || res.CaskVersion != "2.0" {
				t.Fatalf("ran=%v result=%+v", ran, res)
			}
		})
	}
}
