package providers

import (
	"context"
	"fmt"
	"io"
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

// SDKManOutdated represents one outdated candidate reported by `sdk upgrade`.
type SDKManOutdated struct {
	Candidate string
	Old       string
	New       string
}

func sdkmanDir() string { return envOrHomeDir("SDKMAN_DIR", ".sdkman") }

func splitSDKArrow(s string) (left, right string, ok bool) {
	for _, sep := range []string{"->", "\u2192", ">", "<"} {
		if l, r, found := strings.Cut(s, sep); found {
			return strings.TrimSpace(l), strings.TrimSpace(r), true
		}
	}
	return "", "", false
}

func lastCommaVersion(s string) string {
	best := ""
	for _, part := range strings.Split(s, ",") {
		v := strings.TrimSpace(part)
		if v == "" {
			continue
		}
		if best == "" || CompareSemver(best, v) < 0 {
			best = v
		}
	}
	return best
}

func sdkmanLeadingMajor(v string) (int, bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	i := 0
	for i < len(v) && v[i] >= '0' && v[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, false
	}
	n, err := strconv.Atoi(v[:i])
	return n, err == nil
}

func sdkmanVendor(v string) string {
	v = strings.TrimSpace(v)
	idx := strings.LastIndexByte(v, '-')
	if idx < 0 || idx+1 >= len(v) {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(v[idx+1:]))
}

// sdkmanIsMajorOrVendorChange reports whether upgrading oldV -> newV is a major
// bump (including dotless versions like 17-tem -> 21-tem), a downgrade, or a
// vendor switch (e.g. -zulu -> -tem) that must be deferred in SafeMode.
func sdkmanIsMajorOrVendorChange(oldV, newV string) bool {
	if state.IsMajorBump(oldV, newV) {
		return true
	}
	if om, ok1 := sdkmanLeadingMajor(oldV); ok1 {
		if nm, ok2 := sdkmanLeadingMajor(newV); ok2 && nm > om {
			return true
		}
	}
	if CompareSemver(newV, oldV) < 0 {
		return true
	}
	return sdkmanVendor(oldV) != sdkmanVendor(newV)
}

func isSafeSDKManInstall(dir string) bool {
	if dir == "" || isSystemOrSIPPath(dir) {
		return false
	}
	if !isSafeUserDirTree(
		[]string{dir, filepath.Join(dir, "bin")},
		[]string{filepath.Join(dir, "src"), filepath.Join(dir, "ext")},
	) {
		return false
	}
	return isSafeUserScript(filepath.Join(dir, "bin", "sdkman-init.sh"))
}

func hasCoursierInstalledApps(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || e.IsDir() || name == "cs" || name == "coursier" {
			continue
		}
		return true
	}
	return false
}

// hasUsableJavaRuntime checks for a real installed JDK without forking /usr/bin/java,
// preventing macOS's GUI "No Java runtime present" dialog on clean Macs.
func hasUsableJavaRuntime(r runner.Runner) bool {
	if jh := strings.TrimSpace(os.Getenv("JAVA_HOME")); jh != "" && filepath.IsAbs(jh) && !isSystemOrSIPPath(jh) {
		if st, err := os.Stat(jh); err == nil && st.IsDir() {
			return true
		}
	}
	if home := userHomeDir(); home != "" {
		if _, err := os.Stat(filepath.Join(home, ".jbang", "currentjdk")); err == nil {
			return true
		}
		if hasNonHiddenSubdir(filepath.Join(home, "Library", "Java", "JavaVirtualMachines")) {
			return true
		}
	}
	if hasNonHiddenSubdir("/Library/Java/JavaVirtualMachines") {
		return true
	}
	if r != nil {
		if jp, err := r.LookPath("java"); err == nil && jp != "" && !isSystemOrSIPPath(jp) {
			return true
		}
	}
	return false
}

func versionHasDigit(s string) bool {
	for _, r := range s {
		if r >= '0' && r <= '9' {
			return true
		}
	}
	return false
}

func isAllChar(s string, ch byte) bool {
	if len(s) < 4 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] != ch {
			return false
		}
	}
	return true
}

func isSDKManSectionHeader(line string) bool {
	low := strings.ToLower(strings.TrimSpace(line))
	if low == "" || strings.Contains(low, "(y/n)") {
		return false
	}
	if strings.HasPrefix(low, "upgrade:") {
		return true
	}
	if strings.HasPrefix(low, "available") || strings.HasPrefix(low, "outdated") {
		return strings.HasSuffix(low, ":") || len(strings.Fields(low)) <= 3
	}
	return false
}

// ParseSDKManOutdated parses candidate upgrade rows from `sdk upgrade`, requiring
// parenthesized `(old < new)` / `(old -> new)` rows or tabular rows following an
// `Available` / `Upgrade:` / `Outdated` section header so SDKMAN broadcast banners
// are never falsely parsed as candidates.
func ParseSDKManOutdated(out string) []SDKManOutdated {
	var items []SDKManOutdated
	seen := make(map[string]bool)
	inSection := false
	inBroadcast := false

	for _, rawLine := range strings.Split(out, "\n") {
		line := runner.CleanActivityLine(rawLine)
		if line == "" {
			continue
		}
		if strings.Contains(line, "====") && strings.Contains(strings.ToUpper(line), "BROADCAST") {
			inBroadcast = true
			inSection = false
			continue
		}
		if inBroadcast {
			if isAllChar(line, '=') {
				inBroadcast = false
				continue
			}
			if isSDKManSectionHeader(line) {
				inBroadcast = false
				inSection = true
			}
			continue
		}
		if isSDKManSectionHeader(line) {
			inSection = true
			continue
		}
		low := strings.ToLower(line)
		if strings.Contains(low, "(y/n)") || strings.HasPrefix(low, "not upgrading") {
			inSection = false
			continue
		}
		if strings.HasSuffix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "|") && strings.HasSuffix(line, "|") {
			line = strings.TrimSpace(strings.ReplaceAll(strings.Trim(line, "|"), "|", " "))
		}
		if strings.HasPrefix(line, "* ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "* "))
		} else if strings.HasPrefix(line, "> ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "> "))
		}

		var cand, oldV, newV string
		if openIdx := strings.IndexByte(line, '('); openIdx > 0 {
			if closeIdx := strings.LastIndexByte(line, ')'); closeIdx > openIdx {
				inside := line[openIdx+1 : closeIdx]
				if left, right, ok := splitSDKArrow(inside); ok {
					cand = strings.TrimSpace(line[:openIdx])
					oldV = lastCommaVersion(left)
					newV = strings.TrimSpace(right)
				} else if localPart, defPart, ok := strings.Cut(inside, ";"); ok {
					lClean, lOK := strings.CutPrefix(strings.TrimSpace(localPart), "local:")
					dClean, dOK := strings.CutPrefix(strings.TrimSpace(defPart), "default:")
					if lOK && dOK {
						cand = strings.TrimSpace(line[:openIdx])
						oldV = lastCommaVersion(lClean)
						newV = strings.TrimSpace(dClean)
					}
				}
			}
		}
		if cand == "" && inSection {
			if fields := strings.Fields(line); len(fields) >= 2 {
				rest := strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
				if left, right, ok := splitSDKArrow(rest); ok {
					cand = fields[0]
					oldV = lastCommaVersion(left)
					newV = strings.TrimSpace(right)
				}
			}
		}

		if cand == "" || strings.HasSuffix(cand, ":") {
			continue
		}
		switch strings.ToLower(cand) {
		case "candidate", "upgrade", "outdated", "error", "warning":
			continue
		}
		if !isValidSDKManCandidate(cand) || !isValidToolName(oldV) || !isValidToolName(newV) {
			continue
		}
		if !versionHasDigit(oldV) || !versionHasDigit(newV) || oldV == newV || seen[cand] {
			continue
		}
		seen[cand] = true
		items = append(items, SDKManOutdated{Candidate: cand, Old: oldV, New: newV})
	}
	return items
}

func parseCoursierUpdated(out string) []string {
	var updated []string
	seen := make(map[string]bool)
	for _, rawLine := range strings.Split(out, "\n") {
		line := strings.TrimSpace(runner.CleanActivityLine(rawLine))
		rest, ok := strings.CutPrefix(line, "Updated ")
		if !ok {
			continue
		}
		rest = strings.TrimSpace(rest)
		if before, _, hasParen := strings.Cut(rest, " ("); hasParen {
			rest = strings.TrimSpace(before)
		}
		if rest == "" {
			continue
		}
		var name string
		if strings.Contains(rest, "/") {
			name = filepath.Base(rest)
		} else if fields := strings.Fields(rest); len(fields) > 0 {
			name = fields[0]
		}
		if isValidToolName(name) && !seen[name] {
			seen[name] = true
			updated = append(updated, name)
		}
	}
	return updated
}

func jvmEcosystemSteps(brew *BrewEnv) []*engine.Step {
	return []*engine.Step{
		{
			ID:             "sdkman",
			Name:           "SDKMAN! (Java / JVM)",
			ShortName:      "SDKMAN!",
			Lane:           state.LaneToolchains,
			Autonomy:       engine.AutonomyIdleOnly,
			AutoDiscovered: true,
			Detect: func(_ context.Context, _ runner.Runner, _ *config.Config) bool {
				dir := sdkmanDir()
				return isSafeSDKManInstall(dir) && hasNonHiddenSubdir(filepath.Join(dir, "candidates"))
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				dir := sdkmanDir()
				initSh := filepath.Join(dir, "bin", "sdkman-init.sh")
				if !isSafeSDKManInstall(dir) {
					sc.CheckedEmpty()
					sc.Note("SDKMAN! init script or directory tree not found or unsafe")
					sc.SetHeadline("not installed")
					return
				}

				sdkCmd := func(autoAnswer bool, stdin io.Reader, script string, timeout time.Duration, extraArgs ...string) runner.Result {
					ans := "false"
					if autoAnswer {
						ans = "true"
					}
					args := make([]string, 0, 5+len(extraArgs))
					args = append(args,
						"-c",
						`export SDKMAN_DIR="$1"; export sdkman_auto_env=false; . "$2" || exit $?; export sdkman_selfupdate_feature=false; export sdkman_auto_selfupdate=false; export sdkman_auto_env=false; export sdkman_auto_answer=`+ans+`; export sdkman_colour_enable=false; `+script,
						"_", dir, initSh,
					)
					args = append(args, extraArgs...)
					spec := runner.CmdSpec{
						Name: "/bin/bash", Args: args, Env: nonInteractiveEnv(),
						Stdin: stdin, Timeout: timeout, DisableStall: true,
					}
					if stdin == nil {
						return sc.RunCmdSmart(ctx, spec)
					}
					return sc.RunCmd(ctx, spec)
				}

				declinePrompts := func() io.Reader {
					return strings.NewReader(strings.Repeat("n\n", 32))
				}

				if sc.DryRun {
					res := sdkCmd(false, declinePrompts(), "sdk upgrade", 30*time.Second)
					items := ParseSDKManOutdated(res.Output)
					if res.ExitCode != 0 && len(items) == 0 {
						sc.Warn("sdk upgrade check failed: " + firstErrorLine(res.Output, res.ExitCode))
						sc.SetHeadline("check failed (dry-run)")
						return
					}
					if len(items) == 0 {
						sc.OK("SDKMAN! candidates up to date (dry-run)")
						sc.SetHeadline("all candidates current (dry-run)")
						return
					}
					sc.AddPendingUpdates(len(items))
					summary := make([]string, 0, len(items))
					for _, it := range items {
						summary = append(summary, fmt.Sprintf("%s %s -> %s", it.Candidate, it.Old, it.New))
					}
					sc.OK("SDKMAN! outdated (dry-run): " + strings.Join(summary, ", "))
					sc.SetHeadline(fmt.Sprintf("%s outdated (dry-run)", plural(len(items), "candidate", "candidates")))
					return
				}

				if selfRes := sdkCmd(true, nil, "sdk selfupdate", 60*time.Second); selfRes.ExitCode != 0 {
					low := strings.ToLower(selfRes.Output)
					if !strings.Contains(low, "disabled") &&
						!strings.Contains(low, "sdkman_selfupdate_feature=false") &&
						!strings.Contains(low, "not available") {
						sc.Warn("sdk selfupdate failed: " + firstErrorLine(selfRes.Output, selfRes.ExitCode))
						sc.AddFix("sdk selfupdate")
					}
				}

				outRes := sdkCmd(false, declinePrompts(), "sdk upgrade", 30*time.Second)
				items := ParseSDKManOutdated(outRes.Output)
				if outRes.ExitCode != 0 && len(items) == 0 {
					sc.Warn("sdk upgrade check failed: " + firstErrorLine(outRes.Output, outRes.ExitCode))
					sc.AddFix("sdk upgrade")
					sc.SetHeadline("check failed")
					return
				}
				if len(items) == 0 {
					sc.OK("SDKMAN! candidates up to date")
					sc.AddCurrent("SDKMAN!", "all current")
					sc.SetHeadline("all candidates current")
					return
				}

				autoMajor := sc.Config != nil && sc.Config.Schedule.AutoApplyMajor
				upgraded, deferred, failed := 0, 0, 0
				for _, it := range items {
					if ctx.Err() != nil {
						break
					}
					if !isValidSDKManCandidate(it.Candidate) {
						continue
					}
					if sc.SafeMode && !autoMajor && sdkmanIsMajorOrVendorChange(it.Old, it.New) {
						sc.Note(fmt.Sprintf("Deferred major/vendor SDKMAN! %s change %s -> %s in safe-apply", it.Candidate, it.Old, it.New))
						deferred++
						continue
					}
					sc.SetActivity(fmt.Sprintf("upgrading SDKMAN! %s (%s -> %s)...", it.Candidate, it.Old, it.New))
					if upRes := sdkCmd(true, nil, `sdk upgrade "$3"`, 300*time.Second, it.Candidate); upRes.ExitCode == 0 {
						sc.OK(fmt.Sprintf("SDKMAN! %s %s -> %s", it.Candidate, it.Old, it.New))
						sc.AddChange(state.Change{Group: "SDKMAN!", Name: it.Candidate, Old: it.Old, New: it.New})
						upgraded++
					} else {
						sc.Warn(fmt.Sprintf("sdk upgrade %s failed: %s", it.Candidate, firstErrorLine(upRes.Output, upRes.ExitCode)))
						sc.AddFix("sdk upgrade")
						failed++
					}
				}

				var parts []string
				if upgraded > 0 {
					parts = append(parts, plural(upgraded, "candidate", "candidates")+" upgraded")
				}
				if deferred > 0 {
					parts = append(parts, fmt.Sprintf("%d deferred (major)", deferred))
				}
				if failed > 0 {
					parts = append(parts, fmt.Sprintf("%d failed", failed))
				}
				if len(parts) == 0 {
					sc.OK("SDKMAN! candidates up to date")
					sc.AddCurrent("SDKMAN!", "all current")
					sc.SetHeadline("all candidates current")
					return
				}
				sc.SetHeadline(strings.Join(parts, " · "))
			},
		},
		{
			ID:              "coursier",
			Name:            "Coursier / Scala CLI (cs)",
			ShortName:       "Coursier",
			Lane:            state.LaneToolchains,
			DependsOn:       []string{"sdkman"},
			WaitForFormulae: []string{"coursier", "openjdk", "openjdk@"},
			Autonomy:        engine.AutonomyInteractiveOnly,
			AutoDiscovered:  true,
			Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
				_, ok := resolveUserToolBin(r, "cs", "Library/Application Support/Coursier/bin/cs", ".local/share/coursier/bin/cs")
				if !ok {
					return false
				}
				home := userHomeDir()
				return home != "" && (hasCoursierInstalledApps(filepath.Join(home, "Library", "Application Support", "Coursier", "bin")) ||
					hasCoursierInstalledApps(filepath.Join(home, ".local", "share", "coursier", "bin")))
			},
			Run: func(ctx context.Context, sc *engine.StepContext) {
				cmdBin, resolvedPath, ok := resolveSafeToolCmd(sc.Runner, "cs", "Library/Application Support/Coursier/bin/cs", ".local/share/coursier/bin/cs")
				if !ok {
					sc.CheckedEmpty()
					sc.Note("Coursier (cs) not found")
					sc.SetHeadline("not installed")
					return
				}
				csEnv := withPrependPath(sc.Runner, filepath.Dir(resolvedPath))
				if sc.DryRun {
					v := fallbackStr(probeToolVersion(ctx, sc.Runner, cmdBin, csEnv, "version"), "installed")
					sc.NotChecked()
					sc.SetHeadline(v + " (dry-run)")
					return
				}
				res := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name: cmdBin, Args: []string{"update"}, Env: csEnv,
					Timeout: 300 * time.Second, DisableStall: true,
				})
				if res.ExitCode != 0 {
					sc.Warn("cs update failed: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix("cs update")
					sc.SetHeadline("update failed")
					return
				}
				if updated := parseCoursierUpdated(res.Output); len(updated) > 0 {
					for _, name := range updated {
						sc.AddChange(state.Change{Group: "Coursier", Name: name, Display: name + " updated"})
					}
					sc.OK(fmt.Sprintf("Coursier updated %s", plural(len(updated), "app", "apps")))
					sc.SetHeadline(plural(len(updated), "app", "apps") + " updated")
					return
				}
				sc.OK("Coursier checked")
				sc.AddCurrent("Coursier", "apps checked")
				sc.SetHeadline("apps checked")
			},
		},
		standaloneSelfUpdateStep(brew, selfUpdateSpec{
			id:              "jbang",
			name:            "JBang (Java standalone)",
			shortName:       "JBang",
			binName:         "jbang",
			homeRel:         []string{".jbang/bin/jbang"},
			group:           "JBang",
			dependsOn:       []string{"sdkman"},
			waitForFormulae: []string{"jbang", "openjdk", "openjdk@"},
			autonomy:        engine.AutonomyIdleOnly,
			parseVersion:    sanitizeVersion,
			updateArgs:      []string{"version", "--update"},
			fixCmd:          "jbang version --update",
			timeout:         180 * time.Second,
			disableStall:    true,
			extraGuard: func(r runner.Runner) (bool, string, string) {
				if hasUsableJavaRuntime(r) {
					return true, "", ""
				}
				return false, "No Java runtime found; skipping JBang to avoid macOS JDK popup", "no Java runtime"
			},
		}),
	}
}
