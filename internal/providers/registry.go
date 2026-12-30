package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	Disabled       bool
	NeedsSudo      bool
	Autonomy       engine.Autonomy
}

func isStepPolicyDisabled(id string, cfg *config.Config) bool {
	if cfg == nil {
		return false
	}
	if cfg.IsStepDisabled(id) {
		return true
	}
	switch id {
	case "rust":
		return !cfg.UpdateRust
	case "uv":
		return !cfg.UpdateUVTools
	case "pipx":
		return !cfg.UpdatePipx
	case "bun":
		return !cfg.UpdateBun
	case "go-tools":
		return !cfg.UpdateGoTools
	case "shell-plugins":
		return !cfg.UpdateOMZ
	case "editor-extensions":
		return !cfg.UpdateEditorExtensions
	case "macos-updates":
		return !cfg.ReportMacOS
	case "mas":
		return !cfg.UpdateMAS
	case "apps-audit":
		return !cfg.AuditUnmanagedApps
	case "docker":
		return cfg.SkipDocker || cfg.IsStepDisabled("orbstack")
	case "containers":
		return cfg.SkipDocker || cfg.IsStepDisabled("supabase-containers")
	case "macports":
		return !cfg.UpdateMacPorts
	}
	return false
}

// BuildSteps constructs the full DAG of active built-in, auto-discovered, and custom steps.
// Optional ecosystems only activate when detected on the user's Mac so every machine gets
// a clean, tailored step list with zero "not installed" clutter.
func BuildSteps(ctx context.Context, cfg *config.Config, r runner.Runner, brew *BrewEnv) ([]*engine.Step, []ProviderInfo) {
	return BuildStepsForMode(ctx, cfg, r, brew, false)
}

func builtinCoreSteps(cfg *config.Config, r runner.Runner, brew *BrewEnv, safeMode bool) []*engine.Step {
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
			withDetect(supabaseCLIStep(brew), func(_ context.Context, rr runner.Runner, _ *config.Config) bool {
				_, err := rr.LookPath("supabase")
				return err == nil
			}),
		)
	}
	core = append(core,
		withDetect(claudeStep(brew), func(_ context.Context, rr runner.Runner, _ *config.Config) bool {
			if brew != nil {
				if _, err := os.Stat(brew.Claude); err == nil {
					return true
				}
				for _, cask := range []string{"claude-code@latest", "claude-code"} {
					if st, err := os.Stat(filepath.Join(brew.Prefix, "Caskroom", cask)); err == nil && st.IsDir() {
						return true
					}
				}
			}
			_, ok := resolveNativeClaudeBin(rr, brew)
			return ok
		}),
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
			_, ok := resolveUserToolBin(rr, "go", "/usr/local/go/bin/go")
			return ok
		}),
		withDetect(shellPluginsStep(), func(_ context.Context, rr runner.Runner, c *config.Config) bool {
			return hasAnyShellPluginManager(rr, c)
		}),
		withDetect(editorExtensionsStep(), func(_ context.Context, rr runner.Runner, c *config.Config) bool {
			if !c.UpdateEditorExtensions {
				return false
			}
			return hasAnyKnownEditor(rr)
		}),
		macOSStep(cfg, safeMode),
		masStep(),
		appsAuditStep(brew),
		dockerEngineStep(r),
		containersStep(),
		raycastStep(),
	)
	return core
}

func optionalEcosystemSteps(brew *BrewEnv) []*engine.Step {
	var optional []*engine.Step
	optional = append(optional, autoDiscoveredEcosystemSteps(brew)...)
	optional = append(optional, jsEcosystemSteps(brew)...)
	optional = append(optional, pythonEcosystemSteps(brew)...)
	optional = append(optional, jvmAndRubyEcosystemSteps(brew)...)
	optional = append(optional, systemsLangEcosystemSteps(brew)...)
	optional = append(optional, devopsEcosystemSteps(brew)...)
	optional = append(optional, tmuxPluginsStep(), nvimLazyStep(), vimPlugStep())
	return optional
}

// BuildStepsForMode constructs the DAG, skipping interactive-only custom step CheckCmd probes
// when safeMode is true so unattended daemon ticks never execute arbitrary user shell checks.
func BuildStepsForMode(ctx context.Context, cfg *config.Config, r runner.Runner, brew *BrewEnv, safeMode bool) ([]*engine.Step, []ProviderInfo) {
	var active []*engine.Step
	var catalog []ProviderInfo
	registerSteps := func(steps []*engine.Step, autoDiscovered bool) {
		for _, st := range steps {
			disabled := isStepPolicyDisabled(st.ID, cfg)
			detected := !disabled && (st.Detect == nil || st.Detect(ctx, r, cfg))
			catalog = append(catalog, ProviderInfo{
				ID: st.ID, Name: st.Name, ShortName: st.ShortName,
				Lane: st.Lane, AutoDiscovered: autoDiscovered, Active: detected,
				Disabled: disabled, NeedsSudo: st.NeedsSudo, Autonomy: st.Autonomy,
			})
			if detected {
				active = append(active, st)
			}
		}
	}

	registerSteps(builtinCoreSteps(cfg, r, brew, safeMode), false)

	// Auto-discovered optional ecosystems: activate seamlessly when installed!
	if cfg.AutoDiscoverEcosystems {
		registerSteps(optionalEcosystemSteps(brew), true)
	}

	// Track catalog/active step IDs so a custom step cannot shadow or collide with a built-in step.
	seenIDs := make(map[string]bool, len(catalog)+4)
	for _, p := range catalog {
		seenIDs[p.ID] = true
	}
	seenIDs["housekeeping"] = true
	seenIDs["final-check"] = true

	// Declarative custom steps from ~/.config/macup/config.toml (fail-closed: AutonomyInteractiveOnly).
	var knownIDs map[string]bool
	if len(cfg.CustomSteps) > 0 {
		knownIDs = knownStepIDs(cfg, catalog, brew)
	}
	for _, cs := range cfg.CustomSteps {
		if cs.ID == "" || cs.UpdateCmd == "" || seenIDs[cs.ID] {
			continue
		}
		seenIDs[cs.ID] = true
		st := buildCustomStep(cs)
		checkCustomDeps(st, knownIDs)
		disabled := cfg.IsStepDisabled(cs.ID)
		detected := false
		if !disabled && !safeMode {
			detected = st.Detect == nil || st.Detect(ctx, r, cfg)
		}
		catalog = append(catalog, ProviderInfo{
			ID: st.ID, Name: st.Name, ShortName: st.ShortName,
			Lane: st.Lane, Custom: true, Active: detected, Disabled: disabled, Autonomy: st.Autonomy,
		})
		if detected {
			active = append(active, st)
		}
	}

	// Dynamic mise ordering (zero forks, zero serialization for non-mise users):
	// if mise is active and another active step's primary binary lives inside mise's tree,
	// ensure mise finishes upgrading the runtime before that step runs.
	applyDynamicMiseDeps(active, r)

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
	var wrapup []*engine.Step
	for _, st := range active {
		if st.Lane == state.LaneWrapup {
			wrapup = append(wrapup, st)
		}
	}
	active = grouped

	// Barrier wrap-up steps: housekeeping waits for all non-wrapup steps, final-check waits for housekeeping.
	var upIDs []string
	for _, st := range active {
		upIDs = append(upIDs, st.ID)
	}

	// Custom wrap-up steps run after the updates and, unless they ask to follow
	// it, before housekeeping.
	updates := slices.Clone(upIDs)
	for _, st := range wrapup {
		if !slices.Contains(st.DependsOn, "housekeeping") && !slices.Contains(st.DependsOn, "final-check") {
			upIDs = append(upIDs, st.ID)
		}
		st.DependsOn = append(slices.Clone(st.DependsOn), updates...)
		active = append(active, st)
	}
	registerSteps([]*engine.Step{housekeepingStep(brew, upIDs), finalCheckStep(brew)}, false)

	return active, catalog
}

func applyDynamicMiseDeps(active []*engine.Step, r runner.Runner) {
	if r == nil || !slices.ContainsFunc(active, func(st *engine.Step) bool { return st.ID == "mise" }) {
		return
	}
	for _, st := range active {
		if st.ID == "mise" || slices.Contains(st.DependsOn, "mise") {
			continue
		}
		for _, bin := range stepPrimaryBins(st.ID) {
			if p, err := r.LookPath(bin); err == nil && isMiseManagedBinary(p) {
				st.DependsOn = append(slices.Clone(st.DependsOn), "mise")
				break
			}
		}
	}
}

var stepPrimaryBinsMap = map[string][]string{
	"rust":            {"rustup", "cargo"},
	"uv":              {"uv"},
	"uv-python":       {"uv"},
	"pipx":            {"pipx"},
	"bun":             {"bun"},
	"go-tools":        {"go"},
	"npm-global":      {"npm"},
	"pnpm-global":     {"pnpm"},
	"yarn-global":     {"yarn"},
	"gh-extensions":   {"gh"},
	"composer-global": {"composer"},
	"deno-self":       {"deno"},
	"flutter":         {"flutter"},
	"gcloud":          {"gcloud"},
	"poetry":          {"poetry"},
	"pdm":             {"pdm"},
	"pixi":            {"pixi"},
	"conda":           {"mamba", "conda"},
	"coursier":        {"cs"},
	"jbang":           {"jbang"},
	"ruby-gems":       {"gem"},
	"dotnet-tools":    {"dotnet"},
	"elixir-mix":      {"mix"},
	"juliaup":         {"juliaup"},
	"opam":            {"opam"},
	"elan":            {"elan"},
	"zvm":             {"zvm"},
	"proto":           {"proto"},
	"krew":            {"kubectl"},
	"helm-plugins":    {"helm"},
	"azure-cli":       {"az"},
	"cocoapods":       {"pod"},
	"tldr":            {"tldr"},
	"chezmoi-self":    {"chezmoi"},
	"supabase-cli":    {"supabase"},
	"claude-code":     {"claude"},
	"shell-plugins":   {"sheldon", "antidote", "fish"},
	"nvim-lazy":       {"nvim"},
	"vim-plug":        {"nvim", "vim"},
}

func stepPrimaryBins(id string) []string {
	return stepPrimaryBinsMap[id]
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
	rawDir := strings.TrimSpace(cs.Dir)
	resolveCustomDir := func() (string, bool) {
		if rawDir == "" {
			return "", true
		}
		d := expandHomePath(rawDir)
		st, err := os.Stat(d)
		if err != nil || !st.IsDir() {
			return d, false
		}
		return d, true
	}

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
				workDir, dirOK := resolveCustomDir()
				if !dirOK {
					return false
				}
				return r.Run(ctx, runner.CmdSpec{Name: "/bin/bash", Args: []string{"-c", checkCmd}, Dir: workDir, Timeout: 10 * time.Second}).ExitCode == 0
			}
			return true
		}
	}

	return &engine.Step{
		ID:          cs.ID,
		Name:        name,
		ShortName:   short,
		Lane:        lane,
		DependsOn:   cs.DependsOn,
		PreserveCWD: true,
		Autonomy:    engine.AutonomyInteractiveOnly,
		Detect:      detect,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			workDir, dirOK := resolveCustomDir()
			if !dirOK {
				sc.AddFailedPackage(state.FailedPackage{Kind: "other", Name: name, Reason: "working directory not found"})
				sc.Warn(fmt.Sprintf("%s working directory not found: %s", name, workDir))
				sc.SetHeadline("invalid dir")
				return
			}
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
				before = firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: "/bin/bash", Args: []string{"-c", cs.VersionCmd}, Dir: workDir, Timeout: 10 * time.Second}).Output)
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
			res := sc.RunCmd(ctx, runner.CmdSpec{Name: "/bin/bash", Args: []string{"-c", cs.UpdateCmd}, Dir: workDir, Timeout: timeout})
			if res.ExitCode != 0 {
				reason := firstErrorLine(res.Output, res.ExitCode)
				sc.AddFailedPackage(state.FailedPackage{Kind: "other", Name: name, Reason: reason})
				sc.Warn(fmt.Sprintf("%s failed: %s", name, reason))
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
				after = firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: "/bin/bash", Args: []string{"-c", cs.VersionCmd}, Dir: workDir, Timeout: 10 * time.Second}).Output)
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
			clean := runner.CleanActivityLine(runner.RedactSecrets(l))
			if i := strings.Index(strings.ToLower(clean), "error:"); i >= 0 {
				clean = strings.TrimSpace(clean[i+6:])
			}
			clean = runner.RedactSecrets(clean)
			if clean != "" {
				if runes := []rune(clean); len(runes) > 120 {
					clean = string(runes[:120])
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

func hasJSONObjectKey(path, key string) bool {
	data, ok := readBoundedRegularFile(path, 256*1024)
	if !ok {
		return false
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(data, &doc) != nil {
		return false
	}
	raw, ok := doc[key]
	if !ok {
		return false
	}
	var entries map[string]json.RawMessage
	return json.Unmarshal(raw, &entries) == nil && len(entries) > 0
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
