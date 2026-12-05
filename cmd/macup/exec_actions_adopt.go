package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

type appProcessOps struct {
	psComm       func(ctx context.Context) (string, error)
	psTable      func(ctx context.Context) (string, error)
	signalTerm   func(pid int) error
	reopenCmd    func(args ...string) error
	getUID       func() int
	getPID       func() int
	homeDir      func() (string, error)
	pollTimeout  time.Duration
	pollInterval time.Duration
}

func defaultAppProcessOps() appProcessOps {
	return appProcessOps{
		psComm: func(ctx context.Context) (string, error) {
			out, err := exec.CommandContext(ctx, "/bin/ps", "-axo", "comm=").Output()
			return string(out), err
		},
		psTable: func(ctx context.Context) (string, error) {
			out, err := exec.CommandContext(ctx, "/bin/ps", "-axo", "pid=,ppid=,uid=,comm=").Output()
			return string(out), err
		},
		signalTerm: func(pid int) error {
			if pid <= 1 || pid == os.Getpid() {
				return syscall.EPERM
			}
			return syscall.Kill(pid, syscall.SIGTERM)
		},
		reopenCmd: func(args ...string) error {
			cmd := exec.Command("/usr/bin/open", args...)
			if err := cmd.Start(); err != nil {
				return err
			}
			go func() { _ = cmd.Wait() }()
			return nil
		},
		getUID:       os.Getuid,
		getPID:       os.Getpid,
		homeDir:      os.UserHomeDir,
		pollTimeout:  8 * time.Second,
		pollInterval: 250 * time.Millisecond,
	}
}

var execAppOps = defaultAppProcessOps()

// detectOpenAppSet runs `/bin/ps -axo comm=` (3s timeout) and returns lowercased
// top-level `.app` bundle names WITHOUT the `.app` suffix (matching Tab 6 m.appsRunning),
// automatically ignoring macOS app extensions (Contents/PlugIns/) and XPC services.
func detectOpenAppSet() map[string]bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := execAppOps.psComm(ctx)
	if err != nil {
		return nil
	}
	raw := providers.ParseRunningAppsPS(out)
	res := make(map[string]bool, len(raw))
	for name := range raw {
		key := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".app")
		if key != "" {
			res[key] = true
		}
	}
	return res
}

// isCaskAppRunning checks whether a cask's app is running against a detectOpenAppSet map.
// It checks appPath basename (without ".app"), then appName (without ".app"), and ONLY
// falls back to the cask token when both appName and appPath are empty.
func isCaskAppRunning(cask, appName, appPath string, running map[string]bool) bool {
	if len(running) == 0 {
		return false
	}
	normKey := func(s string) string {
		s = strings.TrimSpace(s)
		if s == "" {
			return ""
		}
		return strings.TrimSuffix(strings.ToLower(s), ".app")
	}
	if p := strings.TrimSpace(appPath); p != "" {
		base := filepath.Base(strings.TrimRight(p, "/"))
		if strings.HasSuffix(strings.ToLower(base), ".app") {
			if k := normKey(base); k != "" && running[k] {
				return true
			}
		}
	}
	if k := normKey(appName); k != "" && running[k] {
		return true
	}
	if strings.TrimSpace(appName) == "" && strings.TrimSpace(appPath) == "" {
		ck := strings.ToLower(strings.TrimSpace(cask))
		if ck != "" && (running[ck] || running[strings.ReplaceAll(ck, "-", " ")]) {
			return true
		}
	}
	return false
}

func isRealAppBundleDir(p string) bool {
	info, err := os.Lstat(p)
	return err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0
}

func canonicalRealAppBundleDir(p string) string {
	clean := filepath.Clean(p)
	if !isRealAppBundleDir(clean) {
		return ""
	}
	if realParent, err := filepath.EvalSymlinks(filepath.Dir(clean)); err == nil {
		clean = filepath.Join(realParent, filepath.Base(clean))
	}
	return clean
}

// resolveAppBundlePath returns a verified non-symlink `.app` directory path on disk
// with any parent directory symlinks (e.g. /var -> /private/var or symlinked ~/Applications)
// resolved so it always matches kernel `ps comm=` output.
func resolveAppBundlePath(appName, appPath string) string {
	if p := strings.TrimSpace(appPath); p != "" && !strings.ContainsRune(p, '\x00') {
		clean := filepath.Clean(p)
		if filepath.IsAbs(clean) && strings.HasSuffix(strings.ToLower(clean), ".app") && filepath.Base(clean) != ".app" {
			if resolved := canonicalRealAppBundleDir(clean); resolved != "" {
				return resolved
			}
		}
	}
	name := strings.TrimSpace(appName)
	if name == "" || strings.HasPrefix(name, "-") || strings.ContainsAny(name, "/\\\x00") || strings.Contains(name, "..") {
		return ""
	}
	bundle := name
	if !strings.HasSuffix(strings.ToLower(bundle), ".app") {
		bundle += ".app"
	}
	if strings.ToLower(bundle) == ".app" {
		return ""
	}
	var candidates []string
	if customDir := automate.ParseHomebrewCaskAppDir(os.Getenv("HOMEBREW_CASK_OPTS")); customDir != "" {
		candidates = append(candidates, filepath.Join(customDir, bundle))
	}
	candidates = append(candidates, filepath.Join("/Applications", bundle))
	if execAppOps.homeDir != nil {
		if home, err := execAppOps.homeDir(); err == nil && strings.TrimSpace(home) != "" {
			candidates = append(candidates, filepath.Join(home, "Applications", bundle))
		}
	}
	for _, c := range candidates {
		if resolved := canonicalRealAppBundleDir(c); resolved != "" {
			return resolved
		}
	}
	return ""
}

// resolveAdoptAppDir resolves an unmanaged app's canonical bundle path and returns an explicit
// `--appdir=<dir>` flag whenever the bundle lives outside Homebrew's effective default appdir
// (e.g. `~/Applications/Plex Media Server.app` or a depth-2 folder), preventing duplicate installs.
func resolveAdoptAppDir(appName, appPath string) (resolvedBundle, appDirFlag string) {
	resolvedBundle = resolveAppBundlePath(appName, appPath)
	if resolvedBundle == "" {
		return "", ""
	}
	dir := filepath.Dir(resolvedBundle)
	defDir := automate.ParseHomebrewCaskAppDir(os.Getenv("HOMEBREW_CASK_OPTS"))
	if defDir == "" {
		defDir = "/Applications"
	}
	if realDef, err := filepath.EvalSymlinks(defDir); err == nil && realDef != "" {
		defDir = filepath.Clean(realDef)
	} else {
		defDir = filepath.Clean(defDir)
	}
	if dir != defDir && filepath.IsAbs(dir) && !strings.ContainsRune(dir, '\x00') {
		return resolvedBundle, "--appdir=" + dir
	}
	return resolvedBundle, ""
}

func isAncestorApp(mainPIDs, allPIDs []int, ancestors map[int]bool) bool {
	for _, pid := range mainPIDs {
		if ancestors[pid] {
			return true
		}
	}
	for _, pid := range allPIDs {
		if ancestors[pid] {
			return true
		}
	}
	return false
}

// quitAppAndVerify cleanly asks a macOS app to quit using zero-TCC SIGTERM strictly to
// UID-owned main bundle executables under Contents/MacOS/ (never SIGKILL and never our
// own ancestor terminal/IDE), reading `/bin/ps -axo pid=,ppid=,uid=,comm=` in a single
// snapshot and polling every 250ms up to 8s until all bundle processes exit.
// Returns (didQuit, exited, reason): callers MUST refuse overwriting the bundle when !exited.
func quitAppAndVerify(appName, appPath string, out io.Writer) (didQuit bool, exited bool, reason string) {
	resolvedPath := resolveAppBundlePath(appName, appPath)
	if resolvedPath == "" && strings.TrimSpace(appName) == "" {
		return false, false, "still running after quit request — close it manually and retry"
	}
	readPS := func() ([]providers.PSProcess, error) {
		if execAppOps.psTable == nil {
			return nil, errors.New("process table unavailable")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		raw, err := execAppOps.psTable(ctx)
		if err != nil {
			return nil, err
		}
		return providers.ParsePSProcesses(raw), nil
	}
	procs, err := readPS()
	if err != nil {
		return false, false, "could not inspect running processes — close app manually and retry"
	}
	uid := execAppOps.getUID()
	mainPIDs := providers.FilterAppPIDs(procs, uid, resolvedPath, appName, true)
	allPIDs := providers.FilterAppPIDs(procs, uid, resolvedPath, appName, false)
	if len(mainPIDs) == 0 {
		if len(allPIDs) == 0 {
			// Guard Squirrel/self-updater alternate paths (e.g. ~/Library/Application Support/discord/app-X/Discord.app)
			// so a running instance outside /Applications is never falsely treated as closed.
			if resolvedPath != "" && strings.TrimSpace(appName) != "" && len(providers.FilterAppPIDs(procs, uid, "", appName, false)) > 0 {
				return false, false, "running from another path (e.g. self-updater) — close it manually and retry"
			}
			return false, true, ""
		}
		return false, false, "helper process still running — close app manually and retry"
	}

	selfPID := os.Getpid()
	if execAppOps.getPID != nil {
		selfPID = execAppOps.getPID()
	}
	ancestors := providers.AncestorPIDs(procs, selfPID)
	if isAncestorApp(mainPIDs, allPIDs, ancestors) {
		return false, false, "cannot quit current terminal/host app — close it from another terminal and retry"
	}

	if out != nil {
		safeApp := runner.CleanActivityLine(strings.TrimSpace(appName))
		if safeApp == "" && resolvedPath != "" {
			safeApp = runner.CleanActivityLine(strings.TrimSuffix(filepath.Base(resolvedPath), ".app"))
		}
		if safeApp != "" {
			_, _ = fmt.Fprintf(out, "==> Quitting %s cleanly…\n", safeApp)
		}
	}

	sentAny := false
	for _, pid := range mainPIDs {
		if pid <= 1 || ancestors[pid] {
			continue
		}
		if serr := execAppOps.signalTerm(pid); serr == nil || errors.Is(serr, syscall.ESRCH) {
			sentAny = true
		}
	}
	if !sentAny {
		if postProcs, perr := readPS(); perr == nil && len(providers.FilterAppPIDs(postProcs, uid, resolvedPath, appName, false)) == 0 {
			return false, true, ""
		}
		return false, false, "still running after quit request — close it manually and retry"
	}

	timeout := execAppOps.pollTimeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	interval := execAppOps.pollInterval
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	for {
		if postProcs, perr := readPS(); perr == nil {
			if len(providers.FilterAppPIDs(postProcs, uid, resolvedPath, appName, false)) == 0 {
				return true, true, ""
			}
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			return true, false, "still running after quit request — close it manually and retry"
		}
		sleep := interval
		if rem < sleep {
			sleep = rem
		}
		time.Sleep(sleep)
	}
}

// reopenAppDetached relaunches a macOS app in the background without blocking or
// allowing leading-`-` flag injection into `/usr/bin/open`.
func reopenAppDetached(appName, appPath string) {
	if resolved := resolveAppBundlePath(appName, appPath); resolved != "" {
		_ = execAppOps.reopenCmd("-g", "--", resolved)
		return
	}
	name := strings.TrimSpace(appName)
	if name == "" || strings.HasPrefix(name, "-") || strings.ContainsAny(name, "/\x00") {
		return
	}
	_ = execAppOps.reopenCmd("-g", "-a", name)
}

func exitCodeFromErr(err error) int {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 1
}

func isPreInstallBrewTag(tag string) bool {
	switch tag {
	case "disabled", "http 403", "github-403", "sha256!", "ghcr-timeout", "net":
		return true
	default:
		return false
	}
}

func sanitizeAdoptReason(s string) string {
	c := runner.CleanActivityLine(runner.RedactSecrets(s))
	if runes := []rune(c); len(runes) > 140 {
		c = string(runes[:140])
	}
	return c
}

type adoptCaskParams struct {
	brew            *providers.BrewEnv
	store           *state.Store
	execRunner      runner.Runner
	catalog         *providers.Brew7Catalog // optional test override; defaults to providers.LoadBrew7Catalog()
	target          ui.AdoptTarget
	forceAll        bool
	quitOpen        bool
	runningApps     map[string]bool
	neutralDir      string
	stdin           io.Reader
	out             io.Writer
	getBrewEnv      func() []string
	versionMismatch *bool
}

func adoptSingleCask(p adoptCaskParams) ui.AdoptOutcome {
	t := p.target
	out := p.out
	if out == nil {
		out = io.Discard
	}
	displayName := runner.CleanActivityLine(strings.TrimSpace(t.AppName))
	if displayName == "" {
		displayName = runner.CleanActivityLine(t.Cask)
	}
	// 1. Validate cask token BEFORE touching any running app.
	if !providers.IsValidBrewToken(t.Cask) {
		reason := sanitizeAdoptReason(fmt.Sprintf("invalid cask token %q", t.Cask))
		_, _ = fmt.Fprintf(out, "✘ %s failed: %s\n\n", displayName, reason)
		return ui.AdoptOutcome{Cask: t.Cask, AppName: t.AppName, Status: ui.AdoptStatusFailed, Reason: reason}
	}

	resolvedPath, appDirFlag := resolveAdoptAppDir(t.AppName, t.Path)

	// 1b. Refuse adopting/replacing when on-disk bundle filename or CFBundleIdentifier contradicts
	// the Homebrew cask metadata (prevents wrong-app overwrites like Telegram Desktop -> telegram
	// and duplicate .app installs on target:-renamed casks).
	cat := p.catalog
	if cat == nil {
		cat = providers.LoadBrew7Catalog()
	}
	if idErr := providers.ValidateAdoptCaskIdentity(cat, t.Cask, resolvedPath); idErr != nil {
		reason := sanitizeAdoptReason(idErr.Error())
		_, _ = fmt.Fprintf(out, "✘ %s refused: %s\n\n", displayName, reason)
		return ui.AdoptOutcome{Cask: t.Cask, AppName: t.AppName, Status: ui.AdoptStatusFailed, Reason: reason}
	}

	// 2-3. Detect running state and determine whether --force is required.
	open := isCaskAppRunning(t.Cask, t.AppName, t.Path, p.runningApps)
	wantForce := p.forceAll || t.Outdated

	// 4. Refuse overwriting a running app unless quitOpen is approved and verified.
	didQuit, exited := false, true
	ensureQuit := func(noQuitReason string) (ui.AdoptOutcome, bool) {
		if !p.quitOpen {
			_, _ = fmt.Fprintf(out, "! Skipping %s (%s) — %s\n\n", displayName, t.Cask, noQuitReason)
			return ui.AdoptOutcome{Cask: t.Cask, AppName: t.AppName, Status: ui.AdoptStatusSkippedOpen, Reason: noQuitReason}, false
		}
		var quitReason string
		didQuit, exited, quitReason = quitAppAndVerify(t.AppName, t.Path, out)
		if !exited {
			if quitReason == "" {
				quitReason = "still running after quit request — close it manually and retry"
			}
			_, _ = fmt.Fprintf(out, "! Skipping %s (%s) — %s\n\n", displayName, t.Cask, quitReason)
			return ui.AdoptOutcome{
				Cask:        t.Cask,
				AppName:     t.AppName,
				Status:      ui.AdoptStatusSkippedOpen,
				Reason:      quitReason,
				ManualClose: true,
			}, false
		}
		return ui.AdoptOutcome{}, true
	}

	if open && wantForce {
		if o, ok := ensureQuit("app is open — quit first or approve with quit+update"); !ok {
			return o
		}
	}

	reopenIfIntact := func() {
		postPath := resolveAppBundlePath(t.AppName, resolvedPath)
		if postPath == "" {
			postPath = resolveAppBundlePath(t.AppName, t.Path)
		}
		if didQuit && exited && postPath != "" {
			_, _ = fmt.Fprintf(out, "==> Reopening %s in background…\n", displayName)
			reopenAppDetached(t.AppName, postPath)
		}
	}

	runBrewCask := func(flag string) (string, error) {
		var env []string
		if p.getBrewEnv != nil {
			env = p.getBrewEnv()
		}
		args := []string{"install", "--cask"}
		if appDirFlag != "" {
			args = append(args, appDirFlag)
		}
		args = append(args, flag, "--", t.Cask)
		return runBrewCaptured(p.brew.Bin, p.neutralDir, env, p.stdin, out, args...)
	}

	// Capture pre-replace signing/Gatekeeper identity before any --force replace.
	var beforeSig automate.AppSigInfo
	sigCaptured := false
	captureBeforeSig := func() {
		if sigCaptured || p.execRunner == nil || resolvedPath == "" {
			return
		}
		beforeSig = automate.InspectAppSignature(context.Background(), p.execRunner, resolvedPath)
		sigCaptured = true
	}

	// 5. Invoke Homebrew Cask adopt/force install.
	flag, action := "--adopt", "linking into Homebrew"
	usedForce := false
	if wantForce {
		flag, action = "--force", "updating & managing via Homebrew"
		usedForce = true
		captureBeforeSig()
	}
	_, _ = fmt.Fprintf(out, "==> %s (%s) — %s\n", displayName, t.Cask, action)
	outStr, err := runBrewCask(flag)

	// 6. Smart version-mismatch retry on closed app (or verified quit when approved);
	// never retry disabled casks with --force.
	if err != nil && flag == "--adopt" && !providers.IsBrewDisabledError(outStr) && strings.Contains(outStr, "bundle short version") {
		if p.versionMismatch != nil {
			*p.versionMismatch = true
		}
		// Re-check live running state so an app launched during --adopt isn't overwritten live by --force.
		if !open {
			liveOpen := detectOpenAppSet()
			open = isCaskAppRunning(t.Cask, t.AppName, resolvedPath, liveOpen)
		}
		if open {
			if o, ok := ensureQuit("older version installed while open — quit & update to adopt"); !ok {
				return o
			}
		}
		usedForce = true
		captureBeforeSig()
		_, _ = fmt.Fprintf(out, "↻ Version mismatch detected on %s — upgrading to latest via --force…\n", displayName)
		outStr, err = runBrewCask("--force")
	}

	// 7. Error path: redact BEFORE truncating; safely reopen only on pre-install errors.
	if err != nil {
		triage, reason := brewCapturedErr(t.Cask, "cask", outStr, err)
		if isPreInstallBrewTag(triage.Tag) {
			reopenIfIntact()
		}
		if triage.Tag == "disabled" {
			_, _ = fmt.Fprintf(out, "✘ %s disabled: %s\n\n", displayName, reason)
			return ui.AdoptOutcome{Cask: t.Cask, AppName: t.AppName, Status: ui.AdoptStatusDisabled, Reason: reason}
		}
		_, _ = fmt.Fprintf(out, "✘ %s failed: %s\n\n", displayName, reason)
		return ui.AdoptOutcome{Cask: t.Cask, AppName: t.AppName, Status: ui.AdoptStatusFailed, Reason: reason}
	}

	// 8. Success path: refresh LaunchServices, verify signature/Gatekeeper on --force replace,
	// invalidate cached plan, and reopen if we quit it.
	postPath := resolveAppBundlePath(t.AppName, resolvedPath)
	if postPath == "" {
		postPath = resolveAppBundlePath(t.AppName, t.Path)
	}
	if usedForce && postPath != "" && p.execRunner != nil {
		vctx, vcancel := context.WithTimeout(context.Background(), 35*time.Second)
		automate.RefreshLaunchServices(vctx, p.execRunner, postPath)
		v := automate.VerifyCaskWithIdentity(vctx, p.execRunner, postPath, beforeSig)
		vcancel()
		if v.HardFailure {
			reason := sanitizeAdoptReason(v.FailureReason)
			_, _ = fmt.Fprintf(out, "✘ %s failed post-adopt verification: %s\n\n", displayName, reason)
			return ui.AdoptOutcome{Cask: t.Cask, AppName: t.AppName, Status: ui.AdoptStatusFailed, Reason: reason}
		}
		for _, w := range v.Warnings {
			_, _ = fmt.Fprintf(out, "  ! %s\n", w)
		}
	}
	if p.store != nil {
		_ = p.store.InvalidatePlan()
	}
	if didQuit && exited && postPath != "" {
		_, _ = fmt.Fprintf(out, "==> Reopening %s in background…\n", displayName)
		reopenAppDetached(t.AppName, postPath)
	}
	_, _ = fmt.Fprintf(out, "✔ %s approved into Homebrew Cask (future macup runs will auto-update it)\n", displayName)
	if usedForce {
		_, _ = fmt.Fprintln(out, "  Note: first launch may ask macOS Gatekeeper to confirm; future Homebrew upgrades inherit approval.")
	}
	_, _ = fmt.Fprintln(out)
	return ui.AdoptOutcome{Cask: t.Cask, AppName: t.AppName, Status: ui.AdoptStatusAdopted}
}

type adoptSession struct {
	neutralDir  string
	getBrewEnv  func() []string
	releaseLock func()
	cleanup     func()
}

func openAdoptSession(cfg *config.Config, store *state.Store, execRunner *runner.ExecRunner, sudoMgr *runner.SudoManager, out io.Writer) (*adoptSession, error) {
	releaseLock, err := acquireExecLock(store)
	if err != nil {
		return nil, err
	}
	neutralDir, cleanupDir := runner.PrepareNeutralWorkDir(stateDirOf(cfg))
	var brewEnv []string
	var envOnce sync.Once
	return &adoptSession{
		neutralDir:  neutralDir,
		releaseLock: releaseLock,
		cleanup: func() {
			cleanupDir()
			releaseLock()
		},
		getBrewEnv: func() []string {
			envOnce.Do(func() {
				brewEnv = buildBrewActionEnv(cfg, execRunner, sudoMgr, out)
			})
			return brewEnv
		},
	}, nil
}

type batchAdoptExecCmd struct {
	execStreams
	cfg        *config.Config
	store      *state.Store
	execRunner *runner.ExecRunner
	brew       *providers.BrewEnv
	sudoMgr    *runner.SudoManager
	targets    []ui.AdoptTarget
	forceAll   bool
	quitOpen   bool
	res        *ui.BatchAdoptExecResult
}

func (b *batchAdoptExecCmd) Run() error {
	if b.res == nil {
		b.res = &ui.BatchAdoptExecResult{}
	}
	defer func() { b.res.RunningApps = detectOpenAppSet() }()

	out := b.outWriter()
	if b.brew == nil {
		b.res.Err = errors.New("Homebrew not found")
		return b.res.Err
	}
	sess, err := openAdoptSession(b.cfg, b.store, b.execRunner, b.sudoMgr, out)
	if err != nil {
		b.res.Err = err
		return nil
	}
	defer sess.cleanup()

	modeLbl := "smart update + adopt"
	if b.forceAll {
		modeLbl = "force update + adopt all"
	} else if b.quitOpen {
		modeLbl = "quit + update + adopt"
	}
	_, _ = fmt.Fprintf(out, "\n==> Approving %d apps into Homebrew Cask (%s)…\n    Once approved, future 'macup' runs will automatically update them.\n\n", len(b.targets), modeLbl)

	for _, t := range b.targets {
		// Refresh running apps per cask (~5ms) to avoid mid-batch TOCTOU if user opens an app.
		runningApps := detectOpenAppSet()
		outcome := adoptSingleCask(adoptCaskParams{
			brew:        b.brew,
			store:       b.store,
			execRunner:  b.execRunner,
			target:      t,
			forceAll:    b.forceAll,
			quitOpen:    b.quitOpen,
			runningApps: runningApps,
			neutralDir:  sess.neutralDir,
			stdin:       b.stdin,
			out:         out,
			getBrewEnv:  sess.getBrewEnv,
		})
		b.res.Outcomes = append(b.res.Outcomes, outcome)
		if outcome.Status == ui.AdoptStatusAdopted {
			b.res.Adopted = append(b.res.Adopted, t.Cask)
		} else {
			b.res.Failed = append(b.res.Failed, t.Cask)
		}
	}
	sess.releaseLock()
	if len(b.res.Failed) > 0 {
		b.waitEnter(out, fmt.Sprintf("Finished (%d approved, %d skipped/failed). Press Enter to return to macup report…", len(b.res.Adopted), len(b.res.Failed)))
	}
	return nil
}

type adoptExecCmd struct {
	execStreams
	cfg        *config.Config
	store      *state.Store
	execRunner *runner.ExecRunner
	brew       *providers.BrewEnv
	sudoMgr    *runner.SudoManager
	appName    string
	cask       string
	appPath    string
	force      bool
	quitOpen   bool
	res        *ui.AdoptExecResult
}

func (a *adoptExecCmd) Run() error {
	if a.res == nil {
		a.res = &ui.AdoptExecResult{AppName: a.appName, Cask: a.cask}
	}
	defer func() { a.res.RunningApps = detectOpenAppSet() }()

	out := a.outWriter()
	if a.brew == nil {
		a.res.Err = errors.New("Homebrew not found")
		a.res.Outcome = ui.AdoptOutcome{Cask: a.cask, AppName: a.appName, Status: ui.AdoptStatusFailed, Reason: "Homebrew not found"}
		return a.res.Err
	}
	sess, err := openAdoptSession(a.cfg, a.store, a.execRunner, a.sudoMgr, out)
	if err != nil {
		a.res.Err = err
		a.res.Outcome = ui.AdoptOutcome{Cask: a.cask, AppName: a.appName, Status: ui.AdoptStatusFailed, Reason: sanitizeAdoptReason(err.Error())}
		return nil
	}
	defer sess.cleanup()

	runningApps := detectOpenAppSet()
	var versionMismatch bool
	outcome := adoptSingleCask(adoptCaskParams{
		brew:            a.brew,
		store:           a.store,
		execRunner:      a.execRunner,
		target:          ui.AdoptTarget{AppName: a.appName, Cask: a.cask, Path: a.appPath},
		forceAll:        a.force,
		quitOpen:        a.quitOpen,
		runningApps:     runningApps,
		neutralDir:      sess.neutralDir,
		stdin:           a.stdin,
		out:             out,
		getBrewEnv:      sess.getBrewEnv,
		versionMismatch: &versionMismatch,
	})
	a.res.Outcome = outcome
	a.res.VersionMismatch = versionMismatch
	sess.releaseLock()
	if outcome.Status != ui.AdoptStatusAdopted {
		reason := outcome.Reason
		if reason == "" {
			reason = outcome.Status
		}
		a.res.Err = errors.New(reason)
		a.waitEnter(out, fmt.Sprintf("\nPress Enter to return to macup report… (%s)", reason))
	}
	return nil
}
