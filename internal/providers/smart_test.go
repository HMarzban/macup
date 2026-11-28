package providers

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
)

func TestResolveNVMDefaultAndLocalNPM(t *testing.T) {
	nvmDir := t.TempDir()
	// Create two installed Node versions and alias/default -> lts/* -> alias/lts/* -> 26
	for _, ver := range []string{"v26.13.0", "v26.13.1"} {
		binDir := filepath.Join(nvmDir, "versions", "node", ver, "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(binDir, "node"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	npmPkgDir := filepath.Join(nvmDir, "versions", "node", "v26.13.1", "lib", "node_modules", "npm")
	if err := os.MkdirAll(npmPkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(npmPkgDir, "package.json"), []byte(`{"name":"npm","version":"12.2.3"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(nvmDir, "alias", "lts"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(nvmDir, "alias", "default"), []byte("lts/*\n"), 0o644)
	_ = os.WriteFile(filepath.Join(nvmDir, "alias", "lts", "*"), []byte("26\n"), 0o644)

	if got := ResolveNVMDefaultVersion(nvmDir); got != "v26.13.1" {
		t.Errorf("ResolveNVMDefaultVersion = %q, want v26.13.1", got)
	}
	if !NVMHasVersion(nvmDir, "v26.13.1") {
		t.Errorf("expected NVMHasVersion v26.13.1 to be true")
	}
	if got := ReadLocalNPMVersion(nvmDir, "v26.13.1"); got != "12.2.3" {
		t.Errorf("ReadLocalNPMVersion = %q, want 12.2.3", got)
	}
}

func TestParseNodeIndexVersion(t *testing.T) {
	sample := []byte(`[
		{"version":"v27.1.0","lts":false},
		{"version":"v26.13.1","lts":"Krypton"},
		{"version":"v24.10.0","lts":"Jod"}
	]`)
	if v, ok := ParseNodeIndexVersion(sample, "lts"); !ok || v != "v26.13.1" {
		t.Errorf("lts = (%q, %v), want (v26.13.1, true)", v, ok)
	}
	if v, ok := ParseNodeIndexVersion(sample, "current"); !ok || v != "v27.1.0" {
		t.Errorf("current = (%q, %v), want (v27.1.0, true)", v, ok)
	}
}

func TestParseBrew7CatalogSections(t *testing.T) {
	casksJSON := []byte(`{
		"iterm2": {
			"auto_updates": true,
			"raw_artifacts": [[":uninstall", {":quit": "com.googlecode.iterm2"}], [":app", ["iTerm.app"]]]
		},
		"zoom": {
			"auto_updates": true,
			"raw_artifacts": [[":uninstall", {":launchctl": ["us.zoom.updater"]}], [":pkg", ["zoom.pkg"]]]
		},
		"old-cask": {
			"auto_updates": false,
			"disable_args": {":date": "2026-09-01", ":because": ":fails_gatekeeper_check"}
		}
	}`)
	formulaeJSON := []byte(`{
		"aamath": {
			"deprecate_args": {":date": "2026-07-17", ":because": ":unmaintained"},
			"disable_args": {":date": "2027-01-05", ":because": ":unmaintained"}
		},
		"openssl@3": {
			"deprecate_args": {":date": "2030-04-08", ":because": ":unmaintained"},
			"disable_args": {":date": "2031-04-08", ":because": ":unmaintained"}
		},
		"gh": {}
	}`)
	cat := ParseBrew7CatalogSections(casksJSON, formulaeJSON, "2026-11-28")

	iterm := cat.Casks["iterm2"]
	if !iterm.AutoUpdates || iterm.NeedsSudo || len(iterm.AppNames) != 1 || iterm.AppNames[0] != "iTerm.app" {
		t.Errorf("unexpected iterm2 meta: %+v", iterm)
	}
	zoom := cat.Casks["zoom"]
	if !zoom.NeedsSudo {
		t.Errorf("expected zoom NeedsSudo=true, got %+v", zoom)
	}
	oldC := cat.Casks["old-cask"]
	if !oldC.Disabled || oldC.Reason != "fails_gatekeeper_check" {
		t.Errorf("expected old-cask disabled, got %+v", oldC)
	}
	aa := cat.Formulae["aamath"]
	if !aa.Deprecated || aa.Disabled {
		t.Errorf("expected aamath deprecated=true disabled=false (disable date in 2027), got %+v", aa)
	}
	ossl := cat.Formulae["openssl@3"]
	if ossl.Deprecated || ossl.Disabled {
		t.Errorf("expected future-dated openssl@3 (2030) to be neither deprecated nor disabled today, got %+v", ossl)
	}
	gh := cat.Formulae["gh"]
	if gh.Deprecated || gh.Disabled {
		t.Errorf("expected gh clean, got %+v", gh)
	}
}

func TestParseRunningAppsPS(t *testing.T) {
	ps := `/Applications/Cursor.app/Contents/MacOS/Cursor
/Applications/Cursor.app/Contents/Frameworks/Cursor Helper.app/Contents/MacOS/Cursor Helper
/Applications/Ghostty.app/Contents/MacOS/ghostty
/usr/libexec/logd
`
	m := ParseRunningAppsPS(ps)
	if !m["cursor.app"] || !m["ghostty.app"] {
		t.Fatalf("expected cursor.app and ghostty.app running, got %+v", m)
	}
	if m["cursor helper.app"] {
		t.Fatalf("expected outer .app only, not nested helper app: %+v", m)
	}
}

func TestParseAutoremoveDryRun(t *testing.T) {
	out := `==> Autoremoving 2 unneeded formulae:
==> Would uninstall:
libfoo
bar-dep
`
	leaves := ParseAutoremoveDryRun(out)
	if len(leaves) != 2 || leaves[0] != "bar-dep" || leaves[1] != "libfoo" {
		t.Fatalf("ParseAutoremoveDryRun = %v, want [bar-dep libfoo]", leaves)
	}
}

func TestEscapeGoModulePathAndPrivate(t *testing.T) {
	if got := escapeGoModulePath("github.com/Azure/azure-sdk"); got != "github.com/!azure/azure-sdk" {
		t.Errorf("escapeGoModulePath = %q", got)
	}
	if !isGoPrivate("github.com/mycorp/tool", "github.com/mycorp/*,gitlab.internal") {
		t.Errorf("expected private match")
	}
	if isGoPrivate("golang.org/x/tools", "github.com/mycorp/*") {
		t.Errorf("unexpected private match for golang.org/x/tools")
	}
}

func TestParseLegacyBrewJWS(t *testing.T) {
	casks := []byte(`[
		{"token":"iterm2","auto_updates":true,"artifacts":[{"app":["iTerm.app"]}],"deprecated":false,"disabled":false},
		{"token":"legacy-pkg","auto_updates":false,"artifacts":[{"pkg":["Legacy.pkg"]}],"deprecated":true,"deprecation_reason":"unmaintained","disabled":false}
	]`)
	formulae := []byte(`[
		{"name":"old-tool","deprecated":false,"disabled":true,"disable_reason":"unsupported"},
		{"name":"gh","deprecated":false,"disabled":false}
	]`)
	cat := ParseLegacyBrewJWS(casks, formulae)
	it := cat.Casks["iterm2"]
	if !it.AutoUpdates || it.NeedsSudo || len(it.AppNames) != 1 || it.AppNames[0] != "iTerm.app" {
		t.Errorf("unexpected legacy iterm2: %+v", it)
	}
	lp := cat.Casks["legacy-pkg"]
	if !lp.NeedsSudo || !lp.Deprecated || lp.Reason != "unmaintained" {
		t.Errorf("unexpected legacy-pkg: %+v", lp)
	}
	ot := cat.Formulae["old-tool"]
	if !ot.Disabled || ot.Reason != "unsupported" {
		t.Errorf("unexpected old-tool: %+v", ot)
	}
}

type emptyEnvRunner struct{}

func (emptyEnvRunner) Run(_ context.Context, _ runner.CmdSpec) runner.Result {
	return runner.Result{ExitCode: 1}
}
func (emptyEnvRunner) LookPath(_ string) (string, error) { return "", os.ErrNotExist }
func (emptyEnvRunner) BaseEnv() []string                 { return nil }

func TestBuildStepsWithoutHomebrewOrOptionalTools(t *testing.T) {
	cfg := config.Default()
	cfg.NVMDir = filepath.Join(t.TempDir(), "no-nvm")
	cfg.ZSHDir = filepath.Join(t.TempDir(), "no-omz")
	cfg.AutoDiscoverEcosystems = false

	steps, _ := BuildSteps(context.Background(), cfg, emptyEnvRunner{}, nil)
	ids := make(map[string]bool)
	for _, st := range steps {
		ids[st.ID] = true
	}
	for _, want := range []string{"macos-updates", "apps-audit", "housekeeping", "final-check"} {
		if !ids[want] {
			t.Errorf("expected baseline step %q even without Homebrew, got %v", want, ids)
		}
	}
	for _, unwanted := range []string{"brew-update", "brew-upgrade", "nvm", "rust", "uv", "pipx", "bun", "go-tools", "containers"} {
		if ids[unwanted] {
			t.Errorf("did not expect uninstalled step %q on bare Mac, got %v", unwanted, ids)
		}
	}
}
