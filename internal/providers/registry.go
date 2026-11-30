package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// ProviderInfo describes a step for `macup providers` / `macup --list`.
type ProviderInfo struct {
	ID             string
	Name           string
	ShortName      string
	Lane           state.Lane
	AutoDiscovered bool
	Custom         bool
	Active         bool
	NeedsSudo      bool
	Autonomy       engine.Autonomy
}

// BuildSteps constructs the full DAG of active built-in, auto-discovered, and custom steps.
// Optional ecosystems only activate when detected on the user's Mac so every machine gets
// a clean, tailored step list with zero "not installed" clutter.
func BuildSteps(ctx context.Context, cfg *config.Config, r runner.Runner, brew *BrewEnv) ([]*engine.Step, []ProviderInfo) {
	return BuildStepsForMode(ctx, cfg, r, brew, false)
}

// BuildStepsForMode constructs the DAG, skipping interactive-only custom step CheckCmd probes
// when safeMode is true so unattended daemon ticks never execute arbitrary user shell checks.
func BuildStepsForMode(ctx context.Context, cfg *config.Config, r runner.Runner, brew *BrewEnv, safeMode bool) ([]*engine.Step, []ProviderInfo) {
	withDetect := func(st *engine.Step, fn func(context.Context, runner.Runner, *config.Config) bool) *engine.Step {
		st.Detect = fn
		return st
	}
	var core []*engine.Step
	if brew != nil {
		core = append(core,
			brewUpdateStep(brew),
			brewUpgradeStep(brew),
			brewCleanupStep(brew),
			withDetect(brewNPMStep(brew), func(_ context.Context, _ runner.Runner, _ *config.Config) bool {
				_, err := os.Stat(brew.NPM)
				return err == nil
			}),
			withDetect(claudeStep(brew), func(_ context.Context, _ runner.Runner, _ *config.Config) bool {
				if _, err := os.Stat(brew.Claude); err == nil {
					return true
				}
				for _, cask := range []string{"claude-code@latest", "claude-code"} {
					if _, err := os.Stat(filepath.Join(brew.Prefix, "Caskroom", cask)); err == nil {
						return true
					}
				}
				return false
			}),
			withDetect(supabaseCLIStep(brew), func(_ context.Context, rr runner.Runner, _ *config.Config) bool {
				_, err := rr.LookPath("supabase")
				return err == nil
			}),
		)
	}
	core = append(core,
		withDetect(nvmStep(), func(_ context.Context, _ runner.Runner, c *config.Config) bool {
			_, err := os.Stat(filepath.Join(c.NVMDir, "nvm.sh"))
			return err == nil
		}),
		withDetect(rustStep(), func(_ context.Context, rr runner.Runner, c *config.Config) bool {
			if !c.UpdateRust {
				return false
			}
			_, err := rr.LookPath("rustup")
			return err == nil
		}),
		withDetect(uvStep(), func(_ context.Context, rr runner.Runner, c *config.Config) bool {
			if !c.UpdateUVTools {
				return false
			}
			_, err := rr.LookPath("uv")
			return err == nil
		}),
		withDetect(pipxStep(), func(_ context.Context, rr runner.Runner, c *config.Config) bool {
			if !c.UpdatePipx {
				return false
			}
			_, err := rr.LookPath("pipx")
			return err == nil
		}),
		withDetect(bunStep(brew), func(_ context.Context, rr runner.Runner, c *config.Config) bool {
			if !c.UpdateBun {
				return false
			}
			_, err := rr.LookPath("bun")
			return err == nil
		}),
		withDetect(goToolsStep(), func(_ context.Context, rr runner.Runner, c *config.Config) bool {
			if !c.UpdateGoTools {
				return false
			}
			_, err := rr.LookPath("go")
			return err == nil
		}),
		withDetect(shellPluginsStep(), func(_ context.Context, rr runner.Runner, c *config.Config) bool {
			return hasAnyShellPluginManager(rr, c)
		}),
		withDetect(editorExtensionsStep(), func(_ context.Context, rr runner.Runner, c *config.Config) bool {
			if !c.UpdateEditorExtensions {
				return false
			}
			for _, ed := range knownEditors {
				if _, err := rr.LookPath(ed.Bin); err == nil {
					return true
				}
			}
			return false
		}),
		macOSStep(cfg),
		masStep(),
		appsAuditStep(brew),
		dockerEngineStep(r),
		containersStep(),
		raycastStep(),
	)

	var active []*engine.Step
	var catalog []ProviderInfo

	for _, st := range core {
		disabled := cfg.IsStepDisabled(st.ID)
		detected := !disabled && (st.Detect == nil || st.Detect(ctx, r, cfg))
		catalog = append(catalog, ProviderInfo{
			ID: st.ID, Name: st.Name, ShortName: st.ShortName,
			Lane: st.Lane, Active: detected, NeedsSudo: st.NeedsSudo, Autonomy: st.Autonomy,
		})
		if detected {
			active = append(active, st)
		}
	}

	// Auto-discovered optional ecosystems: activate seamlessly when installed!
	if cfg.AutoDiscoverEcosystems {
		optional := append(autoDiscoveredEcosystemSteps(brew), tmuxPluginsStep(), nvimLazyStep())
		for _, st := range optional {
			disabled := cfg.IsStepDisabled(st.ID)
			detected := !disabled && (st.Detect == nil || st.Detect(ctx, r, cfg))
			catalog = append(catalog, ProviderInfo{
				ID: st.ID, Name: st.Name, ShortName: st.ShortName,
				Lane: st.Lane, AutoDiscovered: true, Active: detected, NeedsSudo: st.NeedsSudo, Autonomy: st.Autonomy,
			})
			if detected {
				active = append(active, st)
			}
		}
	}

	// Track active/catalog step IDs so a custom step cannot shadow or collide with a built-in step.
	seenIDs := make(map[string]bool, len(active)+4)
	for _, st := range active {
		seenIDs[st.ID] = true
	}
	seenIDs["housekeeping"] = true
	seenIDs["final-check"] = true

	// Declarative custom steps from ~/.config/macup/config.toml (fail-closed: AutonomyInteractiveOnly).
	for _, cs := range cfg.CustomSteps {
		if cs.ID == "" || cs.UpdateCmd == "" || cfg.IsStepDisabled(cs.ID) || seenIDs[cs.ID] {
			continue
		}
		seenIDs[cs.ID] = true
		st := buildCustomStep(cs)
		detected := false
		if !safeMode {
			detected = st.Detect == nil || st.Detect(ctx, r, cfg)
		}
		catalog = append(catalog, ProviderInfo{
			ID: st.ID, Name: st.Name, ShortName: st.ShortName,
			Lane: st.Lane, Custom: true, Active: detected, Autonomy: st.Autonomy,
		})
		if detected {
			active = append(active, st)
		}
	}

	// Stably group non-wrapup steps by LaneOrder so auto-discovered/custom steps
	// (like agy-cli in toolchains) sit under their lane header instead of splitting lanes.
	grouped := make([]*engine.Step, 0, len(active)+2)
	for _, lane := range state.LaneOrder {
		if lane == state.LaneWrapup {
			continue
		}
		for _, st := range active {
			if st.Lane == lane {
				grouped = append(grouped, st)
			}
		}
	}
	// Preserve any step with an unrecognized custom lane just in case.
	for _, st := range active {
		known := false
		for _, lane := range state.LaneOrder {
			if st.Lane == lane {
				known = true
				break
			}
		}
		if !known {
			grouped = append(grouped, st)
		}
	}
	active = grouped

	// Barrier wrap-up steps: housekeeping waits for all non-wrapup steps, final-check waits for housekeeping.
	var upIDs []string
	for _, st := range active {
		upIDs = append(upIDs, st.ID)
	}
	hk := housekeepingStep(brew, upIDs)
	fc := finalCheckStep(brew)
	for _, st := range []*engine.Step{hk, fc} {
		disabled := cfg.IsStepDisabled(st.ID)
		catalog = append(catalog, ProviderInfo{
			ID: st.ID, Name: st.Name, ShortName: st.ShortName,
			Lane: st.Lane, Active: !disabled, Autonomy: st.Autonomy,
		})
		if !disabled {
			active = append(active, st)
		}
	}

	return active, catalog
}

// ParseHumanInterval parses human intervals like "30m", "24h", "7d", or "2w".
func ParseHumanInterval(raw string) (time.Duration, bool) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return 0, false
	}
	if strings.HasSuffix(s, "w") {
		n, err := parsePositiveInt(strings.TrimSuffix(s, "w"))
		if err == nil && n > 0 {
			return time.Duration(n) * 7 * 24 * time.Hour, true
		}
		return 0, false
	}
	if strings.HasSuffix(s, "d") {
		n, err := parsePositiveInt(strings.TrimSuffix(s, "d"))
		if err == nil && n > 0 {
			return time.Duration(n) * 24 * time.Hour, true
		}
		return 0, false
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, false
	}
	return d, true
}

func parsePositiveInt(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("not a positive int")
	}
	return n, nil
}

func buildCustomStep(cs config.CustomStep) *engine.Step {
	lane := state.LaneToolchains
	switch strings.ToLower(cs.Lane) {
	case "brew":
		lane = state.LaneBrew
	case "system":
		lane = state.LaneSystem
	case "services":
		lane = state.LaneServices
	case "wrapup":
		lane = state.LaneWrapup
	}
	name := cs.Name
	if name == "" {
		name = cs.ID
	}
	short := cs.ShortName
	if short == "" {
		short = name
	}
	timeout := time.Duration(cs.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 180 * time.Second
	}
	minInterval, hasInterval := ParseHumanInterval(cs.Interval)

	var detect func(context.Context, runner.Runner, *config.Config) bool
	if len(cs.Requires) > 0 || cs.CheckCmd != "" {
		reqs := append([]string(nil), cs.Requires...)
		checkCmd := cs.CheckCmd
		detect = func(ctx context.Context, r runner.Runner, _ *config.Config) bool {
			for _, bin := range reqs {
				bin = strings.TrimSpace(bin)
				if bin == "" {
					continue
				}
				if _, err := r.LookPath(bin); err != nil {
					return false
				}
			}
			if checkCmd != "" {
				return r.Run(ctx, runner.CmdSpec{Name: "bash", Args: []string{"-c", checkCmd}, Timeout: 10 * time.Second}).ExitCode == 0
			}
			return true
		}
	}

	return &engine.Step{
		ID:        cs.ID,
		Name:      name,
		ShortName: short,
		Lane:      lane,
		DependsOn: cs.DependsOn,
		Autonomy:  engine.AutonomyInteractiveOnly,
		Detect:    detect,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if hasInterval && sc.Store != nil && !sc.DryRun {
				if ds, err := sc.Store.LoadDaemonState(); err == nil && ds != nil {
					if last, ok := ds.CustomStepLastRun[cs.ID]; ok && !last.IsZero() {
						if elapsed := time.Since(last); elapsed < minInterval {
							sc.Note(fmt.Sprintf("Skipped (ran %s ago; interval %s)", elapsed.Truncate(time.Minute), cs.Interval))
							sc.SetHeadline("interval not elapsed (" + cs.Interval + ")")
							return
						}
					}
				}
			}
			var before string
			if cs.VersionCmd != "" {
				before = firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: "bash", Args: []string{"-c", cs.VersionCmd}, Timeout: 10 * time.Second}).Output)
			}
			if sc.DryRun {
				sc.OK(fmt.Sprintf("%s ready (dry-run%s)", name, func() string {
					if before != "" {
						return ", on " + before
					}
					return ""
				}()))
				sc.SetHeadline(fallbackStr(before, "ready") + " (dry-run)")
				return
			}
			res := sc.RunCmd(ctx, runner.CmdSpec{Name: "bash", Args: []string{"-c", cs.UpdateCmd}, Timeout: timeout})
			if res.ExitCode != 0 {
				sc.Warn(fmt.Sprintf("%s failed: %s", name, firstErrorLine(res.Output, res.ExitCode)))
				if cs.FixHint != "" {
					sc.AddFix(cs.FixHint)
				} else {
					sc.AddFix(cs.UpdateCmd)
				}
				sc.SetHeadline("update failed")
				return
			}
			if hasInterval && sc.Store != nil {
				_ = sc.Store.UpdateDaemonState(func(ds *state.DaemonState) {
					ds.CustomStepLastRun[cs.ID] = time.Now()
				})
			}
			after := before
			if cs.VersionCmd != "" {
				after = firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: "bash", Args: []string{"-c", cs.VersionCmd}, Timeout: 10 * time.Second}).Output)
			}
			if before != "" && after != "" && before != after {
				sc.OK(fmt.Sprintf("%s %s -> %s", name, before, after))
				sc.AddChange(state.Change{Group: name, Old: before, New: after})
				sc.SetHeadline(fmt.Sprintf("%s -> %s", before, after))
			} else if after != "" {
				sc.OK(fmt.Sprintf("%s current (%s)", name, after))
				sc.AddCurrent(name, after)
				sc.SetHeadline(after + " (current)")
			} else {
				sc.OK(name + " updated")
				sc.SetHeadline("updated")
			}
		},
	}
}

// ---- Shared small helpers ----

func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(l); t != "" {
			return t
		}
	}
	return ""
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			return t
		}
	}
	return ""
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(l); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func firstErrorLine(out string, exitCode int) string {
	for _, l := range strings.Split(out, "\n") {
		low := strings.ToLower(l)
		if strings.Contains(low, "error:") || strings.Contains(low, "failed") || strings.Contains(low, "fatal:") {
			clean := runner.CleanActivityLine(l)
			if i := strings.Index(strings.ToLower(clean), "error:"); i >= 0 {
				clean = strings.TrimSpace(clean[i+6:])
			}
			if clean != "" {
				if len(clean) > 120 {
					clean = clean[:120]
				}
				return clean
			}
		}
	}
	return fmt.Sprintf("exit %d, see log", exitCode)
}

func fallbackStr(v, fb string) string {
	if strings.TrimSpace(v) == "" {
		return fb
	}
	return v
}

func plural(n int, singular, pl string) string {
	if n == 1 {
		return "1 " + singular
	}
	return fmt.Sprintf("%d %s", n, pl)
}

func extractKV(out, prefix string) string {
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(l, prefix))
		}
	}
	return ""
}

func normalizeSizeSpace(s string) string {
	s = strings.TrimSpace(s)
	for i, r := range s {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
			if i > 0 && s[i-1] != ' ' {
				return s[:i] + " " + s[i:]
			}
			return s
		}
	}
	return s
}

func countNonIndented(out string) int {
	n := 0
	for _, l := range strings.Split(out, "\n") {
		if l != "" && l[0] != ' ' && l[0] != '-' && l[0] != '\t' {
			n++
		}
	}
	return n
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func hasJSONDeps(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var p struct {
		Dependencies map[string]interface{} `json:"dependencies"`
	}
	return json.Unmarshal(data, &p) == nil && len(p.Dependencies) > 0
}

func hasJSONRequire(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var p struct {
		Require map[string]interface{} `json:"require"`
	}
	return json.Unmarshal(data, &p) == nil && len(p.Require) > 0
}

// CompareSemver compares dot-separated numeric versions (e.g. "v24.21.0" vs "v24.22.1", "3.7.7" vs "3.10.0").
func CompareSemver(a, b string) int {
	pa := splitVersionNums(a)
	pb := splitVersionNums(b)
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		var va, vb int
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va < vb {
			return -1
		}
		if va > vb {
			return 1
		}
	}
	return 0
}

func splitVersionNums(v string) []int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+, "); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	nums := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			// Take leading digits if suffix attached (e.g. "2b1").
			digits := ""
			for _, r := range p {
				if r >= '0' && r <= '9' {
					digits += string(r)
				} else {
					break
				}
			}
			n, _ = strconv.Atoi(digits)
		}
		nums = append(nums, n)
	}
	return nums
}
