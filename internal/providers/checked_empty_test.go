package providers

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

// bareRunner is a Mac with no tools: nothing is found and every command fails.
type bareRunner struct{ vulnsStubRunner }

func (*bareRunner) LookPath(string) (string, error) { return "", errors.New("not found") }

// A skip for "off" or "not installed" settles what is pending: nothing. Without
// that, the cached entries of the last check would be kept forever.
func TestOffAndNotInstalledSkipsRecordACheckedEmptySource(t *testing.T) {
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.UpdateRust, cfg.UpdateUVTools, cfg.UpdatePipx, cfg.UpdateBun = false, false, false, false
	cfg.UpdateGoTools, cfg.UpdateOMZ, cfg.UpdateEditorExtensions = false, false, false
	cfg.UpdateMAS, cfg.UpdateMacPorts, cfg.ReportMacOS, cfg.AuditUnmanagedApps = false, false, false, false
	cfg.SkipDocker = true
	cfg.NVMDir = filepath.Join(t.TempDir(), "nvm")

	root := t.TempDir()
	brew := &BrewEnv{
		Bin: filepath.Join(root, "brew"), Prefix: root,
		NPM: filepath.Join(root, "npm"), Node: filepath.Join(root, "node"), Claude: filepath.Join(root, "claude"),
	}
	r := &bareRunner{vulnsStubRunner{handler: func(runner.CmdSpec) runner.Result { return runner.Result{ExitCode: 127} }}}

	steps := builtinCoreSteps(cfg, r, brew, false)
	steps = append(steps, optionalEcosystemSteps(brew)...)

	settled := 0
	check := func(label string, st *engine.Step) {
		st.DependsOn, st.HardDependsOn, st.WaitForFormulae = nil, nil, nil
		st.WaitForCask, st.WaitForAnyOutdatedCask = "", false
		rec := engine.Execute(t.Context(), engine.Options{Steps: []*engine.Step{st}, Config: cfg, Runner: r, DryRun: true})
		got := rec.Steps[0]
		off := got.Summary == "skipped" || strings.HasSuffix(got.Summary, "not installed")
		if got.Status != state.StatusSkip || !off {
			return
		}
		settled++
		source := triage.SourceForStep(st.ID)
		if s := triage.FromRun(rec, nil, time.Time{}).Sources[source]; s.State != state.SourceOK {
			t.Errorf("%s %s (%q): source %q = %+v, want checked", label, st.ID, got.Summary, source, s)
		}
	}
	for _, st := range steps {
		if st.ID == "brew-update" || st.ID == "brew-upgrade" || st.ID == "brew-cleanup" {
			continue
		}
		check("off", st)
	}
	// With the switches on, the same steps report a missing tool instead.
	cfg.UpdateRust, cfg.UpdateUVTools, cfg.UpdatePipx, cfg.UpdateBun = true, true, true, true
	cfg.UpdateGoTools, cfg.UpdateOMZ, cfg.UpdateEditorExtensions, cfg.UpdateMAS = true, true, true, true
	for _, st := range []*engine.Step{rustStep(), uvStep(), pipxStep(), bunStep(brew), goToolsStep(), shellPluginsStep(), editorExtensionsStep(), masStep()} {
		check("missing", st)
	}
	if settled < 30 {
		t.Fatalf("only %d skips were checked; the test no longer reaches them", settled)
	}
}
