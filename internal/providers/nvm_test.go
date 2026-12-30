package providers

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// fakeNVM is an NVM_DIR on disk plus a runner that applies the nvm commands the
// step issues to it, the way real nvm would.
type fakeNVM struct {
	t          *testing.T
	dir        string
	cfg        *config.Config
	r          *ecoMockRunner
	calls      []string
	brokenPkgs map[string]bool // globals that fail to reinstall
}

func newFakeNVM(t *testing.T, aliasDefault string, installed map[string][]string) *fakeNVM {
	t.Helper()
	home := isolateEcosystemEnv(t)
	f := &fakeNVM{t: t, dir: filepath.Join(home, ".nvm"), brokenPkgs: map[string]bool{}}
	mkFile(t, filepath.Join(f.dir, "nvm.sh"), "#!/bin/bash\n", 0o644)
	if aliasDefault != "" {
		mkFile(t, filepath.Join(f.dir, "alias", "default"), aliasDefault+"\n", 0o644)
	}
	for v, globals := range installed {
		f.install(v)
		for _, g := range globals {
			f.addGlobal(v, g)
		}
	}
	f.cfg = testIsolatedConfig(t)
	f.cfg.NVMDir = f.dir
	f.cfg.AutoRetryTransient = false
	f.r = fnRunner("", "", f.run)
	return f
}

func (f *fakeNVM) install(v string) {
	mkExec(f.t, filepath.Join(f.dir, "versions", "node", v, "bin", "node"))
	f.addGlobal(v, "npm")
	f.addGlobal(v, "corepack")
}

func (f *fakeNVM) addGlobal(v, name string) {
	mkFile(f.t, filepath.Join(f.dir, "versions", "node", v, "lib", "node_modules", name, "package.json"), `{"version":"11.0.0"}`, 0o644)
}

func (f *fakeNVM) hasGlobal(v, name string) bool {
	_, err := os.Stat(filepath.Join(f.dir, "versions", "node", v, "lib", "node_modules", name, "package.json"))
	return err == nil
}

func (f *fakeNVM) defaultAlias() string {
	return readTrimmed(filepath.Join(f.dir, "alias", "default"))
}

func (f *fakeNVM) run(spec runner.CmdSpec) runner.Result {
	if spec.Name != "/bin/bash" || len(spec.Args) < 5 {
		return runner.Result{ExitCode: 1}
	}
	script, extra := spec.Args[1], spec.Args[5:]
	switch {
	case strings.Contains(script, `nvm install "$3"`):
		f.calls = append(f.calls, "install "+extra[0])
		f.install(extra[0])
	case strings.Contains(script, `nvm reinstall-packages`):
		target, from := extra[0], extra[1]
		f.calls = append(f.calls, "carry "+from+" "+target)
		entries := nvmGlobalPackages(f.dir, from)
		for _, g := range entries {
			if !f.brokenPkgs[g] {
				f.addGlobal(target, g)
			}
		}
	case strings.Contains(script, `nvm alias default "$3"`):
		f.calls = append(f.calls, "alias "+extra[0])
		mkFile(f.t, filepath.Join(f.dir, "alias", "default"), extra[0]+"\n", 0o644)
	case strings.Contains(script, `nvm uninstall "$3"`):
		f.calls = append(f.calls, "uninstall "+extra[0])
		_ = os.RemoveAll(filepath.Join(f.dir, "versions", "node", extra[0]))
	case strings.Contains(script, "nvm ls"):
		return runner.Result{ExitCode: 3}
	case strings.Contains(script, "nvm version default"):
		return runner.Result{Output: "N/A\n", ExitCode: 3}
	case strings.Contains(script, "install-latest-npm"):
		f.calls = append(f.calls, "npm "+extra[0])
		return runner.Result{Output: "MACUP_NPM0=11.0.0\nMACUP_NPM1=11.0.0\n"}
	}
	return runner.Result{}
}

func (f *fakeNVM) step(safe, dry bool) state.StepRecord {
	f.t.Helper()
	feeds := jsonFeeds(map[string]string{
		"/index.json": `[{"version":"v24.1.0","lts":"Krypton"},{"version":"v22.15.0","lts":"Jod"}]`,
		"/npm/latest": `{"version":"11.0.0"}`,
	})
	rec := engine.Execute(f.t.Context(), engine.Options{
		Steps: []*engine.Step{nvmStep()}, Runner: f.r, Feeds: feeds, Config: f.cfg,
		SafeMode: safe, DryRun: dry, MinAutonomy: engine.AutonomyIdleOnly,
	})
	return rec.Steps[0]
}

func (f *fakeNVM) did(prefix string) bool {
	return slices.ContainsFunc(f.calls, func(c string) bool { return strings.HasPrefix(c, prefix) })
}

func TestNVMNeverMovesAPinnedDefault(t *testing.T) {
	for _, alias := range []string{"20", "v20.11.0", "20.11", "lts/iron", "system", "work"} {
		t.Run(alias, func(t *testing.T) {
			f := newFakeNVM(t, alias, map[string][]string{"v20.11.0": {"tsc"}})
			mkFile(t, filepath.Join(f.dir, "alias", "lts", "iron"), "v20.11.0\n", 0o644)
			mkFile(t, filepath.Join(f.dir, "alias", "work"), "20\n", 0o644)
			sr := f.step(false, false)
			if f.did("alias") || f.defaultAlias() != alias {
				t.Errorf("pinned default %q was moved: calls %v, alias now %q", alias, f.calls, f.defaultAlias())
			}
			if f.did("install") {
				t.Errorf("a Node the default would not use was installed: %v", f.calls)
			}
			if len(sr.Changes) != 0 {
				t.Errorf("nothing changed, got changes %+v", sr.Changes)
			}
			if text := recordText(sr); !strings.Contains(text, alias) || !strings.Contains(text, "v24.1.0") {
				t.Errorf("must say the default is pinned and what is available, got %q", text)
			}
		})
	}
}

func TestNVMPinnedLineStillGetsItsOwnUpdates(t *testing.T) {
	f := newFakeNVM(t, "24", map[string][]string{"v24.0.0": {"tsc"}})
	sr := f.step(true, false)
	if !f.did("install v24.1.0") || f.did("alias") || f.defaultAlias() != "24" {
		t.Errorf("a pin on 24 should pick up v24.1.0 without rewriting the alias: %v", f.calls)
	}
	if !f.hasGlobal("v24.1.0", "tsc") {
		t.Errorf("global packages must follow the default: %v", f.calls)
	}
	if len(sr.Changes) != 1 || sr.Changes[0].New != "v24.1.0" {
		t.Errorf("want one recorded change, got %+v", sr.Changes)
	}
}

func TestNVMMajorSwitchIsDeferredUnattendedEvenWhenInstalled(t *testing.T) {
	f := newFakeNVM(t, "lts/*", map[string][]string{"v22.15.0": {"tsc"}, "v24.1.0": nil})
	mkFile(t, filepath.Join(f.dir, "alias", "lts", "*"), "v22.15.0\n", 0o644)
	sr := f.step(true, false)
	if f.did("alias") || f.did("install") || f.did("carry") {
		t.Errorf("unattended major switch happened: %v", f.calls)
	}
	if text := recordText(sr); !strings.Contains(text, "Deferred major") {
		t.Errorf("deferral must be recorded, got %q", text)
	}
}

func TestNVMSwitchCarriesGlobalsAndRecordsTheChange(t *testing.T) {
	f := newFakeNVM(t, "lts/*", map[string][]string{"v22.15.0": {"tsc", "@scope/cli"}, "v24.1.0": nil})
	mkFile(t, filepath.Join(f.dir, "alias", "lts", "*"), "v22.15.0\n", 0o644)
	sr := f.step(false, false)
	if !f.did("carry v22.15.0 v24.1.0") || !f.did("alias lts/*") {
		t.Fatalf("want globals carried before the alias is set: %v", f.calls)
	}
	if !f.hasGlobal("v24.1.0", "tsc") || !f.hasGlobal("v24.1.0", "@scope/cli") {
		t.Errorf("globals missing under the new default")
	}
	if len(sr.Changes) != 1 || sr.Changes[0].Old != "v22.15.0" || sr.Changes[0].New != "v24.1.0" {
		t.Errorf("an already-installed switch is still a change, got %+v", sr.Changes)
	}
}

func TestNVMKeepsTheOldDefaultWhenAGlobalCannotBeCarried(t *testing.T) {
	f := newFakeNVM(t, "lts/*", map[string][]string{"v22.15.0": {"native-cli"}})
	mkFile(t, filepath.Join(f.dir, "alias", "lts", "*"), "v22.15.0\n", 0o644)
	f.brokenPkgs["native-cli"] = true
	sr := f.step(false, false)
	if f.did("alias") {
		t.Errorf("default moved although native-cli is missing: %v", f.calls)
	}
	if sr.Status != state.StatusWarn || !strings.Contains(recordText(sr), "native-cli") || len(sr.FixHints) == 0 {
		t.Errorf("must warn, name the package and give a command: status=%s %q %v", sr.Status, recordText(sr), sr.FixHints)
	}
}

func TestNVMDoesNotMoveAFollowerOfNewestDownToLTS(t *testing.T) {
	f := newFakeNVM(t, "node", map[string][]string{"v26.1.0": {"tsc"}})
	f.step(false, false)
	if f.did("alias") || f.did("install") {
		t.Errorf("default follows the newest Node; an older LTS must not replace it: %v", f.calls)
	}
}

func TestNVMDryRunCountsOnlyRealDefaultChanges(t *testing.T) {
	f := newFakeNVM(t, "20", map[string][]string{"v20.11.0": nil})
	if sr := f.step(false, true); sr.PendingUpdates != 0 {
		t.Errorf("a pinned default has no pending update, got %d (%q)", sr.PendingUpdates, sr.Summary)
	}
}

func TestNVMPruneKeepsNamedVersionsAndUncarriedGlobals(t *testing.T) {
	f := newFakeNVM(t, "lts/*", map[string][]string{
		"v24.0.0": nil,        // named by an alias
		"v24.0.1": {"tsc"},    // has a global the newest lacks
		"v24.0.2": {"eslint"}, // global already present in the newest
		"v24.0.3": nil,        // nothing to lose
		"v24.0.4": nil,        // named by ~/.nvmrc
		"v24.1.0": {"eslint"},
	})
	mkFile(t, filepath.Join(f.dir, "alias", "lts", "*"), "v24.1.0\n", 0o644)
	mkFile(t, filepath.Join(f.dir, "alias", "legacy"), "v24.0.0\n", 0o644)
	mkFile(t, filepath.Join(filepath.Dir(f.dir), ".nvmrc"), "24.0.4\n", 0o644)
	f.cfg.NvmPruneOld = true
	f.step(false, false)
	var removed []string
	for _, c := range f.calls {
		if v, ok := strings.CutPrefix(c, "uninstall "); ok {
			removed = append(removed, v)
		}
	}
	slices.Sort(removed)
	if !slices.Equal(removed, []string{"v24.0.2", "v24.0.3"}) {
		t.Errorf("removed %v, want only v24.0.2 and v24.0.3", removed)
	}
}

func TestFNMKeepsItsDefaultWhenGlobalsWouldBeLeftBehind(t *testing.T) {
	home := isolateEcosystemEnv(t)
	bin := filepath.Join(home, ".fnm", "fnm")
	mkExec(t, bin)
	mkFile(t, filepath.Join(home, ".local/share/fnm/node-versions/v22.15.0/installation/lib/node_modules/tsc/package.json"), `{}`, 0o644)
	r := fnRunner("fnm", bin, func(spec runner.CmdSpec) runner.Result {
		switch strings.Join(spec.Args, " ") {
		case "current":
			return runner.Result{Output: "v22.15.0\n", Stdout: "v22.15.0\n"}
		case "install --lts":
			return runner.Result{}
		}
		if spec.Args[0] == "default" {
			t.Errorf("fnm default moved away from a Node with global packages: %v", spec.Args)
		}
		return runner.Result{}
	})
	cfg := testIsolatedConfig(t)
	cfg.AutoRetryTransient = false
	rec := engine.Execute(t.Context(), engine.Options{
		Steps: []*engine.Step{fnmStep()}, Runner: r, Config: cfg,
		Feeds: jsonFeeds(map[string]string{"/index.json": `[{"version":"v24.1.0","lts":"Krypton"}]`}),
	})
	sr := rec.Steps[0]
	if text := recordText(sr); !strings.Contains(text, "tsc") || len(sr.Changes) != 0 {
		t.Errorf("must name the package and record no default change: %q %+v", text, sr.Changes)
	}
}
