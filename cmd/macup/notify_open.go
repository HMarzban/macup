package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
	"github.com/HMarzban/macup/internal/ui"
	"golang.org/x/term"
)

var notifierAppDirFn = automate.DefaultNotifierAppDir

func resolvePreferredTerminal(store *state.Store, fallback string) string {
	if termApp := automate.NormalizeTerminalApp(os.Getenv("TERM_PROGRAM")); termApp != "" {
		return termApp
	}
	if termApp := automate.NormalizeTerminalApp(fallback); termApp != "" {
		return termApp
	}
	if store != nil {
		if ds, _ := store.LoadDaemonState(); ds != nil {
			return automate.NormalizeTerminalApp(ds.PreferredTerminal)
		}
	}
	return ""
}

func notifierConfigFor(cfg *config.Config, store *state.Store) automate.NotifierConfig {
	return automate.NotifierConfig{
		AppDir:   notifierAppDirFn(),
		StateDir: stateDirOf(cfg),
		MacupBin: automate.ResolveStableBinaryPath(""),
		Terminal: resolvePreferredTerminal(store, ""),
	}
}

func recordPreferredTerminal(store *state.Store) {
	if store == nil || !term.IsTerminal(int(os.Stdout.Fd())) {
		return
	}
	norm := automate.NormalizeTerminalApp(os.Getenv("TERM_PROGRAM"))
	if norm == "" {
		return
	}
	if ds, _ := store.LoadDaemonState(); ds != nil && ds.PreferredTerminal == norm {
		return
	}
	_ = store.UpdateDaemonState(func(ds *state.DaemonState) {
		ds.PreferredTerminal = norm
	})
}

// buildRunNotification builds a 3-line Title / Subtitle / Body + deeplink notification
// for completed interactive runs using internal/triage so KEV/CVE advisories and snoozes
// stay consistent with Attention, status, and background daemon notifications.
func buildRunNotification(rec *state.RunRecord, rules *state.RuleSet) automate.Notification {
	if rec == nil {
		return automate.Notification{Title: "macup", Subtitle: "Run complete", Body: "See the run report", DeepLink: "macup://report"}
	}
	proj := triage.FromRun(rec, rules, time.Now())
	act := proj.Actionable()
	secHigh, macosKEV, _, highFormulae, _, _ := proj.SecurityCounts()

	dur := ui.FormatDur(rec.DurationSec)
	subtitle := "Run complete · " + dur
	body := "See the run report"
	deepLink := "macup://report"

	reviewCount := len(act)
	if reviewCount == 0 && len(rec.Steps) == 0 && len(rec.Warnings) > 0 {
		reviewCount = len(rec.Warnings)
	}

	switch {
	case len(rec.Failures) > 0:
		fLbl := "failures"
		if len(rec.Failures) == 1 {
			fLbl = "failure"
		}
		subtitle = fmt.Sprintf("%d %s · %s", len(rec.Failures), fLbl, dur)
		if len(rec.Warnings) > 0 {
			wLbl := "warnings"
			if len(rec.Warnings) == 1 {
				wLbl = "warning"
			}
			subtitle = fmt.Sprintf("%d %s, %d %s · %s", len(rec.Failures), fLbl, len(rec.Warnings), wLbl, dur)
		}
		first := strings.TrimSpace(rec.Failures[0])
		if first != "" {
			body = first
		} else {
			body = "See failed steps in Attention"
		}
		deepLink = "macup://attention"
	case macosKEV > 0:
		lbl := "KEV alerts"
		if macosKEV == 1 {
			lbl = "KEV alert"
		}
		subtitle = fmt.Sprintf("%d macOS %s · %s", macosKEV, lbl, dur)
		body = "Actively exploited macOS vulnerabilities"
		deepLink = "macup://attention"
	case secHigh > 0:
		lbl := "security fixes"
		if secHigh == 1 {
			lbl = "security fix"
		}
		subtitle = fmt.Sprintf("%d %s ready · %s", secHigh, lbl, dur)
		if len(highFormulae) > 0 {
			shown := highFormulae
			if len(shown) > 3 {
				shown = shown[:3]
			}
			body = strings.Join(shown, ", ")
		} else {
			body = "See the Attention tab"
		}
		deepLink = "macup://attention"
	case reviewCount > 0:
		if rec.TotalChanges > 0 {
			subtitle = fmt.Sprintf("%d updated · %d ready for review · %s", rec.TotalChanges, reviewCount, dur)
		} else if reviewCount == 1 {
			subtitle = "1 item needs review · " + dur
		} else {
			subtitle = fmt.Sprintf("%d items need review · %s", reviewCount, dur)
		}
		body = "See the Attention tab"
		deepLink = "macup://attention"
	case proj.Incomplete:
		subtitle = "Run incomplete · " + dur
		if rec.Result == "interrupted" {
			subtitle = "Run interrupted · " + dur
		} else if !triage.CheckIncomplete(rec) {
			subtitle = "Selected steps complete · " + dur
		}
		if rec.TotalChanges > 0 {
			body = fmt.Sprintf("%d updated · See the run report", rec.TotalChanges)
		}
	case rec.TotalChanges > 0:
		subtitle = fmt.Sprintf("%d updated · %s", rec.TotalChanges, dur)
	}

	return automate.Notification{
		Title:    "macup",
		Subtitle: subtitle,
		Body:     body,
		DeepLink: deepLink,
	}
}

// cmdOpen handles `macup open [macup://route]` invoked by clicking a Notification Center
// banner or any macup:// URL on macOS. Strictly allowlists routes and launches the user's
// preferred terminal with zero TCC prompts.
func cmdOpen(ctx context.Context, cfg *config.Config, store *state.Store, r runner.Runner, fl cliFlags) int {
	rawURL := ""
	if len(fl.subArgs) > 0 {
		rawURL = strings.TrimSpace(fl.subArgs[0])
	}
	actTerm := ""
	if rawURL == "" {
		if act, err := automate.LoadNotifyAction(cfg.StateDir); err == nil {
			rawURL = act.URL
			actTerm = act.Terminal
		} else {
			rawURL = "macup://report"
		}
	}
	preferredTerm := resolvePreferredTerminal(store, actTerm)
	if _, err := automate.LaunchDeepLink(ctx, r, cfg.StateDir, automate.ResolveStableBinaryPath(""), rawURL, preferredTerm); err != nil {
		fmt.Fprintf(os.Stderr, "macup open: %v\n", err)
		return 2
	}
	return 0
}

type notifyResult struct {
	title     string
	summary   string
	appPath   string
	termPref  string
	delivery  string
	warn      bool
	isTest    bool
	extraJSON map[string]any
}

// cmdNotify handles `macup notify [status|setup|test]` / `macup notify --test`.
func cmdNotify(ctx context.Context, cfg *config.Config, store *state.Store, r runner.Runner, fl cliFlags) int {
	action := "status"
	if fl.testFlag {
		action = "test"
	} else if len(fl.subArgs) > 0 {
		action = strings.ToLower(strings.TrimSpace(fl.subArgs[0]))
	}
	ncfg := notifierConfigFor(cfg, store)
	appPath := automate.NotifierAppPath(ncfg.AppDir)

	switch action {
	case "setup", "install":
		path, created, err := automate.EnsureNotifierApp(ctx, r, ncfg)
		if err != nil {
			fmt.Fprintf(os.Stderr, "macup notify setup: %v\n", err)
			return 1
		}
		status := "already up to date"
		if created {
			status = "installed and signed"
		}
		return printNotifyResult(cfg, fl, notifyResult{
			title:    "macup notify setup",
			summary:  status,
			appPath:  path,
			termPref: ncfg.Terminal,
		})

	case "test":
		n := automate.Notification{
			Title:     "macup",
			Subtitle:  "Notifications ready",
			Body:      "Test banner from macup",
			DeepLink:  "macup://report",
			Transient: true,
		}
		usedApp, err := automate.SendRichNotification(ctx, r, n, ncfg)
		if err != nil {
			fmt.Fprintf(os.Stderr, "macup notify --test: %v\n", err)
			return 1
		}
		summary := "Sent test banner via macup.app. Banners open the latest alert."
		delivery := "macup.app"
		warn := false
		if !usedApp {
			summary = "Sent via macOS osascript fallback (banner click disabled — run 'macup notify setup')"
			delivery = "fallback"
			warn = true
		}
		return printNotifyResult(cfg, fl, notifyResult{
			title:    "macup notify --test",
			summary:  summary,
			appPath:  appPath,
			termPref: ncfg.Terminal,
			delivery: delivery,
			warn:     warn,
			isTest:   true,
		})

	case "status":
		installed := automate.NotifierInstalled(ncfg.AppDir)
		stateLabel := "not registered yet (created automatically on first alert, or run 'macup notify setup')"
		if installed {
			stateLabel = "registered (custom AppIcon + macup:// click deeplinks)"
		}
		return printNotifyResult(cfg, fl, notifyResult{
			title:    "macup notify",
			summary:  stateLabel,
			appPath:  appPath,
			termPref: ncfg.Terminal,
			warn:     !installed,
			extraJSON: map[string]any{
				"installed":   installed,
				"bundle_id":   automate.NotifierBundleID,
				"policy":      config.NormalizeNotifyPolicy(cfg.Schedule.NotifyPolicy),
				"quiet_hours": cfg.Schedule.QuietStart + "-" + cfg.Schedule.QuietEnd,
			},
		})

	default:
		fmt.Fprintf(os.Stderr, "macup notify: unknown action %q (use: status, setup, test, or --test)\n", action)
		return 2
	}
}

func printNotifyResult(cfg *config.Config, fl cliFlags, res notifyResult) int {
	termName := automate.DetectInstalledTerminal(res.termPref)
	if fl.jsonOut {
		payload := map[string]any{
			"status":             res.summary,
			"app_path":           res.appPath,
			"preferred_terminal": termName,
			"deeplink_scheme":    "macup://",
		}
		if res.delivery != "" {
			payload["delivery"] = res.delivery
		}
		for k, v := range res.extraJSON {
			payload[k] = v
		}
		return printJSON(payload)
	}
	mode, _, theme := resolveUI(cfg, fl)
	ascii := mode == ui.ModeASCII
	shortApp := ui.SanitizeText(state.ShortPath(res.appPath), ascii)
	safeSummary := ui.SanitizeText(res.summary, ascii)
	safeTerm := ui.SanitizeText(termName, ascii)
	routes := []string{"macup://attention", "macup://report", "macup://rollback", "macup://autopilot", "macup://plan", "macup://check"}
	if ascii {
		fmt.Printf("%s: %s\n", ui.SanitizeText(res.title, true), safeSummary)
		fmt.Printf("  App bundle : %s\n", shortApp)
		fmt.Printf("  Terminal   : %s\n", safeTerm)
		fmt.Printf("  Deeplinks  : %s\n", strings.Join(routes, ", "))
		return 0
	}
	cols := termWidth()
	w := ui.StaticWidth(cols)
	st := state.StatusOK
	if res.warn {
		st = state.StatusWarn
	}
	g, gs := theme.StatusGlyph(st)
	sep := " · "
	if theme.IconMode == ui.IconASCII {
		sep = " - "
	}
	lines := []string{
		gs.Render(g) + " " + theme.Bold.Render(safeSummary),
		theme.Dim.Render("App bundle  ") + theme.Cyan.Render(shortApp),
		theme.Dim.Render("Terminal    ") + safeTerm,
		theme.Dim.Render("Deeplinks   ") + theme.Cyan.Render(strings.Join(routes[:3], sep)),
		"            " + theme.Cyan.Render(strings.Join(routes[3:], sep)),
	}
	if !res.isTest {
		lines = append(lines, "", theme.Dim.Render("Send a test alert: ")+theme.Cyan.Render("macup notify --test"))
	}
	fmt.Println()
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard(res.title, automate.NotifierBundleID, lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
	return 0
}
