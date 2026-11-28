# macup

> **Fast, DAG-parallel, autonomous macOS update orchestrator with a unified Bubble Tea terminal shell.**

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/preview.png" />
    <source media="(prefers-color-scheme: light)" srcset="docs/preview-light.png" />
    <img src="docs/preview.png" alt="macup 5.1.0 interactive 7-tab terminal report with Nerd Font icons, KPI strip, attention triage, Bento changes & health cards, 5-lane DAG waterfall timeline, and slowest steps" width="100%" />
  </picture>
</p>

`macup` keeps an entire macOS developer workstation up to date in one fast, safe, inspectable pass — orchestrating Homebrew formulae & casks, language toolchains, editor extensions, Mac App Store apps, unmanaged `/Applications` Sparkle feeds, local services, and disk housekeeping in parallel.

---

## Highlights

- **True DAG-Parallel Execution & Speed Fast-Paths**
  - Runs independent lanes (`Homebrew`, `Toolchains & Editors`, `System & Apps`, `Services`, `Wrap-up`) concurrently with **Critical-Path-First (LPT)** scheduling so long tasks start immediately.
  - Sliding-window concurrent Homebrew download pool (`fetch_jobs = 6`, casks first) + single batched `brew upgrade --formula` with automatic per-package fallback.
  - **Zero-bash Node/npm fast-path:** Reads `$NVM_DIR/alias/default` and local npm versions directly in Go and checks `nodejs.org` + `registry.npmjs.org` via HTTP ETag (~1s no-op vs ~10s spawning `nvm.sh`).
  - **Direct Go proxy fast-path:** Queries `proxy.golang.org/@latest` concurrently (honoring `GOPRIVATE`) and skips `go install` when `$GOBIN` binaries are already current (<1s no-op).
  - **Zero-Ruby Homebrew 7 local catalog:** Parses Homebrew's local `packages.*.jws.json.payload` (+ `.index`) once per process to inspect `auto_updates`, cask `.app` bundles, `sudo` artifact needs, and deprecations in ~25ms.
  - **Automatic transient retry:** Retries transient network, HTTP 429/5xx, and lock failures once after backoff (`auto_retry_transient = true`).

- **Smart Safety & Risk Controls**
  - **Running-App Cask Guard (`defer_running_apps = true`):** Pre-fetches outdated GUI casks into Homebrew's cache, but defers installing any cask whose `.app` is currently running instead of killing active apps mid-session. Upgrade deferred casks later in one keypress (`[u]` quit, install from cache & reopen) from the Interactive Report.
  - **Semver `MAJOR` Bump Badges:** Automatically flags major version jumps (e.g., `2.x -> 3.x`) across reports, Markdown exports, and the Changes tab.
  - **One-Key Pinning (`macup pin` / `unpin` & TUI `[p]`):** Pins Homebrew formulae (`brew pin`) or ignores casks (`ignore_casks` in `config.toml`).
  - **Touch ID-First Sudo:** Primes `sudo` once upfront (before the run clock starts) with Touch ID first and password fallback (`macup touchid --enable`).

- **Unified Persistent Terminal Shell & Zero-Breakage Iconography**
  - Seamless transition across **Step Picker (`macup -i`) → Live DAG Run → 7-Tab Interactive Report (`macup report`) → Compact Scrollback Receipt**.
  - **3-Tier Icon System (`icons = "auto" | "nerd" | "unicode" | "ascii"`):** Automatically enables 1-cell Nerd Font Mono glyphs on Ghostty, WezTerm, and configured Kitty/Alacritty/VS Code/Cursor terminals, falls back cleanly to standard Unicode (zero tofu `□` boxes) on stock Apple Terminal/iTerm2/Warp/SSH/tmux, and enforces pure 7-bit ASCII under `--plain`. Run `macup icons setup` for a live visual test and optional 1-key `Symbols Nerd Font Mono` (~1.9 MB) fallback install.
  - Full-terminal responsive layout across 4 canonical breakpoints (`<80`, `80–93`, `94–129`, `130+` wide split-pane Live Step Log Inspector) with pinned bottom footers, unbroken full-width highlight bars, 5-lane DAG waterfall timeline, `:` fuzzy Command Palette, inline `macup doctor`, multi-select Homebrew Cask adoption (Tab 6), and run history / changelog diff (Tab 7).
  - Universal output modes across commands: adaptive color TUI, `--plain` (pure 7-bit ASCII), `--json`, and `--md` (GitHub-flavored Markdown).

- **Autonomous `launchd` Background Agent & Instant Shell Prompt Status**
  - `macup schedule install` installs a low-priority macOS LaunchAgent (`dev.macup.agent`) supporting zero-disruption **`prefetch`** (pre-warms Homebrew cache) or **`safe-apply`** (auto-applies non-sudo, non-GUI, non-major CLI updates while pre-fetching GUI casks).
  - Built-in macOS **environment guards** automatically skip background work on low battery (`< 40%`), Low Power Mode, offline networks, metered Personal Hotspots, or active video calls (Zoom, FaceTime, Webex, Teams).
  - `macup status --prompt` reads `~/.local/share/macup/pending.json` in **<10ms** (zero network, zero subprocesses) for Zsh, Starship, or tmux prompts (`↑4`, `↑4!`, or empty when current).
  - Optional `[hooks]` (`pre_run`, `post_run`, `on_failure`) and JSON `webhook_url` notifications.

- **Deep Hygiene Audit & Machine Drift Snapshots**
  - `macup audit --deep` checks unmanaged `/Applications` + Sparkle update feeds, deprecated/disabled Homebrew packages, **Rosetta `x86_64`-only apps** on Apple Silicon (pure-Go `debug/macho`), orphaned Homebrew leaves, and stale `nvm` versions.
  - `macup snapshot` exports declarative `snapshot.json` + `Brewfile` and maintains a timestamped archive for `macup snapshot diff [1] [2]` drift detection.

---

## Screenshots

<table>
  <tr>
    <td width="50%" align="center">
      <img src="docs/preview-dag.png" alt="macup 5.1.0 Live DAG execution with wide split-pane Step Inspector" width="100%" />
      <br /><sub><b>Live DAG Execution</b> — Wide split-pane Step Log Inspector &amp; live fetch progress</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/preview-picker.png" alt="macup 5.1.0 interactive lane-grouped Step Picker (macup -i)" width="100%" />
      <br /><sub><b>Interactive Step Picker (<code>macup -i</code>)</b> — 5-lane navigation, sudo badges &amp; ETA</sub>
    </td>
  </tr>
</table>

---

## Requirements

- **macOS** (Apple Silicon `arm64` or Intel `x86_64`; macOS 14 Sonoma+ recommended for Touch ID `sudo_local`)
- **Homebrew** (recommended; optional tools like `nvm`, `rustup`, `uv`, `pipx`, `bun`, `go`, `mas`, `docker`/`orbstack`/`colima`/`podman`, `code`, `cursor`, etc. activate automatically only when installed)

---

## Installation

### Homebrew (recommended)

```zsh
brew install HMarzban/tap/macup
```

Homebrew installs the universal macOS binary along with Zsh, Bash, and Fish tab completions automatically.

### Go Install (Go 1.26+)

```zsh
go install github.com/HMarzban/macup/cmd/macup@latest
```

### Build From Source

```zsh
git clone https://github.com/HMarzban/macup.git
cd macup
make test
make install
```

`make install` compiles an optimized stripped binary (`bin/macup`) with commit/date provenance and installs it to `~/.local/bin/macup` (ensure `~/.local/bin` is on your `PATH`).

### First-Run Setup

Run the interactive onboarding wizard (creates starter `config.toml`, installs native Zsh/Bash/Fish completions, and optionally configures Touch ID and background cache pre-warming):

```zsh
macup init
```

Or run individual setup steps directly:

```zsh
# 1. Install native shell completions (zsh, bash, or fish — auto-detects $SHELL)
macup completion install

# 2. Enable Touch ID first (with password fallback) in /etc/pam.d/sudo_local (macOS 14+)
macup touchid --enable

# 3. Verify your environment & shell integration
macup doctor

# 4. (Optional) Enable zero-disruption background pre-warming every 6 hours
macup schedule install --mode prefetch --every 6h
```

### Shell Prompt Integration (`<10ms`)

Add pending update badges (`↑4` / `↑4!`) to **Starship** (`~/.config/starship.toml`):

```toml
[custom.macup]
command = "macup status --prompt"
when = "test -s ~/.local/share/macup/pending.json"
format = "[$output]($style) "
style = "bold yellow"
```

Or in **Zsh** (`~/.zshrc`):

```zsh
macup_badge() { local b="$(macup status --prompt 2>/dev/null)"; [[ -n "$b" ]] && echo " %F{yellow}${b}%f"; }
```

---

## Command Reference

| Command | Description |
|---|---|
| `macup` | Run full DAG-parallel update → 7-Tab Interactive Report |
| `macup init` | Interactive first-run setup (config, icons, completions, Touch ID, schedule) |
| `macup icons [status\|preview\|setup]` | Inspect, preview, or set up Nerd Font / Unicode / ASCII terminal icons |
| `macup -i` | Open native lane-grouped Step Picker before running |
| `macup check` | Fast parallel read-only check of available updates (`--dry-run`) |
| `macup report [N]` | Open 7-Tab Interactive Report for run `#N` (default `1`) |
| `macup status [--prompt]` | Instant local cache summary or compact prompt badge (`--json`, `--md`, `--plain`) |
| `macup schedule <action>` | Manage `launchd` agent: `status`, `install`, `pause`, `resume`, `uninstall`, `run-now` |
| `macup daemon` | Run one background pass (`--mode prefetch\|safe-apply`, `--force` to bypass guards) |
| `macup audit [--deep]` | Audit unmanaged `/Applications` & Sparkle feeds (`--deep` adds deprecated brew, Rosetta apps, orphaned leaves) |
| `macup adopt [cask...]` | Adopt unmanaged apps into Homebrew Cask (`--dry-run`, `--all`, `--force`) |
| `macup pin / unpin <pkg...>` | Pin/unpin Homebrew formulae (`brew pin`) or casks (`ignore_casks`) |
| `macup diff [A] [B]` | Coalesced package changelog across runs or `--since 7d` (`24h`, `2w`, `30d`) |
| `macup snapshot [diff\|list]` | Export `snapshot.json` + `Brewfile`, list archive, or diff archived snapshots |
| `macup doctor` | 11-check environment, terminal icons, shell, Homebrew hygiene, Docker, and schedule diagnostics |
| `macup providers` | List built-in, auto-discovered, and `config.toml` custom providers |
| `macup history` / `last [N]` | Browse recent runs table or inspect past run `#N` |
| `macup list` | List active steps grouped by execution lane |
| `macup config [show\|init\|edit\|path]` | Inspect, initialize, or edit `~/.config/macup/config.toml` with TOML validation |
| `macup touchid [--enable]` | Check or enable Touch ID first (password fallback) for `sudo` |
| `macup completion [zsh\|bash\|fish\|install]` | Print or install native Zsh, Bash, or Fish completions |

### Common Flags

```text
-n, --dry-run       Preview updates without modifying the machine
-i, --interactive   Select steps in the native Bubble Tea Step Picker
    --only LIST     Run only matching step numbers, IDs, or names (comma-separated)
    --since DUR     Window for 'macup diff' (e.g. 24h, 7d, 2w, 30d)
    --icons MODE    Icon tier override: auto | nerd | unicode | ascii
    --deep          Enable deep hygiene checks in 'macup audit'
    --full          Static full Bento report (every step, every change, full timings)
    --compact       Force compact Hero + KPI card
    --no-stay       Auto-exit after live run and print static Bento summary
    --md            Output GitHub-flavored Markdown
    --json          Output structured JSON (works across subcommands)
    --plain         Pure 7-bit ASCII, no ANSI color, no TUI animation
-v, --verbose       Stream raw subprocess output directly to stdout
    --serial        Disable DAG parallelism
```

---

## Interactive Report Shortcuts

Inside `macup report` (or automatically after a live run):

| Key | Action |
|---|---|
| `1`–`7` / `Tab` / `Shift+Tab` | Switch tabs (`Overview`, `Changes`, `Attention`, `Steps`, `Logs`, `Apps`, `History`) |
| `:` | Open fuzzy **Command Palette** (jump to tabs, run `doctor`, open 7-day `diff`, copy Markdown, retry) |
| `?` | Toggle keyboard shortcuts overlay |
| `↑`/`↓` or `j`/`k` | Navigate list or scroll viewport (`PgUp`/`PgDn`, `g`/`G`) |
| `/` | Live filter (`Changes`, `Steps`, `Logs`, `Apps`); `Esc` clears |
| `u` | **Attention tab:** Quit running app, upgrade cached deferred cask & reopen |
| `p` | **Changes tab:** Pin Homebrew formula (`brew pin`) or ignore cask (`ignore_casks`) |
| `a` / `Space` / `A` | **Attention / Apps tabs:** Adopt selected app(s) into Homebrew Cask |
| `r` / `R` | Retry selected step / retry all failed & warned steps (or rescan Apps) |
| `d` | **History tab:** Toggle multi-run coalesced Changelog Diff |
| `l` / `[` `]` / `e` | Jump to step logs / cycle steps / open full log in `$PAGER` |
| `c` / `y` | Copy full Markdown report / copy selected change or fix command |
| `o` | Open macOS Software Update settings (or Sparkle download URL) |
| `q` / `Esc` | Exit cleanly to compact Scrollback Receipt |

---

## Configuration

`macup` works out of the box with zero configuration. To customize policies, background schedules, hooks, or custom steps, run `macup config edit` (`~/.config/macup/config.toml`):

```toml
# Policies
node_channel = "lts"               # "lts" | "current"
nvm_prune_old = false              # prune superseded patch Node versions
greedy_casks = "all"               # "all" | "none"
auto_discover_ecosystems = true    # pnpm, gh ext, composer, mise, deno, flutter, gcloud, agy, lazy.nvim

# Performance & Smart Safety
icons = "auto"                     # "auto" | "nerd" | "unicode" | "ascii" (macup icons setup)
fetch_jobs = 6
max_parallel_steps = 8
batch_brew_formulae = true
prefer_touchid = true              # Touch ID first, password fallback
defer_running_apps = true          # pre-fetch & defer running GUI casks
auto_retry_transient = true        # retry transient network/5xx/lock failures once
auto_remove_orphans = false        # opt-in 'brew autoremove' in housekeeping
auto_snapshot = true               # archive snapshot.json + Brewfile after full runs

# Autonomous launchd schedule (macup schedule install)
[schedule]
mode = "prefetch"                  # "prefetch" | "safe-apply"
interval_hours = 6                 # or set hour = 8, minute = 30 for daily schedule
hour = -1
minute = 0
min_battery_pct = 40
skip_on_metered = true
skip_during_calls = true
auto_apply_major = false
notify_on_updates = true

# Optional lifecycle hooks & webhook alerts
[hooks]
pre_run = ""
post_run = ""                      # receives MACUP_RESULT, MACUP_CHANGES, MACUP_DURATION, MACUP_LOG
on_failure = ""
webhook_url = ""                   # HTTP POST JSON payload (ntfy, Slack, custom)

# Exclusions
disable_steps = []
ignore_casks = []
ignore_go_tools = []
ignore_apps = []

# Add bespoke tools or git repos without recompiling
# [[custom_steps]]
# id = "my-cli"
# name = "My Custom CLI"
# lane = "toolchains"
# check_cmd = "command -v my-cli"
# version_cmd = "my-cli --version"
# update_cmd = "my-cli self-update"
# timeout_sec = 120
```

---

## Architecture & File Layout

```text
cmd/macup/               CLI entrypoint, subcommands (doctor, diff, schedule, daemon, status, completion)
internal/
  automate/              macOS launchd LaunchAgent generator/manager & power/network/call guards
  config/                TOML config loader, defaults, env overrides & cask pin editor
  engine/                Critical-path-first (LPT) DAG scheduler, SafeMode & transient retry runner
  providers/             Update providers, HTTP/ETag & Brew 7 fast-paths, prefetch & deep hygiene audit
  runner/                Subprocess runner, Touch ID/sudo manager & shell/webhook lifecycle hooks
  state/                 Atomic state persistence, run history, diff, pending.json & snapshot archive
  ui/                    Bubble Tea Step Picker, Live DAG TUI, 7-Tab Report, 3-tier Icon System, Bento cards & Command Palette
```

### Runtime Files

- **Config:** `~/.config/macup/config.toml`
- **State & History:** `~/.local/share/macup/` (`runs/*.json`, `pending.json`, `snapshot.json`, `snapshots/`, `Brewfile`, `last-report.md`)
- **Logs:** `~/Library/Logs/macup/` (`macup-*.log`, `daemon.log`)
- **LaunchAgent:** `~/Library/LaunchAgents/dev.macup.agent.plist` (only created when `macup schedule install` is run)

---

## Development

```zsh
make vet     # static analysis (go vet ./...)
make test    # full test suite with race detector (go test -race -count=1 ./...)
make build   # build stripped local binary at bin/macup
make install # install to ~/.local/bin/macup
```

## Security, Contributing & License

- **Security:** See [SECURITY.md](SECURITY.md) for our `sudo`, `launchd`, network, and automatic log secret-redaction policy.
- **Contributing:** See [CONTRIBUTING.md](CONTRIBUTING.md).
- **License:** [MIT](LICENSE) © 2026 HMarzban.
