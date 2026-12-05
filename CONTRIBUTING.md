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

## Guidelines

See [AGENTS.md](AGENTS.md) for the complete architecture map, non-negotiable engineering invariants, and Section 6 recurring review lenses, and [SECURITY.md](SECURITY.md) for our OWASP hardening, TCC-free guard, rollback, and redaction policy.

- **Keep it universal:** Never hardcode personal paths, project names, or machine-specific defaults. Optional ecosystems must use zero-fork auto-detection via `Detect` so Macs without them stay clutter-free.
- **Preserve output & UX contracts:** `--plain` output must remain pure 7-bit ASCII (zero ANSI escapes, zero non-ASCII bytes), `--json` / `--md` outputs must remain valid and escaped, Nerd Font glyphs must be universal v2+v3 1-cell (`lipgloss.Width == 1`), and TUI footers must remain smart & context-aware (showing only keys valid for the active view & focused row).
- **Respect file hygiene, formatting & test isolation:** Keep every `.go` file `gofmt`-clean and strictly `< 1,000` LOC (enforced by `make loc-check`), avoid unnecessary `go.mod` dependencies, default new steps to fail-closed `Step.Autonomy`, and isolate all test config/state paths inside `t.TempDir()` so tests never mutate real `~/.config/macup` or `~/.local/share/macup`.
- **Preserve security invariants:** Use pinned absolute SIP paths for macOS system binaries, pass `--` before untrusted CLI/AppleScript operands, use positional args (`"$1"`) instead of string interpolation in `bash -c`, route external HTTP feeds/webhooks through the corporate-CA and proxy-aware SSRF HTTP client (`internal/runner/tls.go`, `internal/providers/security.go`), keep local files `0600`/`0700` with `O_NOFOLLOW`, and add regression tests in the package's `security_test.go` whenever touching `sudo`, `launchd`, parsers, redaction, rollback, or terminal sanitization.
- **Keep commits focused:** One logical change per PR, with clear verification notes (`make fmt-check && make loc-check && make vet && make test`).

## Key Package Layout

- `cmd/macup/`: `main.go`, `cli.go`, `exec_actions.go`, `daemon.go`, `doctor.go`, `help.go`, `rollback_hooks.go` (+ `preflight_test.go`, `cli_providers_test.go`, `ecosystems_catalog_test.go`, `v61_test.go`)
- `internal/automate/`: `context.go`, `proxy.go` (`scutil --proxy` & PAC parsing), `launchd.go`, `policy.go`, `rollback.go`, `verify.go`, `notify.go` (+ `launchd_test.go`, `proxy_test.go`, `rollback_test.go`)
- `internal/engine/`: `dag.go`, `shared_state.go`, `step_context.go`, `schedule.go`, `retry.go`, `network_gate.go` (+ `wait_formulae_test.go`, `step_context_test.go`, `retry_test.go`, `network_gate_test.go`)
- `internal/runner/`: `runner.go` (`ExecRunner`, `PrepareNeutralWorkDir`), `netroute.go` (`ParseScutilNWI`, `CheckNetworkRoute`), `tls.go` (`TLSConfigWithCorpCA`, `NewProxyAwareHTTPClient`), `redact.go`, `hooks.go`, `sudo.go` (+ `security_test.go`, `tls_test.go`, `netroute_test.go`)
- `internal/state/`: `store.go`, `types.go`, `snapshot.go` (canonical `KnownEditors` / `ReadEditorExtensionsJSON`), `rules.go`, `daemon_state.go`, `semver.go`
- `internal/providers/`:
  - Core & Brew: `registry.go`, `brew.go`, `brew_upgrade.go`, `brew_upgrade_casks.go`, `brew_fetch.go`, `brew_catalog.go`, `brew_errors.go`, `prefetch.go`, `toolchains.go`, `toolchains_go.go`, `shell_editors.go`, `system.go`, `apps.go`, `housekeeping.go`, `final.go`, `hygiene.go`
  - Auto-detected ecosystems: `ecosystems_detect.go` (zero-fork & ownership guards), `ecosystems_helpers.go` (canonical self-updater & path/git helpers), `ecosystems.go`, `ecosystems_node.go`, `ecosystems_python.go`, `ecosystems_jvm.go`, `ecosystems_ruby.go`, `ecosystems_systems_langs.go`, `ecosystems_devops.go`
  - Ecosystem & Brew tests: `autonomy_matrix_test.go`, `brew_fetch_retry_test.go`, `ecosystems_detect_test.go`, `ecosystems_exec_test.go`, `ecosystems_run_test.go`, `ecosystems_run_extra_test.go`, `ecosystems_universal_test.go`, `ecosystems_hardening_test.go`
- `internal/ui/`: `tui.go`, `tui_views.go`, `icons.go`, `icons_steps.go`, `report_actions.go`, `report_apps.go`, `report_history.go`, `report_views.go`, `report_keys.go`, `report_chrome.go` (+ `network_resilience_test.go`, `v5_test.go`, `v61_test.go`)

## Adding an Auto-Detected Provider

1. Add a step constructor in the matching domain file under `internal/providers/` (`ecosystems_node.go`, `ecosystems_python.go`, `ecosystems_jvm.go`, `ecosystems_ruby.go`, `ecosystems_systems_langs.go`, `ecosystems_devops.go`, or `ecosystems.go`) with a strictly **zero-fork**, side-effect-free `Detect(ctx, r, cfg) bool` function using helpers in `internal/providers/ecosystems_detect.go` (never spawn subprocesses inside `Detect`).
2. Register it in the domain slice called by `BuildStepsForMode` in `internal/providers/registry.go`, set an explicit `Step.Autonomy` tier (default fail-closed `AutonomyInteractiveOnly`), and wire `WaitForFormulae` / `DependsOn` if it shares binaries with Homebrew or `mise`.
3. Support `sc.DryRun`, record structured `sc.AddChange(...)` / `sc.AddCurrent(...)` (and `sc.AddPendingUpdates(...)` for dry-run checks), use `sc.RunCmdSmart(...)` for network-backed upgrades, and add a cold-start prior plus 1-cell Nerd/Unicode icon mapping (`internal/ui/icons_steps.go`).
4. Add unit tests for detection, execution, and output parsing in `internal/providers/`.
