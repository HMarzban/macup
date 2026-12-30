package providers

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// Captured from npm 12.2.3 (`npm install -g` of a package with a postinstall
// script into a throwaway prefix); npm exits 0 after printing this.
const npm12BlockedWarning = `npm warn install-scripts 2 packages had install scripts blocked because they are not covered by allowScripts:
npm warn install-scripts   @scope/tool@2.0.0 (postinstall: node install.cjs)
npm warn install-scripts   quiet-pkg@1.0.0 (postinstall: node -e "1")
npm warn install-scripts
npm warn install-scripts Run ` + "`npm install -g --allow-scripts=@scope/tool,quiet-pkg`" + ` to allow these scripts once, or ` + "`npm config set allow-scripts=@scope/tool,quiet-pkg --location=user`" + ` to allow them for all global installs.

changed 1 package in 353ms
`

func npmUpdateWithBlockedScripts(t *testing.T, newToolVersion string) state.StepRecord {
	t.Helper()
	home := isolateEcosystemEnv(t)
	prefix := filepath.Join(home, "npm-run")
	t.Setenv("NPM_CONFIG_PREFIX", prefix)
	npmBin := filepath.Join(prefix, "bin", "npm")
	mkExec(t, npmBin)
	tool := filepath.Join(prefix, "lib", "node_modules", "@scope", "tool", "package.json")
	mkFile(t, tool, `{"version":"1.0.0"}`, 0o644)
	mkFile(t, filepath.Join(prefix, "lib", "node_modules", "quiet-pkg", "package.json"), `{"version":"1.0.0"}`, 0o644)
	r := fnRunner("npm", npmBin, func(runner.CmdSpec) runner.Result {
		mkFile(t, tool, `{"version":"`+newToolVersion+`"}`, 0o644)
		return runner.Result{Output: npm12BlockedWarning}
	})
	return execStep(t, npmGlobalStep(nil), r, false)
}

func TestNPMGlobalUpdateWarnsWhenNPMBlocksAnInstallScript(t *testing.T) {
	rec := npmUpdateWithBlockedScripts(t, "2.0.0")
	if rec.Status != state.StatusWarn {
		t.Errorf("status = %s, want warn: an updated package without its install script may be broken", rec.Status)
	}
	text := recordText(rec)
	if !strings.Contains(text, "@scope/tool") {
		t.Errorf("record does not name the blocked package:\n%s", text)
	}
	i := slices.IndexFunc(rec.FixHints, func(h string) bool { return strings.Contains(h, "--allow-scripts=") })
	if i < 0 {
		t.Fatalf("no fix command, got %v", rec.FixHints)
	}
	fix := rec.FixHints[i]
	if !strings.HasSuffix(fix, "npm' install -g --allow-scripts=@scope/tool @scope/tool@2.0.0") {
		t.Errorf("fix = %q, want it to allow only the updated package, at its installed version", fix)
	}
	if strings.Contains(fix, "dangerously") {
		t.Errorf("fix must not allow every script: %q", fix)
	}
}

// npm repeats the warning for packages the run did not touch. Those must not
// turn every later run into a warning.
func TestNPMBlockedScriptForAnUntouchedPackageIsOnlyANote(t *testing.T) {
	rec := npmUpdateWithBlockedScripts(t, "1.0.0")
	if rec.Status != state.StatusOK {
		t.Errorf("status = %s, want ok\n%s", rec.Status, recordText(rec))
	}
	if !strings.Contains(strings.Join(rec.Notes, "\n"), "quiet-pkg") {
		t.Errorf("notes should still name the blocked packages: %v", rec.Notes)
	}
}

func TestBlockedScriptPackagesIgnoresHostileNames(t *testing.T) {
	out := "npm warn install-scripts 2 packages had install scripts blocked because they are not covered by allowScripts:\n" +
		"npm warn install-scripts   $(reboot)@1.0.0 (postinstall: x)\n" +
		"npm warn install-scripts   ok-pkg@1.0.0;reboot (postinstall: x)\n" +
		"\x1b[33mnpm warn\x1b[39m install-scripts   fine@1.2.3-beta.1 (install: node-gyp rebuild)\n"
	got := blockedScriptPackages(out)
	if len(got) != 1 || got["fine"] != "1.2.3-beta.1" {
		t.Errorf("blockedScriptPackages = %v, want only fine@1.2.3-beta.1", got)
	}
}

func TestNVMCarryWarnsWhenNPMBlocksAnInstallScript(t *testing.T) {
	f := newFakeNVM(t, "node", map[string][]string{"v22.15.0": {"@scope/tool"}})
	f.r.runFn = func(spec runner.CmdSpec) runner.Result {
		res := f.run(spec)
		if len(spec.Args) > 1 && strings.Contains(spec.Args[1], "nvm reinstall-packages") {
			res.Output = "npm warn install-scripts 1 package had install scripts blocked because they are not covered by allowScripts:\n" +
				"npm warn install-scripts   @scope/tool@11.0.0 (postinstall: node install.cjs)\n"
		}
		return res
	}
	rec := f.step(false, false)
	if rec.Status != state.StatusWarn {
		t.Errorf("status = %s, want warn\n%s", rec.Status, recordText(rec))
	}
	want := "nvm use v24.1.0 && npm install -g --allow-scripts=@scope/tool @scope/tool@11.0.0"
	if !slices.Contains(rec.FixHints, want) {
		t.Errorf("fix hints = %v, want %q", rec.FixHints, want)
	}
}

// A blocked script can belong to a dependency of a global package. Installing the
// dependency globally would not repair the tool that needs it.
func TestNPMBlockedDependencyScriptReinstallsTheOwningPackage(t *testing.T) {
	home := isolateEcosystemEnv(t)
	prefix := filepath.Join(home, "npm-run")
	t.Setenv("NPM_CONFIG_PREFIX", prefix)
	npmBin := filepath.Join(prefix, "bin", "npm")
	mkExec(t, npmBin)
	nm := filepath.Join(prefix, "lib", "node_modules")
	tool := filepath.Join(nm, "@scope", "tool", "package.json")
	mkFile(t, tool, `{"version":"1.0.0"}`, 0o644)
	mkFile(t, filepath.Join(nm, "@scope", "tool", "node_modules", "native-dep", "package.json"), `{"version":"3.0.0"}`, 0o644)
	r := fnRunner("npm", npmBin, func(runner.CmdSpec) runner.Result {
		mkFile(t, tool, `{"version":"2.0.0"}`, 0o644)
		return runner.Result{Output: "npm warn install-scripts   native-dep@3.0.0 (install: node-gyp rebuild)\n"}
	})
	rec := execStep(t, npmGlobalStep(nil), r, false)
	want := runner.ShellQuote(npmBin) + " install -g --allow-scripts=native-dep @scope/tool@2.0.0"
	if !slices.Contains(rec.FixHints, want) {
		t.Errorf("fix hints = %v, want %q", rec.FixHints, want)
	}
}
