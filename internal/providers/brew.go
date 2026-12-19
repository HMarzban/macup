package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const claudePkg = "@anthropic-ai/claude-code"

// BrewEnv holds resolved Homebrew paths and base environment.
type BrewEnv struct {
	Bin              string
	Prefix           string
	NPM              string
	Node             string
	Claude           string
	IsWorkbrew       bool
	vulnsUnsupported atomic.Bool
}

func isExecutableRegularFile(p string) bool {
	if !filepath.IsAbs(p) || strings.ContainsAny(p, "\r\n\x00") {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Mode()&0o111 != 0
}

// FindBrew locates Homebrew (honoring Workbrew wrappers before standard prefixes)
// and builds a deterministic environment.
func FindBrew(cfg *config.Config, r runner.Runner) (*BrewEnv, []string, error) {
	bin := strings.TrimSpace(cfg.BrewBin)
	isWorkbrew := false
	if bin == "" {
		if wrapper := strings.TrimSpace(os.Getenv("HOMEBREW_FORCE_BREW_WRAPPER")); wrapper != "" && isExecutableRegularFile(wrapper) {
			bin = wrapper
			if strings.Contains(strings.ToLower(wrapper), "workbrew") {
				isWorkbrew = true
			}
		}
	}
	if bin == "" {
		for _, cand := range []string{"/opt/workbrew/bin/brew", "/opt/homebrew/bin/brew", "/usr/local/bin/brew"} {
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				bin = cand
				if cand == "/opt/workbrew/bin/brew" {
					isWorkbrew = true
				}
				break
			}
		}
	}
	if bin == "" {
		if p, err := r.LookPath("brew"); err == nil {
			bin = p
		}
	}
	if bin == "" {
		return nil, nil, fmt.Errorf("Homebrew not found")
	}
	if strings.Contains(strings.ToLower(bin), "workbrew") {
		isWorkbrew = true
	}

	// Zero-fork fast path for canonical Homebrew prefixes (/opt/homebrew, /usr/local):
	// avoid spawning Ruby (`brew --prefix`, ~350ms) on every macup invocation!
	prefix := ""
	switch bin {
	case "/opt/homebrew/bin/brew":
		if st, err := os.Stat("/opt/homebrew/Cellar"); err == nil && st.IsDir() {
			prefix = "/opt/homebrew"
		}
	case "/usr/local/bin/brew":
		if st, err := os.Stat("/usr/local/Cellar"); err == nil && st.IsDir() {
			prefix = "/usr/local"
		}
	}
	if prefix == "" {
		res := r.Run(context.Background(), runner.CmdSpec{Name: bin, Args: []string{"--prefix"}, Timeout: 10 * time.Second})
		if res.ExitCode == 0 {
			for _, ln := range nonEmptyLines(res.Output) {
				if filepath.IsAbs(ln) {
					prefix = ln
				}
			}
		}
	}
	if prefix == "" && isWorkbrew {
		for _, fallback := range []string{"/opt/homebrew", "/usr/local"} {
			if st, err := os.Stat(filepath.Join(fallback, "Cellar")); err == nil && st.IsDir() {
				prefix = fallback
				break
			}
		}
	}
	if prefix == "" {
		prefix = filepath.Dir(filepath.Dir(bin))
	}

	var pathParts []string
	if binDir := filepath.Dir(bin); binDir != "" && binDir != filepath.Join(prefix, "bin") {
		pathParts = append(pathParts, binDir)
	}
	pathParts = append(pathParts,
		filepath.Join(prefix, "bin"),
		filepath.Join(prefix, "sbin"),
	)
	pathParts = append(pathParts, userToolchainPathDirs()...)
	if origPath := strings.TrimSpace(os.Getenv("PATH")); origPath != "" {
		pathParts = append(pathParts, origPath)
	}
	newPath := strings.Join(pathParts, ":")

	// Start from os.Environ(), strip HOMEBREW_NO_INSTALLED_DEPENDENTS_CHECK so linkage
	// breakage is caught, and enforce non-interactive deterministic Homebrew flags.
	var env []string
	overrides := map[string]string{
		"PATH":                    newPath,
		"NONINTERACTIVE":          "1",
		"HOMEBREW_NO_ASK":         "1",
		"HOMEBREW_NO_AUTO_UPDATE": "1",
		"HOMEBREW_NO_ENV_HINTS":   "1",
		"NVM_DIR":                 cfg.NVMDir,
		"LC_CTYPE":                "en_US.UTF-8",
	}
	for _, kv := range os.Environ() {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || k == "HOMEBREW_NO_INSTALLED_DEPENDENTS_CHECK" {
			continue
		}
		if _, ov := overrides[k]; ov {
			continue
		}
		env = append(env, kv)
	}
	for k, v := range overrides {
		env = append(env, k+"="+v)
	}

	return &BrewEnv{
		Bin:        bin,
		Prefix:     prefix,
		NPM:        filepath.Join(prefix, "bin", "npm"),
		Node:       filepath.Join(prefix, "bin", "node"),
		Claude:     filepath.Join(prefix, "bin", "claude"),
		IsWorkbrew: isWorkbrew,
	}, env, nil
}

// BrewOutdatedJSON matches `brew outdated --json=v2 [--greedy]`.
type BrewOutdatedJSON struct {
	Formulae []BrewOutdatedFormula `json:"formulae"`
	Casks    []BrewOutdatedCask    `json:"casks"`
}

type BrewOutdatedFormula struct {
	Name              string   `json:"name"`
	InstalledVersions []string `json:"installed_versions"`
	CurrentVersion    string   `json:"current_version"`
	Pinned            bool     `json:"pinned"`
	PinnedVersion     string   `json:"pinned_version"`
}

type BrewOutdatedCask struct {
	Name              string   `json:"name"`
	InstalledVersions []string `json:"installed_versions"`
	CurrentVersion    string   `json:"current_version"`
}

// ParseBrewOutdatedJSON parses `brew outdated --json=v2` output safely.
func ParseBrewOutdatedJSON(raw string) (*BrewOutdatedJSON, error) {
	start := strings.IndexByte(raw, '{')
	if start < 0 {
		return nil, fmt.Errorf("missing Homebrew inventory")
	}
	var out BrewOutdatedJSON
	if err := json.Unmarshal([]byte(raw[start:]), &out); err != nil {
		return nil, err
	}
	if out.Formulae == nil && out.Casks == nil {
		return nil, fmt.Errorf("missing Homebrew formulae and casks")
	}
	return &out, nil
}

// FormatBrewVersionBump formats old -> new cleanly without creating "0.0.424 -> 0.0.424".
func FormatBrewVersionBump(installed []string, current string) (oldV, newV, display string) {
	if len(installed) > 0 {
		oldV = installed[len(installed)-1]
	}
	newV = strings.TrimSpace(current)
	if oldV == "" && newV == "" {
		return "", "", "updated"
	}
	if oldV == "" {
		return "", newV, newV
	}
	if newV == "" {
		return oldV, "", "updated"
	}

	// Only strip build suffix (",abc123") when the stripped base versions actually differ.
	sOld := stripBuildSuffix(oldV)
	sNew := stripBuildSuffix(newV)
	if sOld != sNew {
		return sOld, sNew, fmt.Sprintf("%s -> %s", sOld, sNew)
	}
	if oldV != newV {
		return oldV, newV, fmt.Sprintf("%s -> %s", oldV, newV)
	}
	// Auto-updating cask where installed == current (e.g. ollama-app 0.40.18 != 0.40.18).
	return oldV, newV, fmt.Sprintf("%s (rebuilt)", newV)
}

func stripBuildSuffix(v string) string {
	if i := strings.IndexByte(v, ','); i >= 0 {
		return v[:i]
	}
	return v
}

func brewGreedyFlag(mode string) string {
	switch config.NormalizeGreedyCasks(mode) {
	case "all":
		return "--greedy"
	case "auto-updates":
		return "--greedy-auto-updates"
	default:
		return ""
	}
}

func queryBrewOutdated(ctx context.Context, r runner.Runner, brewBin, greedyMode string) (*BrewOutdatedJSON, error) {
	args := []string{"outdated", "--json=v2"}
	if flag := brewGreedyFlag(greedyMode); flag != "" {
		args = append(args, flag)
	}
	res := r.Run(ctx, runner.CmdSpec{
		Name:    brewBin,
		Args:    args,
		Env:     []string{"SUDO_ASKPASS=/usr/bin/false"},
		Timeout: 45 * time.Second,
	})
	if res.ExitCode != 0 || res.TimedOut || res.Stalled {
		return nil, fmt.Errorf("brew outdated failed (exit %d)", res.ExitCode)
	}
	return ParseBrewOutdatedJSON(res.Output)
}

var (
	reBrewUpdated = regexp.MustCompile(`Updated Homebrew from (\S+).* to (\S+)`)
	reBrewTaps    = regexp.MustCompile(`(?m)^Updated (\d+) taps?`)
	reBrewFreed   = regexp.MustCompile(`(?:freed|would free) approximately ([0-9.]+ ?[KMGT]?B)`)
	reVersionNum  = regexp.MustCompile(`^v?\d+\.\d+`)
)

func brewUpdateStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:        "brew-update",
		Name:      "Homebrew: update & plan",
		ShortName: "Homebrew update",
		Lane:      state.LaneBrew,
		Autonomy:  engine.AutonomySafe,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			// Capture supabase CLI version before upgrades for accurate diff if needed.
			if _, err := sc.Runner.LookPath("supabase"); err == nil {
				sbRes := sc.Runner.Run(ctx, runner.CmdSpec{Name: "supabase", Args: []string{"--version"}, Timeout: 5 * time.Second})
				if v := firstLine(sbRes.Output); v != "" {
					sc.Shared.SetExtra("supabase_before", v)
				}
			}

			// PrefetchPlan handoff: when a background prefetch plan is <30m old AND local
			// Cellar/Caskroom/Pinned/APICatalog mtimes + config hash match identically,
			// reuse it cleanly without repeating `brew update` + `brew outdated`!
			if !sc.DryRun && !sc.SafeMode && sc.Plan != nil {
				now := time.Now()
				if sc.Plan.IsBrewFresh(now, CurrentPlanFingerprint(sc.Config, brew), 30*time.Minute) {
					if out, err := ParseBrewOutdatedJSON(string(sc.Plan.BrewOutdated)); err == nil && out != nil {
						nf, nc := publishOutdated(sc, out)
						sc.Shared.SetExtra("brew_plan_reused", "1")
						ageMin := int(now.Sub(sc.Plan.GeneratedAt).Minutes())
						sc.OK(fmt.Sprintf("Reused fresh prefetch plan (%dm ago): %d formulae, %d casks", ageMin, nf, nc))
						sc.SetHeadline(fmt.Sprintf("reused prefetch plan (%dm ago)", ageMin))
						return
					}
				}
			}

			if sc.DryRun {
				sc.SetActivity("checking outdated Homebrew packages…")
				out, err := queryBrewOutdated(ctx, sc.Runner, brew.Bin, sc.Config.GreedyCasks)
				if err != nil {
					sc.Warn("brew outdated check failed: " + err.Error())
					return
				}
				nf, nc := publishOutdated(sc, out)
				sc.OK(fmt.Sprintf("Planned %d formulae, %d casks", nf, nc))
				sc.SetHeadline(fmt.Sprintf("%d formulae, %d casks outdated (dry-run)", nf, nc))
				return
			}

			res := sc.RunCmdSmart(ctx, runner.CmdSpec{
				Name:    brew.Bin,
				Args:    []string{"update"},
				Env:     []string{"SUDO_ASKPASS=/usr/bin/false"},
				Timeout: 120 * time.Second,
			})

			var parts []string
			if m := reBrewUpdated.FindStringSubmatch(res.Output); len(m) == 3 {
				from := strings.TrimSuffix(m[1], ".")
				to := strings.TrimSuffix(m[2], ".")
				sc.AddChange(state.Change{Group: "Homebrew", Old: from, New: to})
				parts = append(parts, fmt.Sprintf("Homebrew %s -> %s", from, to))
			} else {
				verRes := sc.Runner.Run(ctx, runner.CmdSpec{Name: brew.Bin, Args: []string{"--version"}, Timeout: 5 * time.Second})
				if fields := strings.Fields(firstLine(verRes.Output)); len(fields) >= 2 {
					sc.AddCurrent("Homebrew", fields[1])
					parts = append(parts, "Homebrew "+fields[1])
				}
			}
			if m := reBrewTaps.FindStringSubmatch(res.Output); len(m) == 2 {
				n := m[1]
				word := "taps"
				if n == "1" {
					word = "tap"
				}
				parts = append(parts, fmt.Sprintf("%s %s updated", n, word))
			}
			if strings.Contains(res.Output, "Already up-to-date") {
				parts = append(parts, "already up to date")
			}

			if res.ExitCode == 0 && !res.TimedOut && !res.Stalled {
				sc.OK("Homebrew and taps updated")
			} else {
				sc.MarkIncomplete()
				sc.Warn("brew update reported errors: " + firstErrorLine(res.Output, res.ExitCode))
				sc.AddFix("brew update")
			}

			// Immediately query outdated JSON so downstream steps (orbstack, raycast, brew-upgrade)
			// know right away whether they need to wait or can start immediately!
			sc.SetActivity("checking outdated formulae and casks…")
			if out, err := queryBrewOutdated(ctx, sc.Runner, brew.Bin, sc.Config.GreedyCasks); err == nil {
				publishOutdated(sc, out)
			}

			if len(parts) > 0 {
				sc.SetHeadline(strings.Join(parts, " · "))
			}
		},
	}
}

func publishOutdated(sc *engine.StepContext, out *BrewOutdatedJSON) (int, int) {
	if out == nil {
		return 0, 0
	}
	var fs, cs []string
	for _, f := range out.Formulae {
		if !f.Pinned {
			fs = append(fs, f.Name)
		}
	}
	for _, c := range out.Casks {
		if !sc.Config.IsIgnored(sc.Config.IgnoreCasks, c.Name) {
			cs = append(cs, c.Name)
		}
	}
	sc.Shared.SetOutdated(fs, cs)
	if raw, err := json.Marshal(out); err == nil {
		sc.Shared.SetExtra("brew_outdated_json", string(raw))
	}
	return len(fs), len(cs)
}

func brewCleanupStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:        "brew-cleanup",
		Name:      "Homebrew: cleanup",
		ShortName: "Homebrew cleanup",
		Lane:      state.LaneBrew,
		DependsOn: []string{"brew-upgrade", "supabase-cli"},
		LocalOnly: true,
		Autonomy:  engine.AutonomyInteractiveOnly,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			retentionDays := 7
			if sc.Config != nil && sc.Config.Schedule.RollbackRetentionDays > 0 {
				retentionDays = sc.Config.Schedule.RollbackRetentionDays
			}

			protected := make(map[string]bool)
			protect := func(name string) {
				if name = strings.ToLower(strings.TrimSpace(name)); name != "" {
					protected[name] = true
					protected[normalizeBrewFormulaName(name)] = true
				}
			}
			if sc.Store != nil {
				var err error
				protected, err = sc.Store.LoadProtectedRollbackFormulae(time.Now())
				if err != nil {
					sc.Warn("Skipped cleanup because rollback records could not be read")
					return
				}
				ds, err := sc.Store.LoadDaemonState()
				if err != nil {
					sc.Warn("Skipped cleanup because staged updates could not be read")
					return
				}
				for key, staged := range ds.StagedCasks {
					protect(key)
					protect(staged.Token)
				}
			}
			for _, name := range sc.Shared.DeferredPackages() {
				protect(name)
			}

			// Never run `--prune=all` if deferred/staged packages exist or rollback retention is active!
			// Also note: `brew cleanup` without package args ALWAYS deletes old Cellar kegs regardless of `--prune=N`,
			// so when active rollback formulae or staged casks exist, pass only unprotected targets explicitly.
			pruneArg := fmt.Sprintf("--prune=%d", retentionDays)
			restricted := len(protected) > 0
			if !restricted && (sc.Config == nil || sc.Config.Schedule.RollbackRetentionDays <= 0) {
				pruneArg = "--prune=all"
			}

			args := []string{"cleanup", pruneArg}
			timeout := 180 * time.Second
			if sc.DryRun {
				args = append(args, "-n")
				timeout = 60 * time.Second
			}
			if restricted {
				unprotected := listUnprotectedCleanupTargets(brew.Prefix, protected)
				if len(unprotected) == 0 {
					sc.OK("No unprotected packages to clean")
					sc.SetHeadline("no unprotected packages")
					return
				}
				args = append(args, "--")
				args = append(args, unprotected...)
				sc.Note("Excluded packages with rollback backups or deferred updates")
			}

			res := sc.RunCmd(ctx, runner.CmdSpec{
				Name:    brew.Bin,
				Args:    args,
				Env:     []string{"SUDO_ASKPASS=/usr/bin/false"},
				Timeout: timeout,
			})
			if res.ExitCode != 0 {
				sc.Warn("brew cleanup reported errors: " + firstErrorLine(res.Output, res.ExitCode))
				if !restricted && !sc.DryRun {
					sc.AddFix("brew cleanup " + pruneArg)
				}
			} else if sc.DryRun {
				if m := reBrewFreed.FindStringSubmatch(res.Output); len(m) == 2 {
					freed := normalizeSizeSpace(m[1])
					sc.OK("Would free " + freed)
					sc.SetHeadline("would free " + freed)
				} else {
					sc.OK("Nothing old to remove")
					sc.SetHeadline("nothing old to remove")
				}
			} else {
				sc.OK("Old versions and caches removed")
				if m := reBrewFreed.FindStringSubmatch(res.Output); len(m) == 2 {
					freed := normalizeSizeSpace(m[1])
					sc.AddHealth("brewfreed", freed)
					sc.SetHeadline("old versions removed, freed " + freed)
				} else {
					sc.SetHeadline("nothing old to remove")
				}
			}
		},
	}
}

func listUnprotectedCleanupTargets(brewPrefix string, protected map[string]bool) []string {
	cat := LoadBrew7Catalog()
	formulae := listUnprotectedCellarFormulae(brewPrefix, protected, cat)
	seen := make(map[string]bool, len(formulae))
	targets := make([]string, 0, len(formulae))
	for _, f := range formulae {
		low := strings.ToLower(f)
		if !seen[low] {
			seen[low] = true
			targets = append(targets, f)
		}
	}
	entries, err := os.ReadDir(filepath.Join(brewPrefix, "Caskroom"))
	if err != nil || len(entries) == 0 {
		return targets
	}
	hasCatCasks := cat != nil && len(cat.Casks) > 0
	for _, e := range entries {
		tok := e.Name()
		if !e.IsDir() || !IsValidBrewToken(tok) {
			continue
		}
		low := strings.ToLower(tok)
		if seen[low] || protected[low] {
			continue
		}
		if hasCatCasks {
			if _, ok := cat.Casks[tok]; !ok {
				continue
			}
		}
		seen[low] = true
		targets = append(targets, tok)
	}
	return targets
}

func listUnprotectedCellarFormulae(brewPrefix string, protected map[string]bool, cat *Brew7Catalog) []string {
	entries, err := os.ReadDir(filepath.Join(brewPrefix, "Cellar"))
	if err != nil {
		return nil
	}
	hasCatFormulae := cat != nil && len(cat.Formulae) > 0
	var names []string
	for _, e := range entries {
		if !e.IsDir() || !IsValidBrewToken(e.Name()) {
			continue
		}
		if protected[strings.ToLower(e.Name())] {
			continue
		}
		// Skip third-party tap formulae not in the core Homebrew API catalog so explicit
		// positional args to `brew cleanup -- <targets>` never abort on Homebrew 7 untrusted taps.
		if hasCatFormulae {
			if _, ok := cat.Formulae[e.Name()]; !ok {
				continue
			}
		}
		names = append(names, e.Name())
	}
	return names
}

// npm can print warnings on stderr even when its stdout is valid.
func npmVersion(res runner.Result) string {
	v := strings.TrimSpace(res.Stdout)
	if !probeSucceeded(res) || !IsValidNodeVersion("v"+v) {
		return ""
	}
	return v
}

func latestNPMVersion(ctx context.Context, sc *engine.StepContext, npm, pkg string) string {
	if latest, ok := FetchLatestNPMPackageVersion(ctx, sc.Feeds, pkg); ok && IsValidNodeVersion("v"+latest) {
		return latest
	}
	res := sc.Runner.Run(ctx, runner.CmdSpec{
		Name: npm, Args: []string{"view", pkg, "version"}, Timeout: 20 * time.Second, SeparateStreams: true,
	})
	latest := npmVersion(res)
	if latest == "" {
		sc.MarkIncomplete()
	}
	return latest
}

func brewNPMStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:        "brew-npm",
		Name:      "Homebrew's npm",
		ShortName: "Homebrew npm",
		Lane:      state.LaneBrew,
		DependsOn: []string{"brew-upgrade"},
		Autonomy:  engine.AutonomyIdleOnly,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if _, err := os.Stat(brew.NPM); err != nil {
				sc.Note("Homebrew npm not installed")
				sc.SetHeadline("not installed")
				return
			}
			versionCmd := runner.CmdSpec{Name: brew.NPM, Args: []string{"-v"}, Timeout: 10 * time.Second, SeparateStreams: true}
			cur := npmVersion(sc.Runner.Run(ctx, versionCmd))
			if aborted, captive := sc.NetworkAborted(); aborted {
				reason := offlineReason(captive)
				sc.MarkIncomplete()
				sc.MarkNetworkError()
				sc.Warn(fmt.Sprintf("Skipped npm registry check (%s); npm left at %s", reason, fallbackStr(cur, "unknown")))
				sc.SetHeadline(reason + ", on " + fallbackStr(cur, "?"))
				return
			}
			if cur == "" {
				sc.MarkIncomplete()
				sc.Warn("Could not read the installed npm version")
				sc.SetHeadline("installed version unknown")
				return
			}
			latest := latestNPMVersion(ctx, sc, brew.NPM, "npm")
			if latest == "" {
				sc.Warn("npm registry unreachable; npm left at " + cur)
				sc.SetHeadline("registry unreachable, on " + cur)
				return
			}
			if cur == latest {
				sc.OK(fmt.Sprintf("npm already on latest (%s)", cur))
				sc.AddCurrent("npm (brew)", cur)
				sc.SetHeadline(cur + " (latest)")
				return
			}
			if sc.DryRun {
				sc.AddPendingUpdates(1)
				sc.OK(fmt.Sprintf("npm %s -> %s available", cur, latest))
				sc.SetHeadline(fmt.Sprintf("%s -> %s (dry-run)", cur, latest))
				return
			}
			res := sc.RunCmdSmart(ctx, runner.CmdSpec{Name: brew.NPM, Args: []string{"install", "-g", "npm@latest"}, Timeout: 120 * time.Second})
			after := npmVersion(sc.Runner.Run(ctx, versionCmd))
			if after == "" {
				sc.MarkIncomplete()
				sc.Warn("Could not verify the npm version after installation")
				sc.SetHeadline("installed version unknown")
			} else if probeSucceeded(res) && after != cur {
				sc.OK(fmt.Sprintf("npm %s -> %s", cur, after))
				sc.AddChange(state.Change{Group: "npm (brew)", Old: cur, New: after})
				sc.SetHeadline(fmt.Sprintf("%s -> %s", cur, after))
			} else {
				sc.Warn("npm update failed (on " + after + ")")
				sc.AddFix(brew.NPM + " install -g npm@latest")
				sc.SetHeadline("update failed, on " + after)
			}
		},
	}
}

func parseClaudeVersion(raw string) string {
	fields := strings.Fields(sanitizeVersion(raw))
	if len(fields) == 0 || !reVersionNum.MatchString(fields[0]) {
		return ""
	}
	return fields[0]
}

func claudeVersion(ctx context.Context, r runner.Runner, claudeBin string) string {
	res := r.Run(ctx, runner.CmdSpec{Name: claudeBin, Args: []string{"--version"}, Timeout: 10 * time.Second, SeparateStreams: true})
	if !probeSucceeded(res) {
		return ""
	}
	return parseClaudeVersion(res.Stdout)
}

func isBrewNPMClaude(brew *BrewEnv) bool {
	if brew == nil || brew.NPM == "" || brew.Claude == "" {
		return false
	}
	if _, err := os.Stat(brew.NPM); err != nil {
		return false
	}
	if _, err := os.Stat(brew.Claude); err != nil {
		return false
	}
	if info, err := os.Lstat(brew.Claude); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if resolved, err := filepath.EvalSymlinks(brew.Claude); err == nil && resolved != "" {
			slash := filepath.ToSlash(resolved)
			if strings.Contains(slash, "/.local/share/claude/") {
				return false
			}
			if !isBrewManagedBinary(resolved, brew) && !strings.Contains(slash, "/node_modules/") {
				return false
			}
		}
	}
	return true
}

func isVerifiedNativeClaudeBin(p string, brew *BrewEnv) bool {
	if !isExecutableRegularFile(p) {
		return false
	}
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil || !isExecutableRegularFile(resolved) {
		return false
	}
	if isSystemOrSIPPath(p) || isSystemOrSIPPath(resolved) {
		return false
	}
	for _, cand := range []string{p, resolved} {
		if strings.Contains(filepath.ToSlash(cand), "/node_modules/") {
			return false
		}
	}
	if isBrewManagedBinary(resolved, brew) {
		return false
	}
	if isBrewManagedBinary(p, brew) && !strings.Contains(filepath.ToSlash(resolved), "/.local/share/claude/") {
		return false
	}
	return true
}

func resolveNativeClaudeBin(r runner.Runner, brew *BrewEnv) (string, bool) {
	if home := userHomeDir(); home != "" && filepath.IsAbs(home) {
		localBin := filepath.Join(home, ".local", "bin", "claude")
		if isVerifiedNativeClaudeBin(localBin, brew) {
			return localBin, true
		}
	}
	if r != nil {
		if p, err := r.LookPath("claude"); err == nil && isVerifiedNativeClaudeBin(p, brew) {
			return p, true
		}
	}
	return "", false
}

func claudeStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:        "claude-code",
		Name:      "Claude Code",
		ShortName: "Claude Code",
		Lane:      state.LaneBrew,
		DependsOn: []string{"brew-upgrade", "brew-npm"},
		Autonomy:  engine.AutonomyIdleOnly,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			// 1. Homebrew Cask (local Caskroom stat, 0 Ruby subprocesses).
			if brew != nil && brew.Prefix != "" {
				for _, cask := range []string{"claude-code@latest", "claude-code"} {
					if st, err := os.Stat(filepath.Join(brew.Prefix, "Caskroom", cask)); err == nil && st.IsDir() {
						claudeBin := brew.Claude
						if claudeBin == "" {
							claudeBin = filepath.Join(brew.Prefix, "bin", "claude")
						}
						cur := claudeVersion(ctx, sc.Runner, claudeBin)
						if cur == "" {
							sc.Warn(fmt.Sprintf("Homebrew cask %s installed, but claude doesn't run", cask))
							sc.AddFix("brew reinstall --cask " + cask)
							sc.SetHeadline("broken (Homebrew cask)")
							return
						}
						sc.OK(fmt.Sprintf("Managed via Homebrew cask %s (%s)", cask, cur))
						if !sc.Shared.WasBrewUpgraded(cask) {
							sc.AddCurrent("Claude Code", cur)
						}
						sc.SetHeadline(fmt.Sprintf("%s (Homebrew cask)", cur))
						return
					}
				}
			}

			// 2. Homebrew npm global installation.
			if isBrewNPMClaude(brew) {
				cur := claudeVersion(ctx, sc.Runner, brew.Claude)
				if aborted, captive := sc.NetworkAborted(); aborted {
					reason := offlineReason(captive)
					sc.MarkIncomplete()
					sc.MarkNetworkError()
					if cur != "" {
						sc.Warn(fmt.Sprintf("Skipped Claude Code update check (%s); stays on %s", reason, cur))
						sc.SetHeadline(reason + ", on " + cur)
					} else {
						sc.Warn(fmt.Sprintf("Skipped Claude Code update check (%s) and Claude Code is broken", reason))
						sc.SetHeadline("broken, " + reason)
					}
					return
				}
				if cur == "" && sc.DryRun {
					sc.MarkIncomplete()
					sc.Warn("Could not read the installed Claude Code version")
					sc.SetHeadline("installed version unknown")
					return
				}
				latest := latestNPMVersion(ctx, sc, brew.NPM, claudePkg)
				if latest == "" {
					if cur != "" {
						sc.Warn("npm registry unreachable; Claude Code stays on " + cur)
						sc.SetHeadline("registry unreachable, on " + cur)
					} else {
						sc.Warn("npm registry unreachable and Claude Code is broken")
						sc.SetHeadline("broken, registry unreachable")
					}
					return
				}
				if cur == latest {
					sc.OK(fmt.Sprintf("Already on latest (%s)", cur))
					sc.AddCurrent("Claude Code", cur)
					sc.SetHeadline(cur + " (latest)")
					return
				}
				if sc.DryRun {
					sc.AddPendingUpdates(1)
					sc.OK(fmt.Sprintf("Claude Code %s -> %s available", fallbackStr(cur, "broken"), latest))
					sc.SetHeadline(fmt.Sprintf("%s -> %s (dry-run)", fallbackStr(cur, "broken"), latest))
					return
				}

				// Install via npm with --allow-scripts; verify version actually changed (fixes v3.1 false-positive bug).
				res := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name:    brew.NPM,
					Args:    []string{"install", "-g", "--allow-scripts=" + claudePkg, claudePkg + "@latest"},
					Timeout: 180 * time.Second,
				})
				after := claudeVersion(ctx, sc.Runner, brew.Claude)
				if after != latest {
					rootRes := sc.Runner.Run(ctx, runner.CmdSpec{Name: brew.NPM, Args: []string{"root", "-g"}, Timeout: 10 * time.Second})
					root := firstLine(rootRes.Output)
					if rootRes.ExitCode == 0 && filepath.IsAbs(root) {
						cjs := filepath.Join(root, claudePkg, "install.cjs")
						if _, err := os.Stat(cjs); err == nil {
							sc.RunCmd(ctx, runner.CmdSpec{Name: brew.Node, Args: []string{cjs}, Timeout: 120 * time.Second})
							after = claudeVersion(ctx, sc.Runner, brew.Claude)
						}
					}
				}

				if after == latest || (res.ExitCode == 0 && after != "" && after != cur) {
					sc.OK(fmt.Sprintf("Updated %s -> %s", fallbackStr(cur, "broken"), after))
					sc.AddChange(state.Change{Group: "Claude Code", Old: fallbackStr(cur, "broken"), New: after})
					sc.SetHeadline(fmt.Sprintf("%s -> %s", fallbackStr(cur, "broken"), after))
				} else {
					sc.Warn(fmt.Sprintf("Claude Code update failed (stayed on %s, wanted %s)", fallbackStr(cur, "broken"), latest))
					sc.AddFix(fmt.Sprintf("%s install -g --allow-scripts=%s %s@latest", brew.NPM, claudePkg, claudePkg))
					sc.SetHeadline("update failed, on " + fallbackStr(cur, "broken"))
				}
				return
			}

			// 3. Verified on-disk native binary (~/.local/bin/claude or non-brew non-node_modules executable).
			if nativeBin, ok := resolveNativeClaudeBin(sc.Runner, brew); ok {
				before := claudeVersion(ctx, sc.Runner, nativeBin)
				if sc.DryRun {
					sc.OK(fmt.Sprintf("Claude Code %s (native binary, dry-run)", fallbackStr(before, "installed")))
					sc.SetHeadline(fallbackStr(before, "native") + " (dry-run)")
					return
				}
				sc.SetHeadline(runVersionedSelfUpdate(ctx, sc, nativeBin, before, selfUpdateSpec{
					shortName:    "Claude Code",
					group:        "Claude Code",
					parseVersion: parseClaudeVersion,
					updateArgs:   []string{"update"},
					fixCmd:       runner.ShellQuote(nativeBin) + " update",
					timeout:      180 * time.Second,
					disableStall: true,
				}))
				return
			}

			sc.Note("Claude Code not installed")
			sc.SetHeadline("not installed")
		},
	}
}

func supabaseCLIStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:        "supabase-cli",
		Name:      "Supabase CLI",
		ShortName: "Supabase CLI",
		Lane:      state.LaneBrew,
		DependsOn: []string{"brew-upgrade"},
		Autonomy:  engine.AutonomySafe,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if _, err := sc.Runner.LookPath("supabase"); err != nil {
				sc.Note("Supabase CLI not installed (brew install supabase/tap/supabase)")
				sc.SetHeadline("not installed")
				return
			}
			before := sc.Shared.GetExtra("supabase_before")
			if before == "" {
				before = firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: "supabase", Args: []string{"--version"}, Timeout: 5 * time.Second}).Output)
			}

			alreadyUpgradedInBrew := sc.Shared.WasBrewUpgraded("supabase") || sc.Shared.WasBrewUpgraded("supabase/tap/supabase")
			deferredInBrew := sc.Shared.IsDeferred("formula", "supabase") || sc.Shared.IsDeferred("formula", "supabase/tap/supabase")
			if !alreadyUpgradedInBrew && !deferredInBrew && !sc.DryRun && !sc.SafeMode {
				if out, err := queryBrewOutdated(ctx, sc.Runner, brew.Bin, "none"); err == nil {
					for _, f := range out.Formulae {
						if (f.Name == "supabase" || f.Name == "supabase/tap/supabase") && !f.Pinned {
							r := sc.RunCmdSmart(ctx, runner.CmdSpec{Name: brew.Bin, Args: []string{"upgrade", "--", "supabase/tap/supabase"}, Timeout: 120 * time.Second})
							if r.ExitCode != 0 {
								sc.Warn("Supabase CLI upgrade failed: " + firstErrorLine(r.Output, r.ExitCode))
								sc.AddFix("brew upgrade supabase/tap/supabase")
							}
							break
						}
					}
				}
			}

			after := firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: "supabase", Args: []string{"--version"}, Timeout: 5 * time.Second}).Output)
			if after == "" {
				sc.Fail("Supabase CLI doesn't run after upgrade")
				sc.SetHeadline("doesn't run")
				return
			}
			if before != "" && before != after {
				sc.OK(fmt.Sprintf("Supabase CLI %s -> %s", before, after))
				// Deduplicate: don't double-count in What changed if brew-upgrade already logged supabase!
				if !alreadyUpgradedInBrew {
					sc.AddChange(state.Change{Group: "Supabase CLI", Old: before, New: after})
				}
				sc.SetHeadline(fmt.Sprintf("%s -> %s", before, after))
			} else {
				sc.OK(fmt.Sprintf("Supabase CLI already latest (%s)", after))
				sc.AddCurrent("Supabase CLI", after)
				sc.SetHeadline(after + " (latest)")
			}
		},
	}
}
