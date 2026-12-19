package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

var (
	reMacOSLabel   = regexp.MustCompile(`^\s*\*\s*Label:\s*(.+)$`)
	reMacOSTitle   = regexp.MustCompile(`Title:\s*([^,]+)`)
	reMacOSVersion = regexp.MustCompile(`Version:\s*([^,]+)`)
	reMacOSSize    = regexp.MustCompile(`Size:\s*(\d+)`)
)

// ParseMacOSUpdates parses `softwareupdate -l` output into structured MacOSUpdate records,
// capturing the exact `* Label:` identifier and separating rebootless Xcode Command Line Tools
// (IsCLT: true) and Background Security Improvements (IsBSI: true) from macOS OS updates.
func ParseMacOSUpdates(out string) []state.MacOSUpdate {
	var updates []state.MacOSUpdate
	seen := make(map[string]bool)
	var pendingLabel string
	for _, line := range strings.Split(out, "\n") {
		if m := reMacOSLabel.FindStringSubmatch(line); len(m) == 2 {
			pendingLabel = strings.TrimSpace(m[1])
			continue
		}
		if !strings.Contains(line, "Title:") {
			continue
		}
		var u state.MacOSUpdate
		u.Label = pendingLabel
		pendingLabel = ""
		if m := reMacOSTitle.FindStringSubmatch(line); len(m) == 2 {
			u.Name = strings.TrimSpace(m[1])
		}
		if m := reMacOSVersion.FindStringSubmatch(line); len(m) == 2 {
			u.Version = strings.TrimSpace(m[1])
		}
		if m := reMacOSSize.FindStringSubmatch(line); len(m) == 2 {
			u.SizeKiB, _ = strconv.ParseInt(m[1], 10, 64)
		}
		lowName := strings.ToLower(u.Name)
		lowLabel := strings.ToLower(u.Label)
		u.IsCLT = strings.Contains(lowName, "command line tools") || strings.Contains(lowLabel, "command line tools")
		u.IsBSI = strings.Contains(lowName, "background security") ||
			strings.Contains(lowName, "security response") ||
			strings.Contains(lowLabel, "bsi") ||
			strings.Contains(lowLabel, "rsr")
		u.Restart = strings.Contains(line, "Action: restart") && !u.IsCLT
		if u.Name != "" {
			key := u.Label
			if key == "" {
				key = u.Name + "\x00" + u.Version
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			updates = append(updates, u)
		}
	}
	return updates
}

func usableMacOSCheck(res runner.Result, updates []state.MacOSUpdate) bool {
	return !res.TimedOut && !res.Stalled && (strings.Contains(res.Output, "No new software available") || res.ExitCode == 0 && len(updates) > 0)
}

func macOSStep(cfg *config.Config, safeMode bool) *engine.Step {
	return &engine.Step{
		ID:        "macos-updates",
		Name:      "macOS updates (report only)",
		ShortName: "macOS updates",
		Lane:      state.LaneSystem,
		NeedsSudo: !safeMode && cfg != nil && cfg.InstallMacOSCLT,
		Autonomy:  engine.AutonomySafe,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.ReportMacOS {
				sc.Note("Skipped (report_macos = false)")
				sc.SetHeadline("skipped")
				return
			}

			// Helper to query Apple SOFA v2 once across all exit paths (including MDM-deferred 0-update exits).
			fetchSOFA := func(ver string) *state.MacOSSecurityAdvisory {
				if !sc.Config.CheckSecurityAdvisories {
					return nil
				}
				netAborted, _ := sc.NetworkAborted()
				adv, unavailable := checkMacOSSecurityAdvisory(ctx, sc.Feeds, ver, netAborted)
				if unavailable {
					sc.MarkIncomplete()
				}
				if adv != nil {
					sc.SetMacOSAdvisory(adv)
				}
				return adv
			}

			var updates []state.MacOSUpdate
			reusedPlan := false
			if sc.Plan != nil && sc.Plan.IsMacOSFresh(time.Now(), 60*time.Minute) {
				updates = append([]state.MacOSUpdate(nil), sc.Plan.MacOSUpdates...)
				reusedPlan = true
				sc.Logf("   reused fresh prefetch macOS check (%d updates)", len(updates))
			} else {
				res := sc.RunCmdSmart(ctx, runner.CmdSpec{Name: "/usr/sbin/softwareupdate", Args: []string{"-l"}, Timeout: 120 * time.Second})
				updates = ParseMacOSUpdates(res.Output)
				if !usableMacOSCheck(res, updates) {
					sc.MarkIncomplete()
				}
				if !res.TimedOut && !res.Stalled && strings.Contains(res.Output, "No new software available") {
					ver := currentMacOSFullVersion()
					if ver == "" {
						ver = firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: "/usr/bin/sw_vers", Args: []string{"-productVersion"}, Timeout: 5 * time.Second}).Output)
					}
					adv := fetchSOFA(ver)
					sc.AddCurrent("macOS", fallbackStr(ver, "current"))
					if adv.HasKEV() {
						sc.Warn(fmt.Sprintf("Apple SOFA reports macOS %s patches %d actively exploited CVE(s) (not yet offered by softwareupdate)", adv.LatestVersion, len(adv.ActivelyExploitedCVEs)))
						sc.SetHeadline(fmt.Sprintf("KEV advisory (macOS %s)", adv.LatestVersion))
						return
					}
					sc.OK("macOS is up to date")
					if ver != "" {
						sc.SetHeadline("up to date (macOS " + ver + ")")
					} else {
						sc.SetHeadline("up to date")
					}
					return
				}
				if len(updates) == 0 {
					_ = fetchSOFA(currentMacOSFullVersion())
					sc.Warn("softwareupdate gave no usable answer: " + fallbackStr(firstLine(res.Output), "no output"))
					sc.AddFix("softwareupdate -l")
					sc.AddFix("macup --only macos-updates")
					sc.SetHeadline("couldn't check")
					return
				}
			}

			if len(updates) == 0 {
				ver := currentMacOSFullVersion()
				adv := fetchSOFA(ver)
				sc.AddCurrent("macOS", fallbackStr(ver, "current"))
				if adv.HasKEV() {
					sc.Warn(fmt.Sprintf("Apple SOFA reports macOS %s patches %d actively exploited CVE(s) (not yet offered by softwareupdate)", adv.LatestVersion, len(adv.ActivelyExploitedCVEs)))
					sc.SetHeadline(fmt.Sprintf("KEV advisory (macOS %s)", adv.LatestVersion))
					return
				}
				sc.OK("macOS is up to date (cached)")
				if ver != "" {
					sc.SetHeadline("up to date (macOS " + ver + " · cached)")
				} else {
					sc.SetHeadline("up to date (cached)")
				}
				return
			}

			sofaAdv := fetchSOFA(currentMacOSFullVersion())

			// Optional opt-in rebootless Xcode Command Line Tools installation (strictly interactive only,
			// never BSI or OS updates, requires primed sudo).
			var remaining []state.MacOSUpdate
			installedCLT := 0
			for _, u := range updates {
				lbl := strings.TrimSpace(u.Label)
				if !sc.DryRun && !sc.SafeMode && sc.Config.InstallMacOSCLT && u.IsCLT && !u.Restart && !u.IsBSI && lbl != "" && !strings.HasPrefix(lbl, "-") {
					if !ensurePrimedSudo(ctx, sc) {
						sc.Warn(fmt.Sprintf("CLT install skipped for %s (sudo not primed — run manually)", u.Name))
						sc.AddFix("sudo softwareupdate -i " + runner.ShellQuote(lbl))
						remaining = append(remaining, u)
						continue
					}
					sc.SetActivity("Installing rebootless CLT: " + u.Name)
					ires := sc.RunCmd(ctx, sudoNonInteractiveSpec("/usr/sbin/softwareupdate", 300*time.Second, true, nil, "-i", lbl))
					if ires.ExitCode == 0 {
						installedCLT++
						sc.AddChange(state.Change{Group: "macOS CLT", Name: u.Name, New: u.Version, Display: u.Name + " " + u.Version})
						continue
					}
					sc.Warn(fmt.Sprintf("CLT install failed for %s: %s", u.Name, firstErrorLine(ires.Output, ires.ExitCode)))
				}
				remaining = append(remaining, u)
			}

			if installedCLT > 0 && sc.Store != nil {
				_ = sc.Store.InvalidatePlan()
			}
			sc.Shared.SetMacOSUpdates(remaining)
			if len(remaining) == 0 && installedCLT > 0 {
				sc.OK(fmt.Sprintf("Installed %d rebootless Xcode CLT update(s)", installedCLT))
				sc.SetHeadline(fmt.Sprintf("installed %d CLT update(s)", installedCLT))
				return
			}

			sc.AddPendingUpdates(len(remaining))
			var names []string
			hasOS, hasCLT := false, false
			for _, u := range remaining {
				if sofaAdv.MatchesUpdate(u.Version, u.IsCLT) {
					u.CVECount = sofaAdv.UniqueCVECount
					u.ActivelyExploitedCVEs = append([]string(nil), sofaAdv.ActivelyExploitedCVEs...)
					u.AdvisoryURL = sofaAdv.AdvisoryURL
					u.ReleaseDate = sofaAdv.ReleaseDate
				}
				sc.AddMacOSUpdate(u)
				nm := u.Name
				lbl := strings.TrimSpace(u.Label)
				switch {
				case u.IsCLT:
					hasCLT = true
					nm += " (CLT, no reboot)"
					if lbl != "" && !strings.HasPrefix(lbl, "-") {
						sc.AddFix("sudo softwareupdate -i " + runner.ShellQuote(lbl))
					}
				case u.IsBSI:
					hasOS = true
					nm += " (BSI security)"
					if lbl != "" && !strings.HasPrefix(lbl, "-") {
						sc.AddFix("sudo softwareupdate -i " + runner.ShellQuote(lbl))
					}
				case u.Restart:
					hasOS = true
					nm += " (restart)"
				default:
					hasOS = true
				}
				names = append(names, nm)
			}
			if !hasOS && hasCLT {
				sc.Warn(fmt.Sprintf("%s available (set install_macos_clt = true or run sudo softwareupdate)", plural(len(remaining), "Xcode CLT update", "Xcode CLT updates")))
			} else {
				sc.Warn(fmt.Sprintf("%s available (macup only reports OS/BSI updates)", plural(len(remaining), "macOS update", "macOS updates")))
			}
			if hasCLT {
				// Fallback fix when softwareupdate didn't emit a Label line.
				hasLabelFix := false
				for _, u := range remaining {
					if u.IsCLT && u.Label != "" && !strings.HasPrefix(strings.TrimSpace(u.Label), "-") {
						hasLabelFix = true
						break
					}
				}
				if !hasLabelFix {
					sc.AddFix("sudo softwareupdate -i -a")
				}
			}
			if hasOS {
				sc.AddFix("System Settings -> General -> Software Update")
			}
			hl := fmt.Sprintf("%d available: %s", len(remaining), strings.Join(names, ", "))
			if installedCLT > 0 {
				hl = fmt.Sprintf("installed %d CLT · %s", installedCLT, hl)
			}
			if reusedPlan {
				hl += " (cached)"
			}
			sc.SetHeadline(hl)
		},
	}
}

type MASApp struct {
	ID      string
	Name    string
	Version string // "old -> new"
}

var (
	reMASLine = regexp.MustCompile(`^\s*(\d+)\s+(.+?)\s*\(([^()]*)\)\s*$`)
	reNSDesc  = regexp.MustCompile(`NSLocalizedDescription=([^,}]+)`)
)

// ParseMASOutdated handles leading-space padded 9-digit App Store IDs (fixes active v3.1 bug!).
func ParseMASOutdated(out string) []MASApp {
	apps, _ := parseMASInventory(out)
	return apps
}

func parseMASInventory(out string) ([]MASApp, bool) {
	var apps []MASApp
	complete := true
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if m := reMASLine.FindStringSubmatch(line); len(m) == 4 {
			apps = append(apps, MASApp{
				ID:      m[1],
				Name:    strings.TrimSpace(m[2]),
				Version: strings.TrimSpace(m[3]),
			})
			continue
		}
		// Fallback: ID followed by name without parens.
		fields := strings.Fields(line)
		if len(fields) >= 2 && isDigits(fields[0]) {
			apps = append(apps, MASApp{ID: fields[0], Name: strings.Join(fields[1:], " ")})
		} else {
			complete = false
		}
	}
	return apps, complete
}

func masErrorReason(out string) (why, hint string) {
	if m := reNSDesc.FindStringSubmatch(out); len(m) == 2 {
		why = strings.TrimSpace(m[1])
	}
	if why == "" {
		why = firstErrorLine(out, 1)
	}
	if runes := []rune(why); len(runes) > 100 {
		why = string(runes[:100])
	}
	low := strings.ToLower(out)
	switch {
	case strings.Contains(out, "No bag entry") || strings.Contains(out, "buyProduct"):
		hint = "App Store didn't hand mas the update; update in the App Store app or retry later"
	case strings.Contains(out, "PKInstallErrorDomain") || strings.Contains(low, "pkinstallerrordomain"):
		hint = "macOS installer rejected App Store package (app may be open or needs App Store UI)"
	case strings.Contains(out, "ASDErrorDomain") || strings.Contains(low, "app store auth") || strings.Contains(low, "account is not signed in"):
		hint = "App Store auth cache expired — open App Store app, refresh Updates, and retry"
	case strings.Contains(low, "not signed in") || strings.Contains(low, "sign in"):
		hint = "sign in to the App Store app, then retry"
	case strings.Contains(low, "failed to get app") || strings.Contains(low, "unknown app"):
		hint = "mas v4 couldn't resolve App Store metadata; try updating in the App Store app"
	}
	return why, hint
}

func masStep() *engine.Step {
	return &engine.Step{
		ID:        "mas",
		Name:      "Mac App Store",
		ShortName: "App Store",
		Lane:      state.LaneSystem,
		DependsOn: []string{"brew-upgrade"},
		NeedsSudo: true,
		Autonomy:  engine.AutonomyInteractiveOnly,
		Detect: func(_ context.Context, r runner.Runner, cfg *config.Config) bool {
			if !cfg.UpdateMAS {
				return false
			}
			_, err := r.LookPath("mas")
			return err == nil
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.UpdateMAS {
				sc.Note("Skipped (update_mas = false)")
				sc.SetHeadline("skipped")
				return
			}
			if _, err := sc.Runner.LookPath("mas"); err != nil {
				sc.Note("Install mas ('brew install mas') to manage App Store apps")
				sc.SetHeadline("mas not installed")
				return
			}
			outRes := sc.Runner.Run(ctx, runner.CmdSpec{Name: "mas", Args: []string{"outdated"}, Timeout: 45 * time.Second, SeparateStreams: true})
			if !probeSucceeded(outRes) {
				sc.MarkIncomplete()
				why, hint := masErrorReason(outRes.Output)
				msg := "mas outdated failed: " + why
				if hint != "" {
					msg += ": " + hint
				}
				sc.Warn(msg)
				sc.AddFix("App Store -> Updates")
				sc.AddFix("mas outdated")
				sc.SetHeadline("couldn't check")
				return
			}

			rawApps, complete := parseMASInventory(outRes.Stdout)
			if !complete {
				sc.MarkIncomplete()
				sc.Warn("Could not read all App Store update results")
				sc.AddFix("mas outdated")
			}
			var apps []MASApp
			for _, a := range rawApps {
				if !sc.Config.UpdateMASXcode && strings.EqualFold(a.Name, "Xcode") {
					sc.Note("Skipping Xcode (set update_mas_xcode = true in config.toml or MACUP_MAS_XCODE=1)")
					continue
				}
				if sc.Config.IsIgnored(sc.Config.IgnoreMAS, a.Name) || sc.Config.IsIgnored(sc.Config.IgnoreMAS, a.ID) {
					sc.Note(fmt.Sprintf("Skipping ignored App Store app %s (%s)", a.Name, a.ID))
					continue
				}
				apps = append(apps, a)
			}
			if len(apps) == 0 {
				if !complete {
					sc.SetHeadline("incomplete App Store check")
					return
				}
				sc.OK("App Store apps up to date")
				sc.AddCurrent("App Store apps", "all current")
				sc.SetHeadline("all apps current")
				return
			}
			if sc.DryRun {
				sc.AddPendingUpdates(len(apps))
				for _, a := range apps {
					sc.AddDetail(fmt.Sprintf("%s (%s)", a.Name, fallbackStr(a.Version, "update")))
				}
				sc.OK(fmt.Sprintf("%d App Store updates available (dry-run)", len(apps)))
				sc.SetHeadline(fmt.Sprintf("%d available (dry-run)", len(apps)))
				return
			}

			if sc.Sudo != nil && sc.Sudo.IsTTY() {
				sc.Sudo.RefreshIfNeeded(ctx, os.Stdout)
			}

			doneN := 0
			var failedApps []string
			for i, a := range apps {
				if ctx.Err() != nil {
					break
				}
				sc.SetProgress(engine.Progress{Current: i + 1, Total: len(apps), Label: "Updating", Active: []string{a.Name}})
				res := sc.RunCmd(ctx, runner.CmdSpec{
					Name:    "mas",
					Args:    []string{"upgrade", a.ID},
					Timeout: time.Duration(sc.Config.MASTimeoutSec) * time.Second,
				})
				if res.ExitCode == 0 {
					doneN++
					disp := a.Name + " updated"
					if a.Version != "" {
						disp = a.Name + " " + a.Version
					}
					sc.AddChange(state.Change{Group: "App Store", Name: a.Name, Display: disp})
					continue
				}
				var why, hint string
				if res.TimedOut {
					why = fmt.Sprintf("timed out after %ds", sc.Config.MASTimeoutSec)
					hint = "stopped it; retry later"
				} else {
					why, hint = masErrorReason(res.Output)
				}
				msg := fmt.Sprintf("%s not updated (%s)", a.Name, why)
				if hint != "" {
					msg = fmt.Sprintf("%s not updated (%s: %s)", a.Name, why, hint)
				}
				sc.Warn(msg)
				failedApps = append(failedApps, a.Name)
			}

			if doneN > 0 {
				sc.OK(fmt.Sprintf("Updated %d App Store app(s)", doneN))
			}
			if len(failedApps) > 0 {
				sc.AddFix("App Store -> Updates")
				sc.AddFix("mas upgrade")
			}
			hl := fmt.Sprintf("%d of %d updated", doneN, len(apps))
			if len(failedApps) > 0 {
				hl += " · not updated: " + strings.Join(failedApps, ", ")
			}
			sc.SetHeadline(hl)
		},
	}
}

// DockerRuntime describes whichever container engine is installed on this Mac.
type DockerRuntime struct {
	Name      string
	CLI       string // "docker" | "podman"
	Cask      string
	StartCmd  string
	StartArgs []string
	FixHint   string
}

func readDockerCurrentContext() string {
	dir := envOrHomeDir("DOCKER_CONFIG", ".docker")
	if dir == "" {
		return ""
	}
	data, ok := readBoundedRegularFile(filepath.Join(dir, "config.json"), 256*1024)
	if !ok {
		return ""
	}
	var doc struct {
		CurrentContext string `json:"currentContext"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return ""
	}
	return strings.TrimSpace(doc.CurrentContext)
}

// DetectDockerRuntime discovers OrbStack, Docker Desktop, Colima, Rancher Desktop, Podman, or generic Docker CLI.
// Active DOCKER_HOST, DOCKER_CONTEXT, and ~/.docker/config.json currentContext take precedence before static probing.
func DetectDockerRuntime(r runner.Runner) DockerRuntime {
	has := func(bin string) bool {
		if r == nil {
			return false
		}
		_, err := r.LookPath(bin)
		return err == nil
	}
	hasApp := func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	}

	orbRT := DockerRuntime{Name: "OrbStack", CLI: "docker", Cask: "orbstack", StartCmd: "orb", StartArgs: []string{"start"}, FixHint: "orb start"}
	desktopRT := DockerRuntime{Name: "Docker Desktop", CLI: "docker", Cask: "docker-desktop", StartCmd: "/usr/bin/open", StartArgs: []string{"-ga", "Docker"}, FixHint: "open -a Docker"}
	colimaRT := DockerRuntime{Name: "Colima", CLI: "docker", StartCmd: "colima", StartArgs: []string{"start"}, FixHint: "colima start"}
	rancherRT := DockerRuntime{Name: "Rancher Desktop", CLI: "docker", Cask: "rancher", StartCmd: "/usr/bin/open", StartArgs: []string{"-ga", "Rancher Desktop"}, FixHint: `open -a "Rancher Desktop"`}
	podmanRT := DockerRuntime{Name: "Podman", CLI: "podman", StartCmd: "podman", StartArgs: []string{"machine", "start"}, FixHint: "podman machine start"}

	matchHint := func(hint string) (DockerRuntime, bool) {
		h := strings.ToLower(strings.TrimSpace(hint))
		if h == "" || h == "default" {
			return DockerRuntime{}, false
		}
		switch {
		case strings.Contains(h, "orbstack"):
			if has("orb") || hasApp("/Applications/OrbStack.app") {
				return orbRT, true
			}
		case h == "colima" || strings.HasPrefix(h, "colima-") || strings.Contains(h, "/colima/") || strings.Contains(h, ".colima"):
			if has("colima") {
				return colimaRT, true
			}
		case strings.Contains(h, "rancher") || strings.Contains(h, "/.rd/"):
			if hasApp("/Applications/Rancher Desktop.app") {
				return rancherRT, true
			}
		case strings.Contains(h, "podman"):
			if has("podman") {
				return podmanRT, true
			}
		case h == "desktop-linux" || strings.Contains(h, "docker-desktop"):
			if hasApp("/Applications/Docker.app") {
				return desktopRT, true
			}
		}
		return DockerRuntime{}, false
	}

	for _, hint := range []string{os.Getenv("DOCKER_HOST"), os.Getenv("DOCKER_CONTEXT"), readDockerCurrentContext()} {
		if rt, ok := matchHint(hint); ok {
			return rt
		}
	}

	switch {
	case has("orb") || hasApp("/Applications/OrbStack.app"):
		return orbRT
	case hasApp("/Applications/Docker.app"):
		return desktopRT
	case has("colima"):
		return colimaRT
	case hasApp("/Applications/Rancher Desktop.app"):
		return rancherRT
	case has("docker"):
		return DockerRuntime{Name: "Docker", CLI: "docker", FixHint: "Start your Docker runtime"}
	case has("podman"):
		return podmanRT
	default:
		return DockerRuntime{}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func dockerUp(ctx context.Context, r runner.Runner) bool {
	if r == nil {
		return false
	}
	rt := DetectDockerRuntime(r)
	var clis []string
	if rt.CLI != "" {
		clis = append(clis, rt.CLI)
	}
	for _, c := range []string{"docker", "podman"} {
		if c != rt.CLI {
			clis = append(clis, c)
		}
	}
	for _, cli := range clis {
		if _, err := r.LookPath(cli); err == nil {
			if r.Run(ctx, runner.CmdSpec{Name: cli, Args: []string{"info"}, Timeout: 10 * time.Second}).ExitCode == 0 {
				return true
			}
		}
	}
	return false
}

func dockerEngineStep(r runner.Runner) *engine.Step {
	rt := DetectDockerRuntime(r)
	short := "Docker"
	fullName := "Container engine (Docker/OrbStack)"
	if rt.Name != "" {
		short = rt.Name
		fullName = rt.Name + " engine"
	}
	var waitFormulae []string
	if rt.Cask == "" {
		if rt.CLI == "podman" {
			waitFormulae = []string{"podman"}
		} else {
			waitFormulae = []string{"colima", "docker"}
		}
	}
	return &engine.Step{
		ID:              "docker",
		Name:            fullName,
		ShortName:       short,
		Lane:            state.LaneServices,
		WaitForCask:     rt.Cask,
		WaitForFormulae: waitFormulae,
		LocalOnly:       true,
		Autonomy:        engine.AutonomyInteractiveOnly,
		Detect: func(_ context.Context, rr runner.Runner, cfg *config.Config) bool {
			if cfg.SkipDocker || cfg.IsStepDisabled("orbstack") {
				return false
			}
			return DetectDockerRuntime(rr).Name != ""
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if sc.Config.SkipDocker {
				sc.Note("Skipped (skip_docker = true)")
				sc.AddHealth("Docker", "skipped")
				sc.SetHeadline("skipped")
				return
			}
			curRT := DetectDockerRuntime(sc.Runner)
			if curRT.Name == "" {
				sc.Note("No container runtime installed")
				sc.SetHeadline("not installed")
				return
			}
			if dockerUp(ctx, sc.Runner) {
				sc.Shared.SetDockerUp(true)
				sc.OK(curRT.Name + " engine is up")
				sc.AddHealth("Docker", curRT.Name+" engine up")
				sc.SetHeadline("engine up")
				return
			}
			if sc.DryRun {
				sc.Warn(curRT.Name + " engine is not running (dry-run)")
				sc.AddHealth("Docker", "not running")
				sc.SetHeadline("not running")
				return
			}
			if curRT.StartCmd == "" {
				sc.Warn(curRT.Name + " engine is not running")
				if curRT.FixHint != "" {
					sc.AddFix(curRT.FixHint)
				}
				sc.AddHealth("Docker", "engine not running")
				sc.SetHeadline("engine not running")
				return
			}
			sc.SetActivity("starting " + curRT.Name + " engine…")
			sc.RunCmd(ctx, runner.CmdSpec{Name: curRT.StartCmd, Args: curRT.StartArgs, Timeout: 60 * time.Second})
			for i := 0; i < 30; i++ {
				if ctx.Err() != nil {
					return
				}
				if dockerUp(ctx, sc.Runner) {
					sc.Shared.SetDockerUp(true)
					sc.OK("Started " + curRT.Name + " engine")
					sc.AddHealth("Docker", curRT.Name+" engine started")
					sc.SetHeadline("engine started")
					return
				}
				if !sleepCtx(ctx, 3*time.Second) {
					return
				}
			}
			sc.Fail(curRT.Name + " engine didn't start within 90s (skip_docker = true skips this)")
			if curRT.FixHint != "" {
				sc.AddFix(curRT.FixHint)
			}
			sc.AddHealth("Docker", curRT.Name+" engine not running")
			sc.SetHeadline("engine not running")
		},
	}
}

func containersStep() *engine.Step {
	return &engine.Step{
		ID:            "containers",
		Name:          "Managed Docker containers",
		ShortName:     "Containers",
		Lane:          state.LaneServices,
		HardDependsOn: []string{"docker"},
		LocalOnly:     true,
		Autonomy:      engine.AutonomyInteractiveOnly,
		Detect: func(_ context.Context, r runner.Runner, cfg *config.Config) bool {
			if cfg.SkipDocker || cfg.IsStepDisabled("supabase-containers") || cfg.EffectiveContainerFilter() == "" {
				return false
			}
			_, err := r.LookPath(effectiveContainerCLI(r))
			return err == nil
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if sc.Config.SkipDocker {
				sc.Note("Skipped (skip_docker = true)")
				sc.SetHeadline("skipped")
				return
			}
			filter := sc.Config.EffectiveContainerFilter()
			if filter == "" {
				sc.Note("No container_filter configured")
				sc.SetHeadline("not configured")
				return
			}
			cli := effectiveContainerCLI(sc.Runner)
			// Always check live container engine status so `macup --only containers` works standalone.
			if !sc.Shared.IsDockerUp() && !dockerUp(ctx, sc.Runner) {
				sc.Note("Skipped (container engine not running)")
				sc.SetHeadline("skipped (engine not running)")
				return
			}
			sc.Shared.SetDockerUp(true)
			listAll := func(extra ...string) []string {
				args := []string{"ps", "-a", "--filter", "name=" + filter}
				args = append(args, extra...)
				args = append(args, "--format", "{{.Names}}")
				res := sc.Runner.Run(ctx, runner.CmdSpec{Name: cli, Args: args, Timeout: 15 * time.Second})
				return nonEmptyLines(res.Output)
			}
			settle := func() {
				for k := 0; k < 12; k++ {
					if ctx.Err() != nil {
						return
					}
					restarting := listAll("--filter", "status=restarting")
					if len(restarting) == 0 {
						return
					}
					sc.SetActivity(fmt.Sprintf("waiting for %d restarting containers…", len(restarting)))
					if !sleepCtx(ctx, 5*time.Second) {
						return
					}
				}
			}

			settle()
			all := listAll()
			if len(all) == 0 {
				sc.Fail("No containers matching '" + filter + "'")
				sc.AddFix(cli + " ps -a")
				sc.AddHealth("Containers", "no matching containers")
				sc.SetHeadline("no containers")
				return
			}

			started := 0
			if !sc.DryRun {
				stateRes := sc.Runner.Run(ctx, runner.CmdSpec{
					Name: cli, Args: []string{"ps", "-a", "--filter", "name=" + filter, "--format", "{{.Names}} {{.State}}"}, Timeout: 15 * time.Second,
				})
				for _, line := range nonEmptyLines(stateRes.Output) {
					f := strings.Fields(line)
					if len(f) >= 2 && f[1] != "running" {
						r := sc.RunCmd(ctx, runner.CmdSpec{Name: cli, Args: []string{"start", f[0]}, Timeout: 30 * time.Second})
						if r.ExitCode == 0 {
							sc.OK("Started " + f[0])
							started++
						} else {
							sc.Warn("Couldn't start " + f[0])
						}
					}
				}
				// Ensure matched containers auto-restart.
				for _, c := range all {
					pol := firstLine(sc.Runner.Run(ctx, runner.CmdSpec{
						Name: cli, Args: []string{"inspect", "-f", "{{.HostConfig.RestartPolicy.Name}}", c}, Timeout: 5 * time.Second,
					}).Output)
					if pol == "no" {
						if sc.Runner.Run(ctx, runner.CmdSpec{Name: cli, Args: []string{"update", "--restart", "unless-stopped", c}, Timeout: 10 * time.Second}).ExitCode == 0 {
							sc.Note("Set " + c + " to restart automatically")
						}
					}
				}
				settle()
			}

			running := nonEmptyLines(sc.Runner.Run(ctx, runner.CmdSpec{
				Name: cli, Args: []string{"ps", "--filter", "name=" + filter, "--format", "{{.Names}}"}, Timeout: 15 * time.Second,
			}).Output)
			want := len(all)
			if sc.Config.ExpectedContainers > 0 {
				want = sc.Config.ExpectedContainers
			}
			if len(running) >= want {
				sc.OK(fmt.Sprintf("%d/%d containers running", len(running), want))
				sc.AddHealth("Containers", fmt.Sprintf("%d/%d containers running", len(running), want))
			} else {
				sc.Fail(fmt.Sprintf("Only %d/%d containers running (filter: %s)", len(running), want, filter))
				sc.AddFix(cli + " ps -a --filter name=" + filter)
				sc.AddHealth("Containers", fmt.Sprintf("only %d/%d containers running", len(running), want))
			}
			hl := fmt.Sprintf("%d/%d running", len(running), want)
			if started > 0 {
				hl += fmt.Sprintf(" · started %d", started)
			}
			sc.SetHeadline(hl)
		},
	}
}

func raycastStep() *engine.Step {
	return &engine.Step{
		ID:          "raycast",
		Name:        "Raycast",
		ShortName:   "Raycast",
		Lane:        state.LaneServices,
		WaitForCask: "raycast",
		Autonomy:    engine.AutonomyInteractiveOnly,
		Detect: func(_ context.Context, _ runner.Runner, _ *config.Config) bool {
			_, err := os.Stat("/Applications/Raycast.app")
			return err == nil
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if _, err := os.Stat("/Applications/Raycast.app"); err != nil {
				sc.Note("Raycast not installed")
				sc.SetHeadline("not installed")
				return
			}
			if sc.Runner.Run(ctx, runner.CmdSpec{Name: "/usr/bin/pgrep", Args: []string{"-xq", "Raycast"}, Timeout: 5 * time.Second}).ExitCode == 0 {
				sc.OK("Raycast is running")
				sc.SetHeadline("running")
				return
			}
			if sc.DryRun {
				sc.Warn("Raycast is not running")
				sc.SetHeadline("not running")
				return
			}
			if sc.Runner.Run(ctx, runner.CmdSpec{Name: "/usr/bin/open", Args: []string{"-ga", "Raycast"}, Timeout: 10 * time.Second}).ExitCode == 0 {
				sc.OK("Reopened Raycast")
				sc.SetHeadline("reopened")
			} else {
				sc.Warn("Couldn't open Raycast (needs a logged-in GUI session)")
				sc.SetHeadline("not running")
			}
		},
	}
}
