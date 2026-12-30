package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

const (
	wOKAccessMask    = 0x2
	sudoCloseTimeout = 2 * time.Second
)

// errBrewSudoReset is returned fail-closed when sudoers timestamp caching is disabled.
var errBrewSudoReset = errors.New("sudo timestamp caching is disabled (brew_sudo_reset); run this command directly in your shell")

// needsSudoForTask reports whether req requires administrator credentials before
// executing any mutating work (strictly before QuitAndVerify, BackupCaskCoW, or item 1).
func needsSudoForTask(req ui.TaskRequest, cat *providers.Brew7Catalog, brew *providers.BrewEnv) bool {
	switch req.Kind {
	case ui.TaskUnpin, ui.TaskRollback:
		return false

	case ui.TaskUpgrade:
		for _, t := range req.CachedTargets {
			if strings.EqualFold(strings.TrimSpace(t.Kind), "formula") {
				continue
			}
			if caskNeedsSudo(t.Name, "", cat, brew) {
				return true
			}
		}
		return false

	case ui.TaskAdopt:
		for _, t := range req.Targets {
			if caskNeedsSudo(t.Cask, t.Path, cat, brew) {
				return true
			}
		}
		return false

	case ui.TaskMigrate:
		kind := strings.ToLower(strings.TrimSpace(req.PkgKind))
		if kind == "" || kind == "formula" {
			return false
		}
		return caskNeedsSudo(req.OldPkg, "", cat, brew) || caskNeedsSudo(req.Replacement, "", cat, brew)

	default:
		return false
	}
}

func caskNeedsSudo(token, appPath string, cat *providers.Brew7Catalog, brew *providers.BrewEnv) bool {
	tok := strings.TrimSpace(token)
	if tok == "" {
		return false
	}
	lookupCat := cat
	if lookupCat == nil {
		lookupCat = providers.LoadBrew7Catalog()
	}
	meta, ok := lookupTaskCaskMeta(lookupCat, tok)
	if !ok {
		// Unknown third-party or uncached cask may invoke a .pkg installer.
		return true
	}
	if meta.NeedsSudo || !meta.PureAppSafe {
		return true
	}
	targetDir := resolveTaskCaskAppDir(appPath)
	return !isDirWritableByUser(targetDir)
}

func lookupTaskCaskMeta(cat *providers.Brew7Catalog, token string) (providers.Brew7CaskMeta, bool) {
	if cat == nil || len(cat.Casks) == 0 {
		return providers.Brew7CaskMeta{}, false
	}
	if meta, ok := cat.Casks[token]; ok {
		return meta, true
	}
	short := token
	if idx := strings.LastIndex(token, "/"); idx >= 0 && idx+1 < len(token) {
		short = token[idx+1:]
	}
	if meta, ok := cat.Casks[short]; ok {
		return meta, true
	}
	for k, meta := range cat.Casks {
		if strings.EqualFold(k, token) || strings.EqualFold(k, short) {
			return meta, true
		}
	}
	return providers.Brew7CaskMeta{}, false
}

func resolveTaskCaskAppDir(appPath string) string {
	if p := strings.TrimSpace(appPath); p != "" {
		return filepath.Dir(p)
	}
	if d := automate.ParseHomebrewCaskAppDir(os.Getenv("HOMEBREW_CASK_OPTS")); d != "" {
		return d
	}
	return "/Applications"
}

func isDirWritableByUser(dir string) bool {
	cur := filepath.Clean(strings.TrimSpace(dir))
	if cur == "" || cur == "." {
		return false
	}
	for {
		info, err := os.Stat(cur)
		if err == nil {
			if !info.IsDir() {
				return false
			}
			return syscall.Access(cur, wOKAccessMask) == nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

// runUpfrontTaskAuth authenticates sudo upfront using a single open-pipe
// `sudo -S -p` process (`StartInTUIAuth`). When a cached ticket is already warm
// (`ValidCtx`), it starts keepalive immediately without dropping macup.lock.
// Otherwise it releases macup.lock ONLY while prompting, zeroes password bytes
// immediately in defer, and re-acquires macup.lock before returning.
func runUpfrontTaskAuth(
	ctx context.Context,
	sudoMgr *runner.SudoManager,
	lock *lockHolder,
	store *state.Store,
	reason string,
	emit func(ui.TaskEvent),
	authCh <-chan ui.AuthResponse,
) error {
	if sudoMgr == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if sudoMgr.BrewSudoReset() {
		return errBrewSudoReset
	}

	// Tier 1 fast path: cached ticket already warm; keep macup.lock held.
	if sudoMgr.ValidCtx(ctx) {
		sudoMgr.StartKeepalive(ctx)
		return nil
	}

	// Release macup.lock ONLY during upfront authentication, strictly before any mutation.
	if lock != nil {
		lock.releaseActive()
	}

	if emit != nil && sudoMgr.IsLocalTouchIDReady() {
		emit(ui.TaskEvent{
			Phase:      ui.PhaseAuth,
			StatusLine: "Waiting for Touch ID...",
			NeedAuth: &ui.AuthPromptReq{
				Mode:   ui.AuthTouchID,
				Reason: reason,
			},
		})
	}

	sess, err := sudoMgr.StartInTUIAuth(ctx)
	if err != nil {
		return fmt.Errorf("start administrator auth: %w", err)
	}
	defer sess.Close()

	waitSessionExit := func() {
		sess.Close()
		select {
		case <-sess.Done:
		case <-time.After(sudoCloseTimeout):
		}
	}

	prompts := sess.Prompts
	waitingForPW := false
	for {
		select {
		case <-ctx.Done():
			waitSessionExit()
			return ctx.Err()

		case attempt, ok := <-prompts:
			if !ok {
				prompts = nil
				continue
			}
			waitingForPW = true
			errText := ""
			if attempt > 1 {
				errText = fmt.Sprintf("Incorrect password (attempt %d of 3)", attempt)
			}
			if emit != nil {
				emit(ui.TaskEvent{
					Phase:      ui.PhaseAuth,
					StatusLine: "Enter administrator password",
					NeedAuth: &ui.AuthPromptReq{
						Mode:      ui.AuthPassword,
						Reason:    reason,
						Attempt:   attempt,
						ErrorText: errText,
					},
				})
			}

		case resp, ok := <-authCh:
			if !ok || resp.Cancelled {
				clear(resp.Password)
				waitSessionExit()
				return context.Canceled
			}
			if !waitingForPW {
				clear(resp.Password)
				continue
			}
			waitingForPW = false
			if emit != nil {
				emit(ui.TaskEvent{
					Phase:      ui.PhaseAuth,
					StatusLine: "Verifying credentials...",
					NeedAuth: &ui.AuthPromptReq{
						Mode:   ui.AuthVerifying,
						Reason: reason,
					},
				})
			}
			subErr := func(pw []byte) error {
				defer clear(pw)
				return sess.Submit(pw)
			}(resp.Password)
			if subErr != nil {
				waitSessionExit()
				return fmt.Errorf("submit administrator password: %w", subErr)
			}

		case doneErr := <-sess.Done:
			if doneErr != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return errors.New("Administrator authentication failed (incorrect password or cancelled)")
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if lock != nil && store != nil {
				if err := lock.acquire(store); err != nil {
					return err
				}
			}
			sudoMgr.StartKeepalive(ctx)
			return nil
		}
	}
}

func failClosedInTUIAuth(context.Context, string) bool { return false }

func runLiveInTUIAuth(ctx context.Context, tuiClosed <-chan struct{}, sudoMgr *runner.SudoManager, reason string, authEvents chan<- ui.LiveAuthEvent, authRespCh <-chan ui.AuthResponse) bool {
	if sudoMgr == nil || sudoMgr.BrewSudoReset() {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if sudoMgr.ValidCtx(ctx) {
		sudoMgr.StartKeepalive(ctx)
		return true
	}
	if ctx.Err() != nil {
		return false
	}
	select {
	case <-tuiClosed:
		return false
	default:
	}

	// Drain any stale responses before starting and zero any late password bytes on return.
	drainAuthRespCh(authRespCh)
	defer drainAuthRespCh(authRespCh)

	sess, err := sudoMgr.StartInTUIAuth(ctx)
	if err != nil {
		return false
	}
	defer sess.Close()

	waitSessionExit := func() {
		sess.Close()
		select {
		case <-sess.Done:
		case <-tuiClosed:
		case <-time.After(sudoCloseTimeout):
		}
	}

	emitPrompt := func(p *ui.AuthPromptReq) {
		select {
		case authEvents <- ui.LiveAuthEvent{Prompt: p}:
		case <-tuiClosed:
		case <-ctx.Done():
		}
	}
	// Never select on <-ctx.Done() when dismissing: a mid-run stepCtx timeout must
	// still deliver the nil-Prompt dismissal to phaseLive instead of stranding the modal.
	defer func() {
		select {
		case authEvents <- ui.LiveAuthEvent{Prompt: nil}:
		case <-tuiClosed:
		}
	}()

	if sudoMgr.IsLocalTouchIDReady() {
		emitPrompt(&ui.AuthPromptReq{
			Mode:      ui.AuthTouchID,
			Reason:    reason,
			PhaseLive: true,
		})
	}

	promptsCh := sess.Prompts
	waitingForPW := false
	for {
		select {
		case <-ctx.Done():
			waitSessionExit()
			return false
		case <-tuiClosed:
			waitSessionExit()
			return false
		case attempt, ok := <-promptsCh:
			if !ok {
				promptsCh = nil
				continue
			}
			waitingForPW = true
			errTxt := ""
			if attempt > 1 {
				errTxt = fmt.Sprintf("Incorrect password — try again (attempt %d of 3)", attempt)
			}
			emitPrompt(&ui.AuthPromptReq{
				Mode:      ui.AuthPassword,
				Reason:    reason,
				Attempt:   attempt,
				ErrorText: errTxt,
				PhaseLive: true,
			})
		case resp, ok := <-authRespCh:
			if !ok || resp.Cancelled {
				clear(resp.Password)
				waitSessionExit()
				return false
			}
			if !waitingForPW {
				clear(resp.Password)
				continue
			}
			waitingForPW = false
			emitPrompt(&ui.AuthPromptReq{
				Mode:      ui.AuthVerifying,
				Reason:    reason,
				PhaseLive: true,
			})
			subErr := func(pw []byte) error {
				defer clear(pw)
				return sess.Submit(pw)
			}(resp.Password)
			if subErr != nil {
				waitSessionExit()
				return false
			}
		case doneErr := <-sess.Done:
			if doneErr == nil {
				sudoMgr.StartKeepalive(ctx)
				return true
			}
			return false
		}
	}
}

func isClosed(ch <-chan struct{}) bool {
	if ch == nil {
		return false
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func drainAuthRespCh(ch <-chan ui.AuthResponse) {
	for {
		select {
		case resp := <-ch:
			clear(resp.Password)
		default:
			return
		}
	}
}

func deriveBoundTaskContext(hostCtx, callCtx context.Context) (context.Context, context.CancelFunc) {
	if callCtx == nil {
		callCtx = context.Background()
	}
	if hostCtx == nil {
		return context.WithCancel(callCtx)
	}
	taskCtx, cancel := context.WithCancel(callCtx)
	stop := context.AfterFunc(hostCtx, cancel)
	return taskCtx, func() {
		stop()
		cancel()
	}
}

func bindHandleCleanup(handle *ui.TaskHandle, cancel context.CancelFunc) *ui.TaskHandle {
	if handle == nil {
		cancel()
		return nil
	}
	origCancel := handle.Cancel
	handle.Cancel = func() {
		cancel()
		if origCancel != nil {
			origCancel()
		}
	}
	if handle.Done != nil {
		go func() {
			<-handle.Done
			cancel()
		}()
	}
	return handle
}

func wrapTaskStarterWithHostCtx(
	hostCtx context.Context,
	fn func(context.Context, ui.TaskRequest) (*ui.TaskHandle, error),
) func(context.Context, ui.TaskRequest) (*ui.TaskHandle, error) {
	if fn == nil || hostCtx == nil {
		return fn
	}
	return func(callCtx context.Context, req ui.TaskRequest) (*ui.TaskHandle, error) {
		boundCtx, cancel := deriveBoundTaskContext(hostCtx, callCtx)
		handle, err := fn(boundCtx, req)
		if err != nil {
			cancel()
			return nil, err
		}
		return bindHandleCleanup(handle, cancel), nil
	}
}

func wrapFlushStarterWithHostCtx(
	hostCtx context.Context,
	fn func(context.Context, []ui.CachedUpgradeTarget) (*ui.TaskHandle, error),
) func(context.Context, []ui.CachedUpgradeTarget) (*ui.TaskHandle, error) {
	if fn == nil || hostCtx == nil {
		return fn
	}
	return func(callCtx context.Context, targets []ui.CachedUpgradeTarget) (*ui.TaskHandle, error) {
		boundCtx, cancel := deriveBoundTaskContext(hostCtx, callCtx)
		handle, err := fn(boundCtx, targets)
		if err != nil {
			cancel()
			return nil, err
		}
		return bindHandleCleanup(handle, cancel), nil
	}
}
