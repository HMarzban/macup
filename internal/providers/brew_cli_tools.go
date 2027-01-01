package providers

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const claudePkg = "@anthropic-ai/claude-code"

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
				sc.CheckedEmpty()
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
			if holdsMajors(sc) && crossesMajor(cur, latest) {
				noteHeldMajors(sc, "npm", brew.NPM+" install -g npm@latest", []string{cur + " -> " + latest})
				sc.AddCurrent("npm (brew)", cur)
				sc.SetHeadline(cur + " (major held)")
				return
			}
			res := sc.RunMutation(ctx, runner.CmdSpec{Name: brew.NPM, Args: []string{"install", "-g", "npm@latest"}, Timeout: 120 * time.Second})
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

func checkBrewCaskClaude(ctx context.Context, sc *engine.StepContext, brew *BrewEnv) bool {
	if brew == nil || brew.Prefix == "" {
		return false
	}
	for _, cask := range []string{"claude-code@latest", "claude-code"} {
		st, err := os.Stat(filepath.Join(brew.Prefix, "Caskroom", cask))
		if err != nil || !st.IsDir() {
			continue
		}
		claudeBin := brew.Claude
		if claudeBin == "" {
			claudeBin = filepath.Join(brew.Prefix, "bin", "claude")
		}
		cur := claudeVersion(ctx, sc.Runner, claudeBin)
		if cur == "" {
			sc.Warn(fmt.Sprintf("Homebrew cask %s installed, but claude doesn't run", cask))
			sc.AddFix("brew reinstall --cask " + cask)
			sc.SetHeadline("broken (Homebrew cask)")
			return true
		}
		sc.OK(fmt.Sprintf("Managed via Homebrew cask %s (%s)", cask, cur))
		if !sc.Shared.WasBrewUpgraded(cask) {
			sc.AddCurrent("Claude Code", cur)
		}
		sc.SetHeadline(fmt.Sprintf("%s (Homebrew cask)", cur))
		return true
	}
	return false
}

func runBrewNPMClaude(ctx context.Context, sc *engine.StepContext, brew *BrewEnv) {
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

	// Install via npm with --allow-scripts; verify version actually changed.
	res := sc.RunMutation(ctx, runner.CmdSpec{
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
		return
	}
	sc.Warn(fmt.Sprintf("Claude Code update failed (stayed on %s, wanted %s)", fallbackStr(cur, "broken"), latest))
	sc.AddFix(fmt.Sprintf("%s install -g --allow-scripts=%s %s@latest", brew.NPM, claudePkg, claudePkg))
	sc.SetHeadline("update failed, on " + fallbackStr(cur, "broken"))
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
			if checkBrewCaskClaude(ctx, sc, brew) {
				return
			}
			// 2. Homebrew npm global installation.
			if isBrewNPMClaude(brew) {
				runBrewNPMClaude(ctx, sc, brew)
				return
			}
			// 3. Verified on-disk native binary (~/.local/bin/claude or non-brew non-node_modules executable).
			if nativeBin, ok := resolveNativeClaudeBin(sc.Runner, brew); ok {
				before := claudeVersion(ctx, sc.Runner, nativeBin)
				if sc.DryRun {
					sc.NotChecked()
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

			sc.CheckedEmpty()
			sc.Note("Claude Code not installed")
			sc.SetHeadline("not installed")
		},
	}
}

// upgradeSupabaseFormulaIfOutdated goes through the same classification and
// transaction as brew-upgrade, so pins, snoozes and rollback apply here too.
func upgradeSupabaseFormulaIfOutdated(ctx context.Context, sc *engine.StepContext, brew *BrewEnv) {
	out, err := queryBrewOutdated(ctx, sc.Runner, brew.Bin, "none")
	if err != nil {
		return
	}
	var only BrewOutdatedJSON
	for _, f := range out.Formulae {
		if f.Name == "supabase" || f.Name == "supabase/tap/supabase" {
			only.Formulae = append(only.Formulae, f)
		}
	}
	if len(only.Formulae) == 0 {
		return
	}
	cat := LoadBrew7Catalog()
	holds := make(map[string]string)
	formulae, _ := partitionBrewOutdated(ctx, sc, brew, &only, cat, nil, holds)
	if len(formulae) == 0 {
		return
	}
	tr := &brewUpgradeTracker{total: len(formulae), holdReasons: holds}
	upgradeBrewFormulae(ctx, sc, brew, formulae, heldBrewFormulae(out, formulae, tr), cat, nil, tr)
	if !sc.SafeMode && sc.Store != nil && len(tr.noRecord) > 0 {
		sc.WarnNoRetry(NoRollbackWarning(tr.noRecord))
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
				sc.CheckedEmpty()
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
				upgradeSupabaseFormulaIfOutdated(ctx, sc, brew)
				// An upgrade made here is recorded as a formula change already.
				alreadyUpgradedInBrew = sc.Shared.WasBrewUpgraded("supabase") || sc.Shared.WasBrewUpgraded("supabase/tap/supabase")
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
			} else if sc.Shared.IsDeferred("formula", "supabase") || sc.Shared.IsDeferred("formula", "supabase/tap/supabase") {
				sc.OK(fmt.Sprintf("Supabase CLI upgrade held (%s)", after))
				sc.AddCurrent("Supabase CLI", after)
				sc.SetHeadline(after + " (held)")
			} else {
				sc.OK(fmt.Sprintf("Supabase CLI already latest (%s)", after))
				sc.AddCurrent("Supabase CLI", after)
				sc.SetHeadline(after + " (latest)")
			}
		},
	}
}
