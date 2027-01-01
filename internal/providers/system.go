package providers

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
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

func macOSScanStatus(usable bool) *state.SourceStatus {
	if usable {
		return &state.SourceStatus{State: state.SourceOK}
	}
	return &state.SourceStatus{State: state.SourceFailed, Reason: "softwareupdate gave no usable answer"}
}

func advisoryStatus(unavailable bool) state.SourceStatus {
	if unavailable {
		return state.SourceStatus{State: state.SourceFailed, Reason: "the Apple security feed could not be read"}
	}
	return state.SourceStatus{State: state.SourceOK}
}

// reportNoMacOSUpdate words the result when softwareupdate offers nothing,
// which alone does not mean the system is patched.
func reportNoMacOSUpdate(sc *engine.StepContext, ver string, adv *state.MacOSSecurityAdvisory, unsupported, fromPlan bool) {
	cached, note := "", ""
	if fromPlan {
		cached, note = " · cached", " (cached)"
	}
	sc.AddCurrent("macOS", fallbackStr(ver, "current"))
	switch {
	case unsupported:
		sc.Warn("macOS " + ver + " no longer receives security updates from Apple; upgrade to a supported release")
		sc.SetHeadline("macOS " + ver + " unsupported" + cached)
	case adv.HasKEV():
		sc.Warn(fmt.Sprintf("Apple SOFA reports macOS %s patches %d actively exploited CVE(s) (not yet offered by softwareupdate)", adv.LatestVersion, len(adv.ActivelyExploitedCVEs)))
		sc.SetHeadline(fmt.Sprintf("KEV advisory (macOS %s)", adv.LatestVersion))
	case adv != nil:
		sc.OK(fmt.Sprintf("No update offered; macOS %s lists %s fixed since %s", adv.LatestVersion, plural(adv.UniqueCVECount, "CVE", "CVEs"), ver))
		sc.SetHeadline(fmt.Sprintf("no update offered (%s lists %s)%s", adv.LatestVersion, plural(adv.UniqueCVECount, "CVE", "CVEs"), cached))
	default:
		sc.OK("macOS is up to date" + note)
		if ver != "" {
			sc.SetHeadline("up to date (macOS " + ver + cached + ")")
		} else {
			sc.SetHeadline("up to date" + cached)
		}
	}
}

// macOSVersion reads the running system's version.
var macOSVersion = currentMacOSFullVersion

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
				sc.CheckedEmpty()
				sc.Note("Skipped (report_macos = false)")
				sc.SetHeadline("skipped")
				return
			}

			// Query Apple SOFA v2 once across all exit paths, including MDM-deferred 0-update exits.
			unsupported := false
			fetchSOFA := func(ver string) *state.MacOSSecurityAdvisory {
				if !sc.Config.CheckSecurityAdvisories {
					return nil
				}
				netAborted, _ := sc.NetworkAborted()
				adv, unavailable, eol := checkMacOSSecurityAdvisory(ctx, sc.Feeds, ver, netAborted)
				unsupported = eol
				if unavailable {
					sc.MarkIncomplete()
				}
				sc.SetAdvisory(advisoryStatus(unavailable))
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
				sc.SetScan(*macOSScanStatus(true))
				sc.Logf("   reused fresh prefetch macOS check (%d updates)", len(updates))
			} else {
				res := sc.RunCmdSmart(ctx, runner.CmdSpec{Name: "/usr/sbin/softwareupdate", Args: []string{"-l"}, Timeout: 120 * time.Second})
				updates = ParseMacOSUpdates(res.Output)
				usable := usableMacOSCheck(res, updates)
				sc.SetScan(*macOSScanStatus(usable))
				if !usable {
					sc.MarkIncomplete()
				}
				if !res.TimedOut && !res.Stalled && strings.Contains(res.Output, "No new software available") {
					ver := macOSVersion()
					if ver == "" {
						ver = firstLine(sc.Runner.Run(ctx, runner.CmdSpec{Name: "/usr/bin/sw_vers", Args: []string{"-productVersion"}, Timeout: 5 * time.Second}).Output)
					}
					reportNoMacOSUpdate(sc, ver, fetchSOFA(ver), unsupported, false)
					return
				}
				if len(updates) == 0 {
					_ = fetchSOFA(macOSVersion())
					sc.Warn("softwareupdate gave no usable answer: " + fallbackStr(firstLine(res.Output), "no output"))
					sc.AddFix("softwareupdate -l")
					sc.AddFix("macup --only macos-updates")
					sc.SetHeadline("couldn't check")
					return
				}
			}

			if len(updates) == 0 {
				ver := macOSVersion()
				reportNoMacOSUpdate(sc, ver, fetchSOFA(ver), unsupported, true)
				return
			}

			sofaAdv := fetchSOFA(macOSVersion())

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
				sc.CheckedEmpty()
				sc.Note("Skipped (update_mas = false)")
				sc.SetHeadline("skipped")
				return
			}
			if _, err := sc.Runner.LookPath("mas"); err != nil {
				sc.CheckedEmpty()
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
				sc.OK(plural(len(apps), "App Store update", "App Store updates") + " available (dry-run)")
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
				if ctx.Err() == nil {
					// Named as a check lists it, so the failure mark carries over.
					label := fmt.Sprintf("%s (%s)", a.Name, fallbackStr(a.Version, "update"))
					sc.AddFailedPackage(state.FailedPackage{Kind: triage.KindMAS, Name: label, Reason: why})
				}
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

var raycastAppPath = "/Applications/Raycast.app"

func raycastStep() *engine.Step {
	return &engine.Step{
		ID:          "raycast",
		Name:        "Raycast",
		ShortName:   "Raycast",
		Lane:        state.LaneServices,
		WaitForCask: "raycast",
		Autonomy:    engine.AutonomyInteractiveOnly,
		Detect: func(_ context.Context, _ runner.Runner, _ *config.Config) bool {
			_, err := os.Stat(raycastAppPath)
			return err == nil
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if _, err := os.Stat(raycastAppPath); err != nil {
				sc.CheckedEmpty()
				sc.Note("Raycast not installed")
				sc.SetHeadline("not installed")
				return
			}
			if sc.Runner.Run(ctx, runner.CmdSpec{Name: "/usr/bin/pgrep", Args: []string{"-xq", "Raycast"}, Timeout: 5 * time.Second}).ExitCode == 0 {
				sc.OK("Raycast is running")
				sc.SetHeadline("running")
				return
			}
			// Only put back what this run quit; an app the user closed stays closed.
			if !sc.Shared.WasAppClosing("raycast") {
				sc.Note("Raycast is not running")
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
