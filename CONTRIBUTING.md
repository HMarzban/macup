# Contributing to macup

Contributions, bug reports, and provider improvements are welcome.

## Development Setup

Requirements: **macOS** and **Go 1.26+**.

```zsh
git clone https://github.com/HMarzban/macup.git
cd macup
make vet
make test
make build
```

## Guidelines

- **Keep it universal:** Never hardcode personal paths, project names, or machine-specific defaults. Optional ecosystems should auto-detect via `Detect` so Macs without them stay clutter-free.
- **Preserve output contracts:** `--plain` output must remain pure 7-bit ASCII (zero ANSI escapes, zero non-ASCII bytes), and `--json` / `--md` outputs must remain valid and deterministic.
- **Never skip safety checks:** Any change affecting `sudo`, `launchd`, cask deferral, or log redaction must include unit tests passing `go test -race -count=1 ./...`.
- **Keep commits focused:** One logical change per PR, with clear verification notes (`make vet && make test`).

## Adding an Auto-Detected Provider

1. Add a step constructor with a fast, side-effect-free `Detect(ctx, r, cfg) bool` function in `internal/providers/`.
2. Register it in `autoDiscoveredEcosystemSteps` (in `internal/providers/toolchains.go`) or `BuildSteps` (in `internal/providers/registry.go`).
3. Support `sc.DryRun`, record structured `sc.AddChange(...)` / `sc.AddCurrent(...)`, and use `sc.RunCmdSmart(...)` for network-backed upgrades.
4. Add unit tests for any output parser in `internal/providers/`.
