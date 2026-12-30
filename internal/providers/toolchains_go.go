package providers

import (
	"cmp"
	"context"
	"debug/buildinfo"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func bunInstallDir() string { return envOrHomeDir("BUN_INSTALL", ".bun") }

func bunStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:              "bun",
		Name:            "bun & global packages",
		ShortName:       "bun",
		Lane:            state.LaneToolchains,
		WaitForFormulae: []string{"bun"},
		Autonomy:        engine.AutonomyIdleOnly,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.UpdateBun {
				sc.CheckedEmpty()
				sc.Note("Skipped (update_bun = false)")
				sc.SetHeadline("skipped")
				return
			}
			bunDir := bunInstallDir()
			var fallbacks []string
			if bunDir != "" {
				fallbacks = append(fallbacks, filepath.Join(bunDir, "bin", "bun"))
			}
			bunPath, ok := resolveUserToolBin(sc.Runner, "bun", fallbacks...)
			if !ok {
				sc.CheckedEmpty()
				sc.Note("bun not installed")
				sc.SetHeadline("not installed")
				return
			}
			managedByBrew := isBrewManagedBinary(bunPath, brew)
			before := firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: bunPath, Args: []string{"--version"}, Timeout: 10 * time.Second}).Output)

			if sc.DryRun {
				sc.NotChecked()
				sc.SetHeadline(before + " (dry-run)")
				return
			}

			var hl string
			if managedByBrew {
				sc.OK(fmt.Sprintf("bun %s (Homebrew-managed)", before))
				sc.AddCurrent("bun", before)
				hl = before + " (brew)"
			} else {
				res := sc.RunCmdSmart(ctx, runner.CmdSpec{Name: bunPath, Args: []string{"upgrade"}, Timeout: 180 * time.Second})
				after := firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: bunPath, Args: []string{"--version"}, Timeout: 10 * time.Second}).Output)
				switch {
				case res.ExitCode == 0 && after != "":
					if before != "" && before != after {
						sc.OK(fmt.Sprintf("bun %s -> %s", before, after))
						sc.AddChange(state.Change{Group: "bun", Old: before, New: after})
						hl = fmt.Sprintf("%s -> %s", before, after)
					} else {
						sc.OK(fmt.Sprintf("bun already latest (%s)", after))
						sc.AddCurrent("bun", after)
						hl = after + " (latest)"
					}
				case strings.Contains(res.Output, "HTTPForbidden") || strings.Contains(res.Output, "403"):
					sc.Warn(fmt.Sprintf("bun couldn't check for updates: GitHub rate limit (on %s)", before))
					hl = "rate limited, on " + before
				default:
					sc.Warn(fmt.Sprintf("bun upgrade failed (on %s): %s", before, firstErrorLine(res.Output, res.ExitCode)))
					sc.AddFix("bun upgrade")
					hl = "upgrade failed, on " + before
				}
			}

			// Future-proof: automatically update global bun packages if any exist!
			if bunDir != "" {
				gPkg := filepath.Join(bunDir, "install", "global", "package.json")
				if hasJSONObjectKey(gPkg, "dependencies") {
					gres := sc.RunCmdSmart(ctx, runner.CmdSpec{Name: bunPath, Args: []string{"update", "-g"}, Timeout: 120 * time.Second})
					if gres.ExitCode == 0 {
						hl += " · globals updated"
					} else {
						sc.Warn("bun global package update failed")
						sc.AddFix("bun update -g")
					}
				}
			}
			sc.SetHeadline(hl)
		},
	}
}

// GoToolInfo holds dynamically discovered metadata from debug/buildinfo (or `go version -m`).
type GoToolInfo struct {
	Binary  string
	PkgPath string // e.g. golang.org/x/tools/gopls
	ModPath string
	Version string
	Arch    string // e.g. "arm64" | "amd64"
}

// ReadGoBinaryInfo extracts module path, version, and GOARCH directly from a compiled Go binary
// via stdlib debug/buildinfo.ReadFile (<0.2ms/bin, zero `go version -m` subprocesses!).
func ReadGoBinaryInfo(binName, fullPath string) (GoToolInfo, bool) {
	bi, err := buildinfo.ReadFile(fullPath)
	if err != nil || bi == nil {
		return GoToolInfo{}, false
	}
	info := GoToolInfo{
		Binary:  binName,
		PkgPath: strings.TrimSpace(bi.Path),
		ModPath: strings.TrimSpace(bi.Main.Path),
		Version: strings.TrimSpace(bi.Main.Version),
	}
	for _, s := range bi.Settings {
		if s.Key == "GOARCH" {
			info.Arch = strings.TrimSpace(s.Value)
			break
		}
	}
	if info.Arch == "" {
		info.Arch = InspectMachOArch(fullPath)
	}
	// Skip local builds ("(devel)", "+dirty", pseudo-versions) and invalid paths.
	if info.Version == "" || isLocalGoBuild(info.Version) || !IsValidGoModulePath(info.PkgPath) {
		return info, false
	}
	if info.ModPath != "" && !IsValidGoModulePath(info.ModPath) {
		return info, false
	}
	return info, true
}

// rePseudoVersion matches the module pseudo-version forms of go.dev/ref/mod.
var rePseudoVersion = regexp.MustCompile(`^v\d+\.(0\.0-|\d+\.\d+-([^+]*\.)?0\.)\d{14}-[A-Za-z0-9]+(\+.*)?$`)

// isLocalGoBuild reports a binary that was not built from a tagged release, so
// reinstalling "@latest" over it would replace the user's own code.
func isLocalGoBuild(version string) bool {
	return version == "(devel)" || strings.HasSuffix(version, "+dirty") || rePseudoVersion.MatchString(version)
}

var reGoSemver = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)

// goVersionNewer reports whether latest has higher semver precedence than cur.
// Anything that is not a Go module version is never newer.
func goVersionNewer(latest, cur string) bool {
	l, c := reGoSemver.FindStringSubmatch(latest), reGoSemver.FindStringSubmatch(cur)
	if l == nil || c == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		if d := compareDigits(l[i], c[i]); d != 0 {
			return d > 0
		}
	}
	lp, cp := l[4], c[4]
	if lp == "" || cp == "" {
		return lp == "" && cp != ""
	}
	la, ca := strings.Split(lp, "."), strings.Split(cp, ".")
	for i := range min(len(la), len(ca)) {
		ln, cn := isDigits(la[i]), isDigits(ca[i])
		d := strings.Compare(la[i], ca[i])
		switch {
		case ln && cn:
			d = compareDigits(la[i], ca[i])
		case ln != cn:
			// Numeric identifiers rank below alphanumeric ones.
			d = 1
			if ln {
				d = -1
			}
		}
		if d != 0 {
			return d > 0
		}
	}
	return len(la) > len(ca)
}

func compareDigits(a, b string) int {
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	if len(a) != len(b) {
		return cmp.Compare(len(a), len(b))
	}
	return strings.Compare(a, b)
}

// goListLatest asks the user's go command, which honours GOPRIVATE and GOPROXY,
// for the latest version of a module the public proxy could not answer for.
func goListLatest(ctx context.Context, sc *engine.StepContext, goBin, modPath string) (string, bool) {
	if !IsValidGoModulePath(modPath) {
		return "", false
	}
	res := sc.RunCmdSmart(ctx, runner.CmdSpec{
		Name:            goBin,
		Args:            []string{"list", "-m", "-json", "--", modPath + "@latest"},
		Timeout:         30 * time.Second,
		SeparateStreams: true,
	})
	var info struct {
		Version string `json:"Version"`
	}
	if res.ExitCode != 0 || json.Unmarshal([]byte(res.Stdout), &info) != nil || info.Version == "" {
		return "", false
	}
	return info.Version, true
}

type goEnvInfo struct {
	gobin     string
	goPrivate string
	goNoProxy string
	goNoSumDB string
	goProxy   string
}

func resolveGoEnvFast(ctx context.Context, r runner.Runner) goEnvInfo {
	env := goEnvInfo{
		gobin:     strings.TrimSpace(os.Getenv("GOBIN")),
		goPrivate: strings.TrimSpace(os.Getenv("GOPRIVATE")),
		goNoProxy: strings.TrimSpace(os.Getenv("GONOPROXY")),
		goNoSumDB: strings.TrimSpace(os.Getenv("GONOSUMDB")),
		goProxy:   strings.TrimSpace(os.Getenv("GOPROXY")),
	}
	if env.gobin == "" {
		if gp := strings.TrimSpace(os.Getenv("GOPATH")); gp != "" {
			if first, _, _ := strings.Cut(gp, ":"); first != "" {
				env.gobin = filepath.Join(first, "bin")
			}
		}
	}
	// Always query `go env -json` once when runner is available so persisted `go env -w GOPRIVATE/GONOPROXY/GOPROXY`
	// settings in ~/Library/Application Support/go/env are never silently skipped!
	if r != nil {
		goBin, ok := resolveUserToolBin(r, "go", "/usr/local/go/bin/go")
		if !ok {
			goBin = "go"
		}
		res := r.Run(ctx, runner.CmdSpec{
			Name:    goBin,
			Args:    []string{"env", "-json", "GOBIN", "GOPATH", "GOPRIVATE", "GONOPROXY", "GONOSUMDB", "GOPROXY"},
			Timeout: 5 * time.Second,
		})
		if res.ExitCode == 0 {
			var parsed struct {
				GOBIN     string `json:"GOBIN"`
				GOPATH    string `json:"GOPATH"`
				GOPRIVATE string `json:"GOPRIVATE"`
				GONOPROXY string `json:"GONOPROXY"`
				GONOSUMDB string `json:"GONOSUMDB"`
				GOPROXY   string `json:"GOPROXY"`
			}
			if json.Unmarshal([]byte(res.Output), &parsed) == nil {
				if parsed.GOPRIVATE != "" {
					env.goPrivate = strings.TrimSpace(parsed.GOPRIVATE)
				}
				if parsed.GONOPROXY != "" {
					env.goNoProxy = strings.TrimSpace(parsed.GONOPROXY)
				}
				if parsed.GONOSUMDB != "" {
					env.goNoSumDB = strings.TrimSpace(parsed.GONOSUMDB)
				}
				if parsed.GOPROXY != "" {
					env.goProxy = strings.TrimSpace(parsed.GOPROXY)
				}
				if env.gobin == "" {
					if strings.TrimSpace(parsed.GOBIN) != "" {
						env.gobin = strings.TrimSpace(parsed.GOBIN)
					} else if first, _, _ := strings.Cut(strings.TrimSpace(parsed.GOPATH), ":"); first != "" {
						env.gobin = filepath.Join(first, "bin")
					}
				}
			}
		}
	}
	if env.gobin == "" {
		if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
			cand := filepath.Join(home, "go", "bin")
			if st, err := os.Stat(cand); err == nil && st.IsDir() {
				env.gobin = cand
			}
		}
	}
	return env
}

func goProxyAllowsPublic(goProxy string) bool {
	goProxy = strings.TrimSpace(goProxy)
	if goProxy == "" {
		return true
	}
	low := strings.ToLower(goProxy)
	if low == "off" || low == "direct" {
		return false
	}
	return strings.Contains(low, "https://proxy.golang.org")
}

// ParseGoVersionM extracts package path and module version from `go version -m` output.
func ParseGoVersionM(binName, out string) (GoToolInfo, bool) {
	info := GoToolInfo{Binary: binName}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		if f[0] == "path" && info.PkgPath == "" {
			info.PkgPath = f[1]
		}
		if f[0] == "mod" && len(f) >= 3 && info.ModPath == "" {
			info.ModPath = f[1]
			info.Version = f[2]
		}
	}
	// Skip local builds ("(devel)", "+dirty", pseudo-versions) and invalid paths.
	if info.Version == "" || isLocalGoBuild(info.Version) || !IsValidGoModulePath(info.PkgPath) {
		return info, false
	}
	if info.ModPath != "" && !IsValidGoModulePath(info.ModPath) {
		return info, false
	}
	return info, true
}

// discoverGoBinaries returns the release builds in gobin that may be updated,
// and the local builds that must be left alone.
func discoverGoBinaries(gobin string, cfg *config.Config) (tools, localBuilds []GoToolInfo, err error) {
	entries, err := os.ReadDir(gobin)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range entries {
		if e.IsDir() || (cfg != nil && cfg.IsIgnored(cfg.IgnoreGoTools, e.Name())) {
			continue
		}
		full := filepath.Join(gobin, e.Name())
		info, err := os.Stat(full)
		if err != nil || info.Mode()&0o111 == 0 {
			continue
		}
		t, ok := ReadGoBinaryInfo(e.Name(), full)
		switch {
		case ok:
			tools = append(tools, t)
		case isLocalGoBuild(t.Version):
			localBuilds = append(localBuilds, t)
		}
	}
	return tools, localBuilds, nil
}

func goToolsStep() *engine.Step {
	return &engine.Step{
		ID:              "go-tools",
		Name:            "Go tools (auto-discovered)",
		ShortName:       "Go tools",
		Lane:            state.LaneToolchains,
		WaitForFormulae: []string{"go", "go@"},
		Autonomy:        engine.AutonomySafe,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.UpdateGoTools {
				sc.CheckedEmpty()
				sc.Note("Skipped (update_go_tools = false)")
				sc.SetHeadline("skipped")
				return
			}
			goBin, ok := resolveUserToolBin(sc.Runner, "go", "/usr/local/go/bin/go")
			if !ok {
				sc.CheckedEmpty()
				sc.Note("go not installed")
				sc.SetHeadline("not installed")
				return
			}
			goEnv := resolveGoEnvFast(ctx, sc.Runner)
			gobin := goEnv.gobin
			if gobin == "" {
				sc.CheckedEmpty()
				sc.Note("No GOBIN/GOPATH configured")
				sc.SetHeadline("no GOBIN")
				return
			}
			allowPublicProxy := goProxyAllowsPublic(goEnv.goProxy)
			privatePatterns := strings.Join([]string{goEnv.goPrivate, goEnv.goNoProxy, goEnv.goNoSumDB}, ",")

			// Dynamically discover EVERY Go module binary in $GOBIN via pure-Go debug/buildinfo (0 forks!).
			tools, localBuilds, err := discoverGoBinaries(gobin, sc.Config)
			if err != nil {
				sc.CheckedEmpty()
				sc.Note("No Go binaries in " + state.ShortPath(gobin))
				sc.SetHeadline("no Go tools")
				return
			}
			var rosettaBins []string
			if runtime.GOARCH == "arm64" {
				for _, t := range slices.Concat(tools, localBuilds) {
					if t.Arch == "amd64" || t.Arch == "x86_64" {
						rosettaBins = append(rosettaBins, t.Binary)
					}
				}
			}
			if len(rosettaBins) > 0 {
				sort.Strings(rosettaBins)
				sc.Note(fmt.Sprintf("Rosetta (amd64) Go binaries in $GOBIN: %s (reinstall for native arm64)", strings.Join(rosettaBins, ", ")))
			}
			if len(localBuilds) > 0 {
				names := make([]string, len(localBuilds))
				for i, t := range localBuilds {
					names[i] = t.Binary
				}
				sc.Note(fmt.Sprintf("Left %s alone (not built from a tagged release): %s",
					plural(len(names), "local Go build", "local Go builds"), strings.Join(names, ", ")))
			}
			if len(tools) == 0 {
				sc.CheckedEmpty()
				sc.Note("No versioned Go CLI tools in " + state.ShortPath(gobin))
				sc.SetHeadline("no Go tools")
				return
			}
			if sc.DryRun {
				names := make([]string, len(tools))
				for i, t := range tools {
					names[i] = t.Binary + " " + t.Version
				}
				sc.NotChecked()
				sc.Log("   found: " + strings.Join(names, ", "))
				sc.SetHeadline(fmt.Sprintf("%d discovered (dry-run)", len(tools)))
				return
			}
			if aborted, captive := sc.NetworkAborted(); aborted {
				reason := offlineReason(captive)
				sc.MarkNetworkError()
				sc.Warn(fmt.Sprintf("Skipped %s update check (%s)", plural(len(tools), "Go tool", "Go tools"), reason))
				sc.SetHeadline(fmt.Sprintf("%s (%d local)", reason, len(tools)))
				return
			}

			// Check proxy.golang.org/@latest concurrently first (~150ms); only invoke `go install`
			// when a newer release exists or the module isn't on the public proxy!
			type goRes struct {
				tool      GoToolInfo
				after     string
				failed    bool
				deferred  bool
				unchecked bool
				errMsg    string
			}
			results := make([]goRes, len(tools))
			sem := make(chan struct{}, 4)
			var (
				wg              sync.WaitGroup
				netMu           sync.Mutex
				anyNetAborted   bool
				netAbortCaptive bool
				skippedNetCount int
			)
			for i, t := range tools {
				wg.Add(1)
				go func(idx int, tool GoToolInfo) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()
					if ctx.Err() != nil {
						return
					}
					if ab, isCap := sc.NetworkAborted(); ab {
						netMu.Lock()
						anyNetAborted = true
						if isCap {
							netAbortCaptive = true
						}
						skippedNetCount++
						netMu.Unlock()
						return
					}
					latest, known := "", false
					if allowPublicProxy {
						latest, known = FetchGoLatestVersion(ctx, sc.Feeds, tool.ModPath, privatePatterns)
					}
					if !known {
						latest, known = goListLatest(ctx, sc, goBin, tool.ModPath)
					}
					switch {
					case !known:
						results[idx] = goRes{tool: tool, after: tool.Version, unchecked: true}
						return
					case !goVersionNewer(latest, tool.Version):
						results[idx] = goRes{tool: tool, after: tool.Version}
						return
					case sc.SafeMode && !sc.Config.Schedule.AutoApplyMajor && state.IsMajorBump(tool.Version, latest):
						results[idx] = goRes{tool: tool, after: tool.Version, deferred: true}
						sc.Note(fmt.Sprintf("Deferred major Go tool bump %s %s -> %s (smart-apply)", tool.Binary, tool.Version, latest))
						return
					}
					sc.SetActivity("go install " + tool.Binary + "@latest")
					r := sc.RunCmdSmart(ctx, runner.CmdSpec{
						Name:    goBin,
						Args:    []string{"install", "--", tool.PkgPath + "@latest"},
						Timeout: 300 * time.Second,
					})
					if r.ExitCode != 0 {
						results[idx] = goRes{tool: tool, failed: true, errMsg: firstErrorLine(r.Output, r.ExitCode)}
						return
					}
					after := tool.Version
					if parsed, ok := ReadGoBinaryInfo(tool.Binary, filepath.Join(gobin, tool.Binary)); ok {
						after = parsed.Version
					}
					results[idx] = goRes{tool: tool, after: after}
				}(i, t)
			}
			wg.Wait()

			var upd, cur, deferredNames, failNames, uncheckedNames []string
			for _, r := range results {
				if r.tool.Binary == "" {
					continue
				}
				if r.deferred {
					deferredNames = append(deferredNames, r.tool.Binary)
					continue
				}
				if r.unchecked {
					uncheckedNames = append(uncheckedNames, r.tool.Binary)
					continue
				}
				if r.failed {
					sc.Warn(fmt.Sprintf("go install %s failed: %s", r.tool.Binary, r.errMsg))
					sc.AddFix("go install " + r.tool.PkgPath + "@latest")
					failNames = append(failNames, r.tool.Binary)
					continue
				}
				sc.OK(fmt.Sprintf("%s %s", r.tool.Binary, r.after))
				if r.after != r.tool.Version {
					sc.AddChange(state.Change{Group: "Go tools", Name: r.tool.Binary, Old: r.tool.Version, New: r.after})
					if r.tool.Version != "" && r.tool.PkgPath != "" {
						sc.AddDetail(fmt.Sprintf("undo %s: go install %s@%s", r.tool.Binary, r.tool.PkgPath, r.tool.Version))
					}
					upd = append(upd, fmt.Sprintf("%s %s -> %s", r.tool.Binary, r.tool.Version, r.after))
				} else {
					sc.AddCurrent(r.tool.Binary, r.after)
					cur = append(cur, fmt.Sprintf("%s %s", r.tool.Binary, r.after))
				}
			}

			// Honest headline: never claims "3 current" when tools failed or were deferred.
			var parts []string
			if len(upd) > 0 {
				parts = append(parts, "updated: "+strings.Join(upd, ", "))
			}
			if len(cur) > 0 {
				parts = append(parts, fmt.Sprintf("%d current: %s", len(cur), strings.Join(cur, ", ")))
			}
			if len(deferredNames) > 0 {
				parts = append(parts, fmt.Sprintf("%d deferred: %s", len(deferredNames), strings.Join(deferredNames, ", ")))
			}
			if len(failNames) > 0 {
				parts = append(parts, fmt.Sprintf("%d failed: %s", len(failNames), strings.Join(failNames, ", ")))
			}
			if len(uncheckedNames) > 0 {
				sc.MarkIncomplete()
				sc.Note("Couldn't look up the latest version (not updated): " + strings.Join(uncheckedNames, ", "))
				parts = append(parts, fmt.Sprintf("%d not checked: %s", len(uncheckedNames), strings.Join(uncheckedNames, ", ")))
			}
			if anyNetAborted {
				reason := offlineReason(netAbortCaptive)
				sc.MarkNetworkError()
				sc.Warn(fmt.Sprintf("Skipped %s due to %s", plural(skippedNetCount, "remaining Go tool", "remaining Go tools"), reason))
				parts = append(parts, fmt.Sprintf("%d skipped (%s)", skippedNetCount, reason))
			}
			sc.SetHeadline(strings.Join(parts, " · "))
		},
	}
}
