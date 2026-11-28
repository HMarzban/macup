package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/harvey/macup/internal/config"
	"github.com/harvey/macup/internal/engine"
	"github.com/harvey/macup/internal/runner"
	"github.com/harvey/macup/internal/state"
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
}

// BuildSteps constructs the full DAG of active built-in, auto-discovered, and custom steps.
func BuildSteps(ctx context.Context, cfg *config.Config, r runner.Runner, brew *BrewEnv) ([]*engine.Step, []ProviderInfo) {
	var core []*engine.Step
	if brew != nil {
		core = append(core,
			brewUpdateStep(brew),
			brewUpgradeStep(brew),
			brewCleanupStep(brew),
			brewNPMStep(brew),
			claudeStep(brew),
			supabaseCLIStep(brew),
		)
	}
	core = append(core,
		nvmStep(),
		rustStep(),
		uvStep(),
		pipxStep(),
		bunStep(brew),
		goToolsStep(),
		shellPluginsStep(),
		editorExtensionsStep(),
		macOSStep(),
		masStep(),
		appsAuditStep(brew),
		orbstackStep(),
		containersStep(),
		raycastStep(),
	)

	var active []*engine.Step
	var catalog []ProviderInfo

	for _, st := range core {
		disabled := cfg.IsStepDisabled(st.ID)
		catalog = append(catalog, ProviderInfo{
			ID: st.ID, Name: st.Name, ShortName: st.ShortName,
			Lane: st.Lane, Active: !disabled, NeedsSudo: st.NeedsSudo,
		})
		if !disabled {
			active = append(active, st)
		}
	}

	// Auto-discovered optional ecosystems: activate seamlessly when installed!
	if cfg.AutoDiscoverEcosystems {
		optional := append(autoDiscoveredEcosystemSteps(brew), nvimLazyStep())
		for _, st := range optional {
			disabled := cfg.IsStepDisabled(st.ID)
			detected := !disabled && (st.Detect == nil || st.Detect(ctx, r, cfg))
			catalog = append(catalog, ProviderInfo{
				ID: st.ID, Name: st.Name, ShortName: st.ShortName,
				Lane: st.Lane, AutoDiscovered: true, Active: detected, NeedsSudo: st.NeedsSudo,
			})
			if detected {
				active = append(active, st)
			}
		}
	}

	// Declarative custom steps from ~/.config/macup/config.toml.
	for _, cs := range cfg.CustomSteps {
		if cs.ID == "" || cs.UpdateCmd == "" || cfg.IsStepDisabled(cs.ID) {
			continue
		}
		st := buildCustomStep(cs)
		detected := st.Detect == nil || st.Detect(ctx, r, cfg)
		catalog = append(catalog, ProviderInfo{
			ID: st.ID, Name: st.Name, ShortName: st.ShortName,
			Lane: st.Lane, Custom: true, Active: detected,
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
			Lane: st.Lane, Active: !disabled,
		})
		if !disabled {
			active = append(active, st)
		}
	}

	return active, catalog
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

	var detect func(context.Context, runner.Runner, *config.Config) bool
	if cs.CheckCmd != "" {
		detect = func(ctx context.Context, r runner.Runner, _ *config.Config) bool {
			return r.Run(ctx, runner.CmdSpec{Name: "bash", Args: []string{"-c", cs.CheckCmd}, Timeout: 10 * time.Second}).ExitCode == 0
		}
	}

	return &engine.Step{
		ID:        cs.ID,
		Name:      name,
		ShortName: short,
		Lane:      lane,
		DependsOn: cs.DependsOn,
		Detect:    detect,
		Run: func(ctx context.Context, sc *engine.StepContext) {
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
