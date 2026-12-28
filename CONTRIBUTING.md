# Contributing to macup

Contributions, bug reports, and provider improvements are welcome.

## Development Setup

Requirements: **macOS** and **Go 1.26+**.

```zsh
git clone https://github.com/HMarzban/macup.git
cd macup
make fmt-check
make loc-check
make vet
make test
make build
```

## Release checks on a test Mac

Use a disposable macOS account with its own test packages. Keep a copy of the previous release's configuration and state for comparison. Record the build, macOS version, architecture, times and observed results.

1. Build on the latest Go 1.26 patch. Run the checks in [AGENTS.md](AGENTS.md), including the race suite with loopback networking and the vulnerability scan with an online database.
2. Start from a previous-release configuration that includes a snooze, a quarantine and a disabled notification preference. Confirm `macup init --quick` leaves them intact. Compare `macup status --json`, `macup plan` and the report before and after a full check.
3. In a logged-in desktop session, launch `macup menubar`. Exercise refresh, plan, check, report, Autopilot, rollback history and quit. Confirm each Terminal action opens only the selected command. Use `macup notify --test` to verify delivery and the click destination.
4. Observe the test schedule for 48–72 hours. Include sleep and wake, an offline interval, a restricted prefetch window and a disabled schedule. Check history for duplicate work, lost snoozes, unexpected installs or repeated notifications. Remove the test schedule when finished.
5. On disposable packages only, interrupt an upgrade and retry an offline restore. Check both the installed version and Homebrew records. Confirm that cleanup leaves failed recovery data available.
6. Compare a representative full check and an idle scheduled run with the previous release on the same machine. Record elapsed time, peak memory, CPU use and disk space retained by backups.
7. Push a temporary pull-request branch (for example, `git push origin main:ci-release-check`) to verify Go `1.26.x` CI and inspect the hosted CodeQL extraction log for Go type errors without triggering GitHub Pages (which deploys on pushes to `main`). Confirm the macOS packages were analyzed before pushing `main` and tagging the release.

The accelerated schedule test covers state transitions. Real scheduling, application launch and notification delivery require the desktop checks above.

### Repeatable packaging

Use the Go and GoReleaser versions pinned in the release workflow. In a disposable checkout, generate the three completion files as the workflow does. Run `goreleaser release --snapshot --skip=publish --parallelism 1` twice in separate clean output directories and compare the archive hashes. Serial builds keep the universal binary's architecture order stable. The archive uses the commit time for the binary, documentation and completions. Compare the same revision, build settings and toolchain on both runs.

## Guidelines

See [AGENTS.md](AGENTS.md) for the complete architecture map, non-negotiable engineering invariants, and Section 6 recurring review lenses, [CONTEXT.md](CONTEXT.md) for the canonical domain glossary, and [SECURITY.md](SECURITY.md) for our OWASP hardening, TCC-free guard, rollback, and redaction policy.

- **Keep it universal:** Never hardcode personal paths, project names, or machine-specific defaults. Optional ecosystems must use zero-fork auto-detection via `Detect` so Macs without them stay clutter-free.
- **Preserve the 9-package acyclic DAG:** Keep `internal/` flat (1 level, 9 packages). `internal/triage` must remain 100% pure zero-I/O importing only `internal/state` + stdlib; `internal/ui` must have zero `providers`, `runner`, or `automate` imports. Route Homebrew mutations through `automate.TxManager`, outdated classification through `providers.ClassifyBrewOutdated`, cached external feeds through `runner.FeedClient`, and Tab 3 actions/modals through `PlanAttentionActions` and `activeOverlay`.
- **Preserve output & UX contracts:** `--plain` output must remain pure 7-bit ASCII (zero ANSI escapes, zero non-ASCII bytes), `--json` / `--md` outputs must remain valid and escaped, Nerd Font glyphs must be universal v2+v3 1-cell (`lipgloss.Width == 1`), and TUI footers must remain smart & context-aware (showing only keys valid for the active view & focused row).
- **Respect file hygiene, formatting & test isolation:** Keep every `.go` file (including `*_test.go`) `gofmt`-clean and strictly `< 1,000` LOC (enforced by `make loc-check`), avoid unnecessary `go.mod` dependencies, default new steps to fail-closed `Step.Autonomy`, and isolate all test config/state paths inside `t.TempDir()` so tests never mutate real `~/.config/macup` or `~/.local/share/macup`.
- **Preserve security invariants:** Use pinned absolute SIP paths for macOS system binaries, pass `--` before untrusted CLI/AppleScript operands (except `lsregister`, which rejects `--`), use positional args (`"$1"`) instead of string interpolation in `bash -c`, route external HTTP feeds/webhooks through `state.ValidateExternalURL`/`IsPublicIP` and `runner.FeedClient`/`NewProxyAwareHTTPClient` (`internal/runner/httpcache.go`, `internal/runner/tls.go`), persist local files `0600`/`0700` via Go 1.26 `os.Root` (`internal/state/safefile.go`: `O_NOFOLLOW|O_NONBLOCK`, `IsRegular`, fail-closed `WithLockFile`), guard macOS bundle lookups with case-insensitive `automate.IsTCCProtectedPath`, and add regression tests whenever touching `sudo`, `launchd`, parsers, redaction, rollback, or terminal sanitization.
- **Keep commits focused:** One logical change per PR, with clear verification notes (`make fmt-check && make loc-check && make vet && make test`).

## Key Package Layout

- `cmd/macup/`: Thin CLI & TUI host adapters — `main.go`, `cli.go`, `init.go`, `plan.go`, `menubar.go`, `menubar.js`, `fleet.go`, `exec_actions.go`, `exec_actions_adopt.go`, `task_auth.go`, `task_runner.go`, `tui_host.go`, `daemon.go`, `autopilot.go`, `rollback.go`, `doctor.go`, `status.go`, `settings.go`, `commands_apps.go`, `commands_info.go`, `notify_open.go`, `help.go` (+ `preflight_test.go`, `cli_providers_test.go`, `ecosystems_catalog_test.go`, `cask_reliability_test.go`, `pin_safety_test.go`, `menubar_test.go`, `fleet_test.go`, `integrations_test.go`, `upgrade_compat_test.go`, `v61_test.go`, `v63_test.go`, `v631_cli_test.go`, `v631_runtime_test.go`, `v64_task_test.go`, `v64_host_test.go`, `v64_polish_test.go`)
- `internal/config/`: TOML config loader, defaults, env overrides, section-aware atomic TOML writers, and `[team]` policy (`config.go`, `team.go`, `toml_edit.go` + `config_test.go`, `team_test.go`)
- `internal/state/`: Go 1.26 `os.Root` safe I/O (`safefile.go`), strict URL/IP validation (`security.go`), Brew token & ISO date validators (`token.go`), pure transient/network error classifier (`neterr.go`), `store.go`, `types.go`, `pending.go`, `snapshot.go`, `rules.go`, `daemon_state.go`, `releasenotes.go`, `risk.go`, `semver.go` (+ `safefile_test.go`, `url_test.go`, `token_test.go`, `neterr_test.go`, `operational_test.go`)
- `internal/triage/`: Pure zero-I/O 7-bit-ASCII triage & projection engine (`triage.go`, `from_run.go`, `pending.go`, `recommend.go`, `triage_test.go`, `pending_compat_test.go`, `recommend_test.go`) — imports ONLY `internal/state` + stdlib
- `internal/plist/`: Pure-Go binary (`bplist00`) + XML plist parser with recursion/DAG caps (+ `fuzz_test.go`)
- `internal/runner/`: Subprocess runner (`runner.go`: buffered 4096-line `OnLine` past `WaitDelay`, SIMD `bytes.IndexByte` `scanCRorLF`), `FeedClient` HTTP+ETag cache (`httpcache.go`), `netroute.go`, corporate CA + proxy-aware SSRF client (`tls.go`), `redact.go`, `hooks.go`, `sudo.go` (+ `exec_test.go`, `runner_streams_test.go`, `httpcache_test.go`, `security_test.go`, `tls_test.go`, `netroute_test.go`, `sudo_in_tui_test.go`)
- `internal/engine/`: `dag.go`, `shared_state.go`, `step_context.go`, `schedule.go`, `retry.go`, `network_gate.go` (+ `wait_formulae_test.go`, `step_context_test.go`, `retry_test.go`, `network_gate_test.go`)
- `internal/automate/`: Unified macOS app/process substrate (`macapp.go`, `process.go`), 5-method `TxManager` (`tx.go`, `tx_cask.go`, `tx_adopt_migrate.go`, `brew_errors.go`), `RunTick` daemon coordinator (`coordinator.go`, `daemon.go`), unified `pending.json` sync (`pending_sync.go`), `context.go`, `proxy.go`, `launchd.go`, `policy.go`, `rollback.go`, `rollback_formula.go`, `verify.go`, `notify.go` (+ `macapp_test.go`, `process_test.go`, `tx_test.go`, `tx_fault_test.go`, `coordinator_test.go`, `rollback_test.go`, `launchd_test.go`, `proxy_test.go`, `v631_test.go`)
- `internal/providers/`:
  - Core, Brew & Security: `registry.go`, `brew.go`, `brew_cli_tools.go`, `brew_classify.go` (shared `--explain`/`prefetch`/`brew-upgrade` classifier), `brew_upgrade.go`, `brew_upgrade_casks.go`, `brew_fetch.go`, `brew_catalog.go`, `brew_cask_identity.go`, `brew_vulns.go`, `sofa.go`, `htmltext.go`, `releasenotes.go`, `releasenotes_atom.go`, `prefetch.go`, `fast_versions.go`, `toolchains.go`, `toolchains_go.go`, `shell_editors.go`, `system.go`, `containers.go`, `apps.go`, `housekeeping.go`, `final.go`, `hygiene.go` (uses `automate` Brew error helpers directly)
  - Auto-detected ecosystems: `ecosystems_detect.go`, `ecosystems_helpers.go`, `ecosystems.go`, `ecosystems_node.go`, `ecosystems_python.go`, `ecosystems_jvm.go`, `ecosystems_ruby.go`, `ecosystems_systems_langs.go`, `ecosystems_devops.go`
  - Tests: `autonomy_matrix_test.go`, `brew_classify_test.go`, `brew_fetch_retry_test.go`, `brew_fetch_tui_test.go`, `cask_reliability_test.go`, `releasenotes_test.go`, `sofa_test.go`, `ecosystems_*_test.go`
- `internal/ui/`: `tui.go`, `tui_views.go`, `tui_relaunch.go`, `overlay_compose.go`, `action_modals.go`, `task_modal.go`, `task_modal_render.go`, `overlay_providers.go`, `icons.go`, `icons_steps.go`, `attention_plan.go`, `report_overlay.go`, `report_actions.go`, `report_attention_view.go`, `report_apps.go`, `report_history.go`, `report_notes_modal.go`, `report_rules.go`, `report_security.go`, `report_tui.go`, `report_views.go`, `report_keys.go`, `report_mouse.go`, `report_chrome.go` (+ `overlay_compose_test.go`, `action_modals_test.go`, `task_modal_test.go`, `v64_ux_test.go`, `polish_*_test.go`, `attention_plan_test.go`, `report_overlay_test.go`, `sanitize_test.go`, `network_resilience_test.go`, `v5_test.go`, `v61_test.go`, `v63_test.go`, `fuzz_test.go`)

## Adding an Auto-Detected Provider

1. Add a step constructor in the matching domain file under `internal/providers/` (`ecosystems_node.go`, `ecosystems_python.go`, `ecosystems_jvm.go`, `ecosystems_ruby.go`, `ecosystems_systems_langs.go`, `ecosystems_devops.go`, or `ecosystems.go`) with a strictly **zero-fork**, side-effect-free `Detect(ctx, r, cfg) bool` function using helpers in `internal/providers/ecosystems_detect.go` (never spawn subprocesses inside `Detect`).
2. Register it in the domain slice called by `BuildStepsForMode` in `internal/providers/registry.go`, set an explicit `Step.Autonomy` tier (default fail-closed `AutonomyInteractiveOnly`), and wire `WaitForFormulae` / `DependsOn` if it shares binaries with Homebrew or `mise`.
3. Support `sc.DryRun`, record structured `sc.AddChange(...)` / `sc.AddCurrent(...)` (and `sc.AddPendingUpdates(...)` for dry-run checks), use `sc.RunCmdSmart(...)` for network-backed upgrades, use `sc.Feeds` for any cached HTTPS metadata fetches, and add a cold-start prior plus 1-cell Nerd/Unicode icon mapping (`internal/ui/icons_steps.go`).
4. Add unit tests for detection, execution, and output parsing in `internal/providers/`.
