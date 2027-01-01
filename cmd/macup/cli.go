package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"
)

type cliFlags struct {
	subcmd         string
	subArgs        []string
	only           string
	interactive    bool
	dryRun         bool
	list           bool
	last           bool
	lastN          int
	full           bool
	md             bool
	jsonOut        bool
	cardMode       string // auto | compact | full
	verbose        bool
	plain          bool
	icons          string // "", "auto", "nerd", "unicode", "ascii"
	serial         bool
	stayOpen       bool
	noStay         bool
	touchID        bool
	enable         bool
	disable        bool
	quick          bool
	deep           bool
	prompt         bool
	greeting       bool
	explain        bool
	prune          bool
	unquarantine   string
	force          bool
	yes            bool // answer a rollback --last question with yes
	includeSnoozed bool
	exitCode       bool
	since          string
	tab            string
	testFlag       bool
	complete       bool
	version        bool
	help           bool
	helpAll        bool // "macup help all"
}

var errCancelled = errors.New("cancelled")

func printJSON(v any) int {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintln(os.Stderr, "macup: cannot write JSON output")
		return 1
	}
	return 0
}

// persistRunRecord renders and saves the ASCII summary, full ASCII, and Markdown artifacts for rec.
// Returns summaryASCII so callers can append it to the run log file without re-rendering.
func persistRunRecord(store *state.Store, rec *state.RunRecord, saveToStore bool) string {
	// Snapshots expire after a run even when nothing was upgraded, but only
	// under the run lock: report actions save records without it.
	if saveToStore && store.HoldsRunLock() {
		if _, err := store.PruneRollbacks(time.Now(), false); err != nil {
			rec.AddNotice("couldn't remove expired rollback snapshots: " + err.Error())
		}
	}
	summaryASCII := ui.RenderReport(rec, ui.ReportOptions{Width: 100, Mode: ui.ModeASCII, Full: false, CardMode: "auto"})
	if !saveToStore {
		return summaryASCII
	}
	fullASCII := ui.RenderReport(rec, ui.ReportOptions{Width: 100, Mode: ui.ModeASCII, Full: true, CardMode: "full"})
	mdReport := ui.RenderReport(rec, ui.ReportOptions{Width: 100, Mode: ui.ModeMD, Full: true})
	_ = store.SaveRun(rec, summaryASCII, fullASCII, mdReport)
	return summaryASCII
}

func firstErrSummary(out string, code int) string {
	for _, l := range strings.Split(out, "\n") {
		low := strings.ToLower(l)
		if strings.Contains(low, "error:") || strings.Contains(low, "failed") {
			c := runner.RedactSecrets(runner.CleanActivityLine(l))
			if runes := []rune(c); len(runes) > 100 {
				c = string(runes[:100])
			}
			if c != "" {
				return c
			}
		}
	}
	return fmt.Sprintf("exit %d", code)
}

var onlyStepAliasGroups = []struct {
	aliases []string
	targets []string
}{
	{[]string{"go", "golang"}, []string{"go-tools"}},
	{[]string{"python", "py"}, []string{"uv", "uv-python", "pipx", "poetry", "pdm", "pixi", "conda", "pyenv"}},
	{[]string{"node", "js", "javascript", "ts", "typescript"}, []string{"brew-npm", "npm-global", "nvm", "fnm", "volta", "bun", "deno-self", "pnpm-global", "yarn-global"}},
	{[]string{"npm"}, []string{"brew-npm", "npm-global"}},
	{[]string{"pnpm"}, []string{"pnpm-global"}},
	{[]string{"yarn"}, []string{"yarn-global"}},
	{[]string{"jvm", "java"}, []string{"sdkman", "coursier", "jbang"}},
	{[]string{"ruby", "gem", "gems"}, []string{"rbenv", "ruby-gems", "cocoapods"}},
	{[]string{"rust", "cargo"}, []string{"rust"}},
	{[]string{"dotnet", ".net"}, []string{"dotnet-tools"}},
	{[]string{"elixir", "mix"}, []string{"elixir-mix"}},
	{[]string{"php", "composer"}, []string{"composer-global"}},
	{[]string{"k8s", "kubernetes"}, []string{"krew", "helm-plugins"}},
	{[]string{"helm"}, []string{"helm-plugins"}},
	{[]string{"editors", "editor", "ide"}, []string{"editor-extensions", "nvim-lazy", "vim-plug"}},
	{[]string{"vim", "nvim", "neovim"}, []string{"nvim-lazy", "vim-plug"}},
	{[]string{"brew", "homebrew"}, []string{"brew-update", "brew-upgrade", "brew-cleanup"}},
	{[]string{"claude"}, []string{"claude-code"}},
	{[]string{"supabase"}, []string{"supabase-cli"}},
	{[]string{"docker", "orbstack", "podman", "colima", "rancher"}, []string{"docker", "containers"}},
	{[]string{"shell"}, []string{"shell-plugins", "tmux-plugins"}},
	{[]string{"omz", "oh-my-zsh", "zsh", "fish", "prezto"}, []string{"shell-plugins"}},
	{[]string{"tmux"}, []string{"tmux-plugins"}},
	{[]string{"vscode", "cursor", "windsurf", "antigravity", "vscodium", "zed", "kiro", "positron"}, []string{"editor-extensions"}},
	{[]string{"port", "macports"}, []string{"macports"}},
	{[]string{"nix"}, []string{"nix-profile"}},
	{[]string{"az", "azure"}, []string{"azure-cli"}},
	{[]string{"gcp", "gcloud"}, []string{"gcloud"}},
	{[]string{"pod", "cocoapods"}, []string{"cocoapods"}},
	{[]string{"clean", "cleanup"}, []string{"brew-cleanup", "housekeeping"}},
	{[]string{"final", "check", "verify"}, []string{"final-check"}},
	{[]string{"macos", "apple", "os", "clt"}, []string{"macos-updates"}},
	{[]string{"apps", "app", "sparkle"}, []string{"apps-audit"}},
	{[]string{"gh", "github"}, []string{"gh-extensions"}},
	{[]string{"chezmoi"}, []string{"chezmoi-self"}},
	{[]string{"deno"}, []string{"deno-self"}},
}

var onlyStepAliases map[string][]string

func init() {
	onlyStepAliases = make(map[string][]string, 96)
	for _, g := range onlyStepAliasGroups {
		for _, a := range g.aliases {
			onlyStepAliases[a] = g.targets
		}
	}
}

var onlyLaneAliases = map[string]state.Lane{
	"toolchains": state.LaneToolchains,
	"runtimes":   state.LaneToolchains,
	"system":     state.LaneSystem,
	"services":   state.LaneServices,
	"wrapup":     state.LaneWrapup,
	"wrap-up":    state.LaneWrapup,
}

func sliceContainsFold(list []string, target string) bool {
	for _, item := range list {
		if strings.EqualFold(item, target) {
			return true
		}
	}
	return false
}

func matchOnlyToken(tok string, steps []*engine.Step, catalog []providers.ProviderInfo) []string {
	numIdx, numErr := strconv.Atoi(tok)
	isNumeric := numErr == nil
	if isNumeric && numIdx >= 1 && numIdx <= len(steps) {
		return []string{steps[numIdx-1].ID}
	}

	lc := strings.ToLower(tok)
	var hits []string
	for _, st := range steps {
		if strings.EqualFold(st.ID, lc) {
			hits = append(hits, st.ID)
		}
	}
	if len(hits) > 0 || isNumeric {
		return hits
	}

	if targets, ok := onlyStepAliases[lc]; ok {
		for _, st := range steps {
			if sliceContainsFold(targets, st.ID) {
				hits = append(hits, st.ID)
			}
		}
		return hits
	}

	laneTarget, isLaneAlias := onlyLaneAliases[lc]
	for _, st := range steps {
		if strings.EqualFold(string(st.Lane), lc) || (isLaneAlias && st.Lane == laneTarget) {
			hits = append(hits, st.ID)
		}
	}
	if len(hits) > 0 || isLaneAlias || len(lc) < 2 {
		return hits
	}

	// Never fall through to substring matching for exact inactive catalog step IDs.
	for _, p := range catalog {
		if !p.Active && strings.EqualFold(p.ID, lc) {
			return nil
		}
	}
	for _, st := range steps {
		if strings.Contains(strings.ToLower(st.ID), lc) ||
			strings.Contains(strings.ToLower(st.ShortName), lc) {
			hits = append(hits, st.ID)
		}
	}
	return hits
}

func resolveOnlySteps(steps []*engine.Step, catalog []providers.ProviderInfo, onlyCSV string) (map[string]bool, error) {
	sel := make(map[string]bool, len(steps))
	matchedAny := false

	for _, raw := range strings.Split(onlyCSV, ",") {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			continue
		}
		hits := matchOnlyToken(tok, steps, catalog)
		if len(hits) == 0 {
			return nil, diagnoseMissingStep(tok, steps, catalog)
		}
		for _, id := range hits {
			sel[id] = true
		}
		matchedAny = true
	}

	if !matchedAny {
		return nil, fmt.Errorf("--only requires at least one step number or name")
	}
	return sel, nil
}

func diagnoseInactiveCatalog(tok string, catalog []providers.ProviderInfo, pred func(providers.ProviderInfo) bool) error {
	matched, disabled := 0, 0
	for _, p := range catalog {
		if p.Active || !pred(p) {
			continue
		}
		matched++
		if p.Disabled {
			disabled++
		}
	}
	if matched == 0 {
		return nil
	}
	if disabled == matched {
		return fmt.Errorf("step %q is disabled on this Mac via config (see 'macup providers')", tok)
	}
	return fmt.Errorf("step %q is dormant/disabled on this Mac (see 'macup providers')", tok)
}

func diagnoseMissingStep(tok string, steps []*engine.Step, catalog []providers.ProviderInfo) error {
	if numIdx, err := strconv.Atoi(tok); err == nil {
		if len(steps) == 0 {
			return fmt.Errorf("no step matches %q (no active steps; see 'macup providers')", tok)
		}
		return fmt.Errorf("step index %d out of range (1..%d; see 'macup --list')", numIdx, len(steps))
	}
	lc := strings.ToLower(tok)
	targets, isAlias := onlyStepAliases[lc]
	laneTarget, isLaneAlias := onlyLaneAliases[lc]

	if err := diagnoseInactiveCatalog(tok, catalog, func(p providers.ProviderInfo) bool {
		return strings.EqualFold(p.ID, lc)
	}); err != nil {
		return err
	}
	if isAlias {
		if err := diagnoseInactiveCatalog(tok, catalog, func(p providers.ProviderInfo) bool {
			return sliceContainsFold(targets, p.ID)
		}); err != nil {
			return err
		}
	} else if err := diagnoseInactiveCatalog(tok, catalog, func(p providers.ProviderInfo) bool {
		return strings.EqualFold(string(p.Lane), lc) || (isLaneAlias && p.Lane == laneTarget)
	}); err != nil {
		return err
	}
	if !isAlias && !isLaneAlias && len(lc) >= 2 {
		if err := diagnoseInactiveCatalog(tok, catalog, func(p providers.ProviderInfo) bool {
			return strings.Contains(strings.ToLower(p.ID), lc) ||
				strings.Contains(strings.ToLower(p.ShortName), lc) ||
				strings.Contains(strings.ToLower(p.Name), lc)
		}); err != nil {
			return err
		}
	}

	if len(steps) == 0 {
		return fmt.Errorf("no step matches %q (no active steps; see 'macup providers')", tok)
	}
	ids := make([]string, 0, len(steps))
	for _, st := range steps {
		ids = append(ids, st.ID)
	}
	return fmt.Errorf("no step matches %q (active steps: %s; see 'macup --list')", tok, strings.Join(ids, ", "))
}

func selectSteps(steps []*engine.Step, catalog []providers.ProviderInfo, est map[string]int, host, macos string, theme ui.Theme, fl cliFlags) (map[string]bool, error) {
	return selectStepsWithContext(context.Background(), steps, catalog, est, host, macos, theme, fl)
}

func selectStepsWithContext(ctx context.Context, steps []*engine.Step, catalog []providers.ProviderInfo, est map[string]int, host, macos string, theme ui.Theme, fl cliFlags) (map[string]bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if fl.only != "" {
		return resolveOnlySteps(steps, catalog, fl.only)
	}
	if ctx.Err() != nil {
		return nil, errCancelled
	}
	sel := make(map[string]bool, len(steps))

	// Native Bubble Tea lane-grouped Step Picker (zero external `gum` dependency!).
	if fl.interactive && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) {
		w, h, _ := term.GetSize(int(os.Stdout.Fd()))
		pm := ui.NewPickerModel(ui.PickerConfig{
			Theme:  theme,
			Steps:  steps,
			Est:    est,
			Host:   host,
			MacOS:  macos,
			DryRun: fl.dryRun,
			Width:  w,
			Height: h,
		})
		return runStepPicker(ctx, pm, tea.WithAltScreen(), tea.WithMouseCellMotion())
	}

	for _, st := range steps {
		sel[st.ID] = true
	}
	return sel, nil
}

func runStepPicker(ctx context.Context, pm ui.PickerModel, opts ...tea.ProgramOption) (map[string]bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil, errCancelled
	}
	opts = append(append([]tea.ProgramOption(nil), opts...), tea.WithContext(ctx))
	prog := tea.NewProgram(pm, opts...)
	finalModel, err := prog.Run()
	if err != nil {
		if errors.Is(err, tea.ErrProgramKilled) || ctx.Err() != nil {
			return nil, errCancelled
		}
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, errCancelled
	}
	if res, ok := finalModel.(ui.PickerModel); ok {
		if res.Cancelled() || !res.Confirmed() {
			return nil, errCancelled
		}
		return res.Selected(), nil
	}
	return nil, errCancelled
}

func applyNetworkOptions(opts *engine.Options, r runner.Runner) {
	opts.CheckRoute = func(ctx context.Context) (bool, string) {
		return automate.HasActiveNetworkRoute(ctx, r)
	}
	opts.CheckCaptive = func(ctx context.Context) (bool, string) {
		_, captive, detail := automate.ProbeNetworkHealth(ctx, r)
		return captive, detail
	}
}

type plainNetPrinter struct {
	wasOffline           bool
	lastStatus           engine.NetworkStatus
	offlineSince         time.Time
	lastOfflineElapsed   time.Duration
	lastHeartbeatElapsed time.Duration
}

func (p *plainNetPrinter) handle(w io.Writer, ns *engine.NetworkState) {
	if ns == nil || w == nil {
		return
	}
	if ns.Elapsed > p.lastOfflineElapsed {
		p.lastOfflineElapsed = ns.Elapsed
	}
	effectiveElapsed := ns.Elapsed
	if effectiveElapsed <= 0 {
		effectiveElapsed = p.lastOfflineElapsed
	}
	roundedSecs := func(d time.Duration) int {
		if d <= 0 {
			return 0
		}
		return int(d.Round(time.Second) / time.Second)
	}
	switch ns.Status {
	case engine.NetworkReconnecting:
		if p.lastStatus != engine.NetworkReconnecting {
			p.wasOffline = true
			p.lastStatus = engine.NetworkReconnecting
			if p.offlineSince.IsZero() {
				p.offlineSince = time.Now()
			}
			p.lastHeartbeatElapsed = ns.Elapsed
			_, _ = fmt.Fprintln(w, " -- [NET] offline - waiting for network route...")
		} else if ns.Elapsed-p.lastHeartbeatElapsed >= 30*time.Second {
			p.lastHeartbeatElapsed = ns.Elapsed
			_, _ = fmt.Fprintf(w, " -- [NET] still offline (%ds elapsed)...\n", roundedSecs(ns.Elapsed))
		}
	case engine.NetworkCaptive:
		if p.lastStatus != engine.NetworkCaptive {
			p.wasOffline = true
			p.lastStatus = engine.NetworkCaptive
			_, _ = fmt.Fprintln(w, " !! [NET] captive portal detected - sign in in browser, then retry")
		}
	case engine.NetworkOffline:
		if p.lastStatus != engine.NetworkOffline {
			p.wasOffline = true
			p.lastStatus = engine.NetworkOffline
			_, _ = fmt.Fprintf(w, " !! [NET] still offline after %ds - skipping remaining retries\n", roundedSecs(effectiveElapsed))
		}
	case engine.NetworkOnline:
		if p.wasOffline {
			if effectiveElapsed <= 0 && !p.offlineSince.IsZero() {
				effectiveElapsed = time.Since(p.offlineSince)
			}
			_, _ = fmt.Fprintf(w, " OK [NET] reconnected after %ds - resuming\n", roundedSecs(effectiveElapsed))
		}
		p.wasOffline = false
		p.lastStatus = engine.NetworkOnline
		p.offlineSince = time.Time{}
		p.lastOfflineElapsed = 0
		p.lastHeartbeatElapsed = 0
	}
}

func streamPlainEvents(events <-chan engine.Event, steps []*engine.Step, theme ui.Theme, verbose, silent bool) {
	streamPlainEventsTo(os.Stdout, events, steps, theme, verbose, silent)
}

func streamPlainEventsTo(w io.Writer, events <-chan engine.Event, steps []*engine.Step, theme ui.Theme, verbose, silent bool) {
	if w == nil {
		w = io.Discard
	}
	type plainStepMeta struct {
		index     int
		shortName string
	}
	metaByID := make(map[string]plainStepMeta, len(steps))
	stepIdx := 0
	for _, st := range steps {
		if st == nil || st.ID == "" {
			continue
		}
		if _, dup := metaByID[st.ID]; dup {
			continue
		}
		stepIdx++
		name := st.ShortName
		if name == "" {
			name = st.Name
		}
		if name == "" {
			name = st.ID
		}
		metaByID[st.ID] = plainStepMeta{index: stepIdx, shortName: name}
	}
	stepLabel := func(stepID string) (int, string) {
		idx, name := 0, stepID
		if m, ok := metaByID[stepID]; ok {
			idx, name = m.index, m.shortName
		}
		return idx, ui.PadRightRunes(ui.SanitizeText(name, true), 20, true)
	}

	type retryKey struct {
		stepID  string
		attempt int
	}
	seenRetry := make(map[retryKey]bool)
	seenFetchRetry := make(map[string]bool)
	var netPrint plainNetPrinter

	for ev := range events {
		if silent {
			continue
		}
		switch ev.Kind {
		case engine.EventNetworkState:
			netPrint.handle(w, ev.Network)

		case engine.EventStepActivity:
			if ev.RetryAttempt <= 0 || ev.NetWaiting || strings.EqualFold(strings.TrimSpace(ev.RetryCause), "captive portal") {
				continue
			}
			rk := retryKey{stepID: ev.StepID, attempt: ev.RetryAttempt}
			if seenRetry[rk] {
				continue
			}
			seenRetry[rk] = true
			idx, paddedName := stepLabel(ev.StepID)
			cause := ui.SanitizeText(strings.TrimSpace(ev.RetryCause), true)
			if cause == "" {
				cause = "network drop"
			}
			waitPart := ""
			if ev.RetryWaitSec > 0 {
				waitPart = fmt.Sprintf(" in %ds", ev.RetryWaitSec)
			}
			_, _ = fmt.Fprintf(w, " !! %02d %-20s retry %d/%d%s (%s)\n", idx, paddedName, ev.RetryAttempt, max(ev.RetryMax, ev.RetryAttempt), waitPart, cause)

		case engine.EventStepProgress:
			if ev.Progress == nil || ev.Progress.Retrying <= 0 || seenFetchRetry[ev.StepID] {
				continue
			}
			seenFetchRetry[ev.StepID] = true
			idx, paddedName := stepLabel(ev.StepID)
			_, _ = fmt.Fprintf(w, " !! %02d %-20s Downloading %d/%d (retrying %d dropped)\n",
				idx, paddedName, ev.Progress.Current, ev.Progress.Total, ev.Progress.Retrying)

		case engine.EventStepDone:
			if ev.Record == nil {
				continue
			}
			r := ev.Record
			if r.Status == state.StatusSkip && r.Summary == "not selected" {
				continue
			}
			g, gs := theme.StatusGlyph(r.Status)
			dur := ""
			if r.Status != state.StatusSkip {
				dur = ui.FormatDur(r.DurationSec)
			}
			_, _ = fmt.Fprintf(w, " %s %02d %-20s %-48s %8s\n",
				gs.Render(g), r.Index,
				ui.PadRightRunes(ui.SanitizeText(r.ShortName, theme.IsASCII()), 20, theme.IsASCII()),
				ui.ClipRunes(ui.SanitizeText(r.Summary, theme.IsASCII()), 48, theme.IsASCII()),
				dur)
			for _, p := range r.Problems {
				if p.Message != r.Summary {
					pg, pgs := theme.StatusGlyph(p.Severity)
					_, _ = fmt.Fprintf(w, "       %s %s\n", pgs.Render(pg), ui.SanitizeText(p.Message, theme.IsASCII()))
				}
			}
		}
	}
}

// consumeFlagVal reads the value for a "--flag val" or "--flag=val" option at args[*idx],
// advancing *idx when consuming the next argument. Returns ok=false if missing, empty, or flag-like.
func consumeFlagVal(args []string, idx *int, name string) (string, bool) {
	if v, hasEq := strings.CutPrefix(args[*idx], name+"="); hasEq {
		return v, strings.TrimSpace(v) != ""
	}
	if *idx+1 >= len(args) || strings.HasPrefix(args[*idx+1], "-") {
		return "", false
	}
	*idx++
	return args[*idx], strings.TrimSpace(args[*idx]) != ""
}

func parseFlags(args []string) (cliFlags, error) {
	fl := cliFlags{lastN: 1, cardMode: "auto"}
	if os.Getenv("MACUP_VERBOSE") == "1" {
		fl.verbose = true
	}
	if os.Getenv("MACUP_PARALLEL") == "0" {
		fl.serial = true
	}

	knownSubcmds := map[string]bool{
		"run": true, "init": true, "icons": true, "settings": true, "check": true, "report": true, "audit": true, "adopt": true,
		"diff": true, "doctor": true, "snapshot": true, "providers": true,
		"history": true, "last": true, "list": true, "touchid": true,
		"config": true, "completion": true,
		"status": true, "schedule": true, "daemon": true, "autopilot": true, "rollback": true, "pin": true, "unpin": true,
		"open": true, "notify": true, "plan": true, "menubar": true, "fleet": true,
	}
	subcmdsAcceptingArgs := map[string]bool{
		"adopt": true, "config": true, "icons": true, "settings": true, "last": true, "report": true, "history": true,
		"touchid": true, "diff": true, "completion": true, "schedule": true, "providers": true,
		"daemon": true, "autopilot": true, "rollback": true, "snapshot": true, "pin": true, "unpin": true, "audit": true, "status": true,
		"open": true, "notify": true, "fleet": true,
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			fl.subArgs = append(fl.subArgs, args[i+1:]...)
			break
		}
		if fl.subcmd == "" && knownSubcmds[arg] {
			fl.subcmd = arg
			continue
		}
		switch {
		case arg == "-i" || arg == "--interactive":
			fl.interactive = true
		case arg == "--dry-run" || arg == "-n":
			fl.dryRun = true
		case strings.HasPrefix(arg, "--dry-run=") || strings.HasPrefix(arg, "-n="):
			return fl, fmt.Errorf("--dry-run takes no value")
		case arg == "--only" || strings.HasPrefix(arg, "--only="):
			val, ok := consumeFlagVal(args, &i, "--only")
			if !ok {
				return fl, fmt.Errorf("--only requires a step list (e.g. --only brew,rust)")
			}
			fl.only = val
		case arg == "--since" || strings.HasPrefix(arg, "--since="):
			val, ok := consumeFlagVal(args, &i, "--since")
			if !ok {
				return fl, fmt.Errorf("--since requires a duration (e.g. --since 7d)")
			}
			fl.since = val
		case arg == "--complete":
			fl.complete = true
		case arg == "--list":
			fl.list = true
		case arg == "--last":
			fl.last = true
			if i+1 < len(args) {
				if n, err := strconv.Atoi(args[i+1]); err == nil && n >= 1 {
					fl.lastN = n
					i++
				}
			}
		case strings.HasPrefix(arg, "--last="):
			fl.last = true
			v := strings.TrimPrefix(arg, "--last=")
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return fl, fmt.Errorf("--last takes a positive run number")
			}
			fl.lastN = n
		case arg == "--full":
			fl.full = true
		case arg == "--md":
			fl.md = true
		case arg == "--json":
			fl.jsonOut = true
		case arg == "--compact":
			fl.cardMode = "compact"
		case arg == "--full-card":
			fl.cardMode = "full"
		// As in brew, -v alone asks for the version.
		case arg == "-v" && len(args) == 1:
			fl.version = true
		case arg == "-v" || arg == "--verbose":
			fl.verbose = true
		case arg == "--plain":
			fl.plain = true
		case arg == "--icons" || strings.HasPrefix(arg, "--icons="):
			val, ok := consumeFlagVal(args, &i, "--icons")
			val = strings.ToLower(strings.TrimSpace(val))
			if _, valid := ui.ParseIconMode(val); !ok || !valid {
				return fl, fmt.Errorf("--icons must be one of: auto, nerd, unicode, ascii")
			}
			fl.icons = val
		case arg == "--serial":
			fl.serial = true
		case arg == "--stay":
			fl.stayOpen = true
		case arg == "--no-stay":
			fl.noStay = true
		case arg == "--touchid":
			fl.touchID = true
		case arg == "--enable":
			fl.enable = true
		case arg == "--disable":
			fl.disable = true
		case arg == "--quick":
			fl.quick = true
		case arg == "--deep":
			fl.deep = true
		case arg == "--prompt":
			fl.prompt = true
		case arg == "--greeting":
			fl.greeting = true
		case arg == "--explain":
			fl.explain = true
		case arg == "--prune":
			fl.prune = true
		case arg == "--unquarantine" || strings.HasPrefix(arg, "--unquarantine="):
			val, ok := consumeFlagVal(args, &i, "--unquarantine")
			if !ok {
				return fl, fmt.Errorf("--unquarantine requires a package name")
			}
			fl.unquarantine = strings.TrimSpace(val)
		case arg == "--yes" || arg == "-y":
			fl.yes = true
		case arg == "--force":
			fl.force = true
		case arg == "--include-snoozed":
			fl.includeSnoozed = true
		case arg == "--exit-code":
			fl.exitCode = true
		case arg == "--tab" || strings.HasPrefix(arg, "--tab="):
			val, ok := consumeFlagVal(args, &i, "--tab")
			if !ok {
				return fl, fmt.Errorf("--tab requires a tab name (overview, changes, attention, steps, logs, apps, history)")
			}
			fl.tab = strings.ToLower(strings.TrimSpace(val))
		case arg == "--test":
			fl.testFlag = true
		case arg == "--version" || arg == "-V" || (arg == "version" && fl.subcmd == ""):
			fl.version = true
		case arg == "-h" || arg == "--help" || (arg == "help" && fl.subcmd == ""):
			fl.help = true
		case arg == "all" && fl.help && fl.subcmd == "":
			fl.helpAll = true
		default:
			name, _, hasValue := strings.Cut(arg, "=")
			switch {
			case hasValue && slices.Contains(switchFlags, name):
				return fl, fmt.Errorf("%s takes no value. Nothing changed.", name)
			case isFlagArg(arg) && !slices.Contains(subArgFlags[fl.subcmd], name):
				return fl, unknownFlag(fl.subcmd, arg)
			case subcmdsAcceptingArgs[fl.subcmd]:
				fl.subArgs = append(fl.subArgs, arg)
			case fl.subcmd == "":
				return fl, unknownCommand(arg, knownSubcmds)
			default:
				return fl, fmt.Errorf("unknown option %q", arg)
			}
		}
	}
	if fl.quick && fl.subcmd != "init" {
		return fl, fmt.Errorf("--quick is only valid with init")
	}
	// Never silently run a live command when the caller requested a preview.
	if fl.dryRun || fl.subcmd == "check" {
		if fl.touchID {
			return fl, fmt.Errorf("--touchid cannot be combined with check or --dry-run")
		}
		switch fl.subcmd {
		case "completion":
			if len(fl.subArgs) > 0 && strings.ToLower(fl.subArgs[0]) == "install" {
				return fl, fmt.Errorf("--dry-run cannot be combined with completion install")
			}
		case "autopilot":
			if !fl.explain {
				return fl, fmt.Errorf("use autopilot --explain to preview a run")
			}
		case "schedule", "pin", "unpin", "snapshot", "touchid", "config", "settings", "icons", "open", "notify":
			return fl, fmt.Errorf("--dry-run cannot be combined with %s", fl.subcmd)
		}
	}
	switch fl.subcmd {
	case "plan", "menubar", "fleet", "init", "snapshot":
		// Fail before creating files or opening a menu for an unsupported flag.
		if fl.subcmd == "snapshot" {
			// Only a bare snapshot command may capture a new inventory.
			a := fl.subArgs
			if len(a) > 0 && !(a[0] == "list" && len(a) == 1 || a[0] == "diff" && len(a) <= 3) {
				return fl, fmt.Errorf("expected snapshot [list|diff [A] [B]]")
			}
		} else if fl.subcmd != "fleet" && len(fl.subArgs) != 0 {
			return fl, fmt.Errorf("%s takes no arguments", fl.subcmd)
		}
		for _, arg := range args {
			if arg == "--" {
				break
			}
			if !strings.HasPrefix(arg, "-") {
				continue
			}
			name, _, _ := strings.Cut(arg, "=")
			switch name {
			case "--help", "-h", "--version", "-V", "--plain", "--json", "-v", "--verbose", "--icons", "--quick":
				continue
			case "--dry-run", "-n":
				if fl.subcmd != "fleet" {
					continue
				}
			case "--exit-code":
				if fl.subcmd == "fleet" {
					continue
				}
			case "--md":
				if fl.subcmd == "snapshot" {
					continue
				}
			}
			return fl, fmt.Errorf("%s cannot be combined with %s", name, fl.subcmd)
		}
	}
	if !fl.help {
		if err := checkOperands(fl); err != nil {
			return fl, err
		}
		if err := checkFlags(fl, args); err != nil {
			return fl, err
		}
	}
	return fl, nil
}

func detectRenderMode(fl cliFlags) ui.RenderMode {
	if fl.md {
		return ui.ModeMD
	}
	if fl.plain || !term.IsTerminal(int(os.Stdout.Fd())) || os.Getenv("TERM") == "dumb" {
		return ui.ModeASCII
	}
	if os.Getenv("NO_COLOR") != "" {
		return ui.ModeMono
	}
	return ui.ModeColor
}

// resolveUI is the single resolution entrypoint across every macup subcommand.
func resolveUI(cfg *config.Config, fl cliFlags) (ui.RenderMode, ui.IconResolution, ui.Theme) {
	mode := detectRenderMode(fl)
	cfgIcons := ""
	if cfg != nil {
		cfgIcons = cfg.Icons
		ui.SetUIPrefs(ui.UIPrefs{
			Theme:     cfg.Theme,
			Density:   cfg.UIDensity,
			MaxWidth:  cfg.MaxWidth,
			BrandIcon: cfg.BrandIcon,
		})
	}
	res := ui.ResolveIconMode(ui.IconResolveInput{
		RenderMode: mode,
		PlainFlag:  fl.plain,
		CLIFlag:    fl.icons,
		EnvVar:     os.Getenv("MACUP_ICONS"),
		ConfigVal:  cfgIcons,
		StdoutTTY:  term.IsTerminal(int(os.Stdout.Fd())),
		PromptMode: fl.subcmd == "status" && fl.prompt,
	})
	return mode, res, ui.NewThemeWithIcons(mode, res.Effective)
}

func termWidth() int {
	w, _, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil || w <= 0 {
		return 100
	}
	if w > 220 {
		return 220
	}
	if w < 60 {
		return 60
	}
	return w
}

var reReboot = regexp.MustCompile(`(?i)(must|need to|should) reboot|re(boot|start) (is )?required|requires? a (reboot|restart)|(must|need to|should) restart (your |the )?(mac|computer|system)`)

func detectRebootNotice(logPath string) string {
	data, err := os.ReadFile(logPath)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.Contains(line, "restart required)") || strings.Contains(line, "[macos-updates]") {
			continue
		}
		if reReboot.MatchString(line) {
			clean := runner.CleanActivityLine(line)
			if runes := []rune(clean); len(runes) > 120 {
				clean = string(runes[:120])
			}
			return clean
		}
	}
	return ""
}

func readHostName() string {
	if out, err := exec.Command("/usr/sbin/scutil", "--get", "ComputerName").Output(); err == nil {
		if s := strings.TrimSpace(string(out)); s != "" {
			return s
		}
	}
	h, _ := os.Hostname()
	return strings.TrimSuffix(h, ".local")
}

func readMacOSVersion() string {
	out, err := exec.Command("/usr/bin/sw_vers", "-productVersion").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
