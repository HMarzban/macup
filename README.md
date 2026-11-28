# macup v4

Fast, DAG-parallel, auto-discovering macOS update orchestrator with an interactive Bubble Tea TUI.

## Features
- **True DAG Parallelism:** Homebrew runs concurrently with Node (`nvm`), Rust/Cargo, `uv`, `pipx`, `bun`, auto-discovered Go tools, shell plugins, VS Code/Cursor extensions, macOS updates, App Store (`mas`), unmanaged `/Applications` Sparkle checks, and local services (`OrbStack`, Supabase containers, `Raycast`).
- **Fast Homebrew Pipeline:** Single `brew outdated --json=v2 --greedy` plan, sliding-window concurrent download pool (`fetch_jobs = 6`, casks first), batched formula upgrades with automatic per-package fallback, and parallel housekeeping.
- **Future-Proof Auto-Discovery:** Dynamically discovers new `$GOBIN` Go tools, editor CLIs (`code`, `cursor`, `windsurf`, `antigravity`, `codium`), git shell plugins, dormant ecosystems (`pnpm`, `gh` extensions, `composer`, `mise`, `deno`, `flutter`, `gcloud`, `agy`, `lazy.nvim`), and unmanaged `/Applications/*.app` apps (with Sparkle update checks & Homebrew Cask adoption via `macup adopt`).
- **Declarative Extensibility & Snapshots:** Configure policies or add bespoke `[[custom_steps]]` in `~/.config/macup/config.toml`; exports `~/.local/share/macup/snapshot.json` and `Brewfile`.
- **Interactive Terminal UI:** Grouped lanes, live download worker progress bars, expandable inline logs (`Enter`), full log viewer (`l`), filters (`f`), pin mode (`p`), copy Markdown (`c`), OSC 9;4 terminal progress, and OSC 8 clickable log paths.

## Build & Install
```zsh
make test
make install
```

## Usage
```zsh
macup                   # full DAG-parallel update with interactive TUI
macup check             # fast parallel read-only check (--dry-run)
macup audit             # unmanaged apps, Sparkle updates, adopt candidates, stale nvm
macup adopt --dry-run   # preview Homebrew cask adoption
macup adopt <cask...>   # adopt specific apps (or --all)
macup snapshot          # write snapshot.json + Brewfile
macup providers         # list built-in, auto-discovered, and custom providers
macup history           # recent runs table
macup --last [N] --full # inspect a past run
macup config init       # create ~/.config/macup/config.toml
```
