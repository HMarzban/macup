# Contributing to macup

Contributions, bug reports, and provider improvements are welcome.

## Development Setup

Requirements: **macOS** and **Go 1.26+**.

```zsh
git clone https://github.com/HMarzban/macup.git
cd macup
make fmt-check
make vet
make test
make build
```

## Guidelines

See [AGENTS.md](AGENTS.md) for the complete architecture map and non-negotiable engineering invariants, and [SECURITY.md](SECURITY.md) for our OWASP hardening, TCC-free guard, rollback, and redaction policy.

- **Keep it universal:** Never hardcode personal paths, project names, or machine-specific defaults. Optional ecosystems should auto-detect via `Detect` so Macs without them stay clutter-free.
- **Preserve output & UX contracts:** `--plain` output must remain pure 7-bit ASCII (zero ANSI escapes, zero non-ASCII bytes), `--json` / `--md` outputs must remain valid and escaped, Nerd Font glyphs must be universal v2+v3 1-cell (`lipgloss.Width == 1`), and TUI footers must remain smart & context-aware (showing only keys valid for the active view & focused row).
- **Respect file hygiene, formatting & test isolation:** Keep every `.go` file `gofmt`-clean and strictly `< 1,000` LOC, avoid unnecessary `go.mod` dependencies, default new steps to fail-closed `Step.Autonomy`, and isolate all test config/state paths inside `t.TempDir()` so tests never mutate real `~/.config/macup` or `~/.local/share/macup`.
- **Preserve security invariants:** Use pinned absolute SIP paths for macOS system binaries, pass `--` before untrusted CLI/AppleScript operands, use positional args (`"$1"`) instead of string interpolation in `bash -c`, route external HTTP feeds/webhooks through the SSRF-validated public-HTTPS client (`internal/providers/security.go`), keep local files `0600`/`0700` with `O_NOFOLLOW`, and add regression tests in the package's `security_test.go` whenever touching `sudo`, `launchd`, parsers, redaction, rollback, or terminal sanitization.
- **Keep commits focused:** One logical change per PR, with clear verification notes (`make fmt-check && make vet && make test`).

## Adding an Auto-Detected Provider

1. Add a step constructor with a fast, side-effect-free `Detect(ctx, r, cfg) bool` function in `internal/providers/`.
2. Register it in `autoDiscoveredEcosystemSteps` (in `internal/providers/toolchains.go`) or `BuildSteps` (in `internal/providers/registry.go`).
3. Support `sc.DryRun`, record structured `sc.AddChange(...)` / `sc.AddCurrent(...)`, and use `sc.RunCmdSmart(...)` for network-backed upgrades.
4. Add unit tests for any output parser in `internal/providers/`.
