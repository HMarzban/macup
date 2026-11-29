# macup

> **Fast, DAG-parallel, autonomous macOS update orchestrator with a unified Bubble Tea terminal shell.**

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/preview.png" />
    <source media="(prefers-color-scheme: light)" srcset="docs/preview-light.png" />
    <img src="docs/preview.png" alt="macup 6.0.0 interactive 7-tab terminal report with Autopilot Pulse, background-adaptive warm neon theme, KPI strip, attention triage, Bento changes & health cards, 5-lane DAG waterfall timeline, and slowest steps" width="100%" />
  </picture>
</p>

`macup` keeps an entire macOS developer workstation up to date in one fast, safe, inspectable pass — orchestrating Homebrew formulae & casks, language toolchains, editor extensions, Mac App Store apps, unmanaged `/Applications` updates, local services, and disk housekeeping in parallel, backed by an autonomous `launchd` Autopilot engine and offline self-healing rollback.

---

## Highlights

- **True DAG-Parallel Execution & Zero-Fork Discovery**
  - Runs independent lanes (`Homebrew`, `Toolchains & Editors`, `System & Apps`, `Services`, `Wrap-up`) concurrently with **EWMA-learned $b$-level Critical-Path** scheduling so heavy tasks start immediately.
  - **Zero-subprocess local probing:** Pure-Go binary/XML plist reader (`internal/plist`, eliminating 50+ `plutil` forks during `/Applications` audit), stdlib `debug/buildinfo` for `$GOBIN` tools (+ Rosetta `amd64` detection), pure-Go `CellarGraph` (`INSTALL_RECEIPT.json`), zero-fork `FindBrew`/`pnpm`/`yarn`/`gh`/`asdf`/`.git/HEAD`, and single-pass Homebrew 7 JWS catalog parsing.
  - **Prefetch-to-Apply Handoff (`plan.json` + `FeedCache`):** Background prefetch persists fingerprinted Brew, Apps, and macOS plans so interactive `macup` reuses fresh metadata and pre-warmed downloads automatically.
  - **Fast-paths everywhere:** ETag-cached Node/npm checks (`nodejs.org` + `registry.npmjs.org`), concurrent Go module proxy checks (`proxy.golang.org`, honoring `GOPRIVATE`), sliding-window Brew downloads (`fetch_jobs = 6`, casks first), batched formula upgrades, and automatic transient-error retries (`auto_retry_transient = true`).

- **Autonomous Autopilot Engine & TCC-Free macOS Guards (`macup autopilot`)**
  - Interactive **Autopilot Control Plane** (`macup autopilot` or `P` inside `macup report`) with 1-key mode switching (`off` | `prefetch` | `smart-apply`), pause/resume, live 2×3 macOS environment guard matrix, staged app-quit queue, `[U]` batch cache flush, and `--explain` policy breakdown.
  - Single native `launchd` LaunchAgent (`dev.macup.agent`, 15m fast-tick, `0 MB` idle RAM, stable symlink binary path, automatic `daemon.log` rotation, fail-closed `Step.Autonomy`).
  - **TCC-free parallel guards (~15ms):** Checks AC/battery, Low Power Mode (including Apple Silicon `powermode 1` even on AC), thermal pressure (`pmset -g sysload`), selective call/camera/screen-share/Keynote assertions, metered/Hotspot links, disk headroom (`>= 5 GB`), post-wake settle grace, active builds, and user idle/screen-lock — with adaptive backoff (`5m → 60m`) and zero Full Disk Access prompts.
  - **Opportunistic App-Quit Cask Apply:** Verified pure-`.app`, non-sudo, user-writable casks pre-fetch quietly while open and auto-apply from cache 5 minutes after you quit the app — never killing active work mid-session.
  - **Zero-Spam Notifications & Instant Split Status (`<1ms`):** `macup status` splits **While You Worked** vs **Needs Your Call**; opt-in `macup status --greeting` emits a 1-line deduplicated shell greeting; `macup status --prompt` emits compact unsnoozed badges (`↑4`, `↑4!`); notifications enforce quiet hours (`22:00–08:00`) and SHA-256 deduplication.

- **Self-Healing Rollback & Risk Controls (`macup rollback`)**
  - **Explainable Risk & Policy Engine:** Classifies `safe-patch`, `safe-minor`, CalVer-safe updates (`2026.11 → 2027.1` never false-flagged as breaking), `pre-1.0-minor`, `major-breaking`, `critical-runtime`, `has-dependents`, `deprecated` (with replacement), and `needs-sudo`.
  - **Offline Rollback Preservation:** Autonomous upgrades preserve prior Cellar kegs (`HOMEBREW_NO_INSTALL_CLEANUP=1`, 7-day retention) for offline relink restore, and snapshot eligible pure-`.app` casks via instant APFS Copy-on-Write (`cp -cRp`).
  - **Post-Apply Health Gates & 3-Strike Quarantine:** Verifies non-system Mach-O dylibs (`debug/macho`), runs a 3s crash/dyld smoke test, checks cask code signatures, auto-rolls back failures, and quarantines broken versions until upstream bumps.

- **Unified Bubble Tea Shell, 6 Adaptive Themes & Smart Rules**
  - Seamless flow across **Step Picker (`macup -i`) → Live DAG → 7-Tab Interactive Report (`macup report`) → Compact Scrollback Receipt**, with **smart context-aware footers** (showing only keys valid for the active tab & focused row) and full mouse/trackpad support (wheel scroll, 1-click tabs, click-to-focus rows, 1-click checkboxes).
  - **Background-Adaptive Themes & Preferences Studio (`macup settings` / `S`):** Reads your real terminal background RGB (including iTerm2 profiles inside Zellij/tmux + OSC 11 fallback) and enforces WCAG contrast across **6 themes** (`cyberwarm`, `midnight`, `tokyo`, `gruvbox`, `catppuccin`, `mono`), **6 custom brand icons** (`sparkle`, `bolt`, `rocket`, `fire`, `apple`, `terminal`), 3 icon tiers (`auto`/`nerd`/`unicode`/`ascii`), layout density, max width, and Autopilot settings with instant live preview. *(Hint: click the top-left brand emblem 5× in `macup report`, `macup settings`, or `macup autopilot` to unlock **NEON DAG // SECRET ARCADE 2.0** — complete with plasma blasters & Boss Waves!)*
  - **1-Keystroke Smart Rules (`rules.json`):** `z`/`Z` snooze (`7d` / next version), `t` trust/auto-policy cycle (`default` / `always-auto` / `manual-only`), `p` unified pin/ignore (formula, cask, or unmanaged app), `U` batch flush cached updates, `m` migrate deprecated → replacement, and `b` Rollback Inspector.
  - **Universal 3-Tier Iconography & Output Modes:** Verified v2+v3 Nerd Font Mono glyphs, zero-tofu macOS Unicode fallback, and pure 7-bit ASCII `--plain`, plus `--json` and `--md` across commands.

- **4-Tier App Audit, Deep Hygiene & Drift Snapshots**
  - `macup audit --deep` combines Brew 7 offline cask version checks, Electron `app-update.yml`, Sparkle feeds, Squirrel/Setapp/JetBrains classification, deprecated/disabled Homebrew packages, **Rosetta `x86_64`-only apps & Go binaries**, orphaned leaves, and stale `nvm` versions.
  - `macup snapshot` exports `snapshot.json` + `Brewfile` and diffs archived snapshots (`macup snapshot diff`) to catch out-of-band machine drift.

---

## Screenshots

<table>
  <tr>
    <td width="50%" align="center">
      <img src="docs/preview-autopilot.png" alt="macup 6.0.0 Autopilot Control Plane with live macOS environment guards and staged queue" width="100%" />
      <br /><sub><b>Autopilot Control Plane (<code>macup autopilot</code> / <code>P</code>)</b> — Mode toggle, live 2×3 macOS guards &amp; staged queue</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/preview-settings.png" alt="macup 6.0.0 Preferences & Theme Studio with 6 adaptive themes, custom brand icons, Autopilot config and Live Style Preview" width="100%" />
      <br /><sub><b>Preferences &amp; Theme Studio (<code>macup settings</code> / <code>S</code>)</b> — 6 adaptive themes, brand icons, Autopilot knobs &amp; live preview</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src="docs/preview-dag.png" alt="macup 6.0.0 Live DAG execution with wide split-pane Step Inspector" width="100%" />
      <br /><sub><b>Live DAG Execution</b> — Wide split-pane Step Log Inspector &amp; live fetch progress</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/preview-picker.png" alt="macup 6.0.0 interactive lane-grouped Step Picker (macup -i)" width="100%" />
      <br /><sub><b>Interactive Step Picker (<code>macup -i</code>)</b> — 5-lane navigation, presets (<code>b</code>/<code>t</code>/<code>f</code>/<code>x</code>), sudo badges &amp; ETA</sub>
    </td>
  </tr>
</table>

---

## Requirements

- **macOS** (Apple Silicon `arm64` or Intel `x86_64`; macOS 14 Sonoma+ recommended for Touch ID `sudo_local`)
- **Homebrew** (recommended; optional ecosystems like `nvm`, `rustup`, `uv`, `pipx`, `bun`, `go`, `pnpm`, `yarn`, `asdf`, `gh`, `mas`, `docker`/`orbstack`/`colima`/`podman`, `tmux`, `code`, `cursor`, etc. activate automatically only when installed)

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

`make install` compiles an optimized stripped binary (`bin/macup`) with commit/date provenance and installs it atomically to `~/.local/bin/macup` (ensure `~/.local/bin` is on your `PATH`).

### First-Run Setup

```zsh
macup init
```

Or configure individual features directly:

```zsh
# 1. Customize theme, brand icon, density, and Autopilot interactively
macup settings

# 2. Configure & monitor background Autopilot (prefetch or smart-apply)
macup autopilot

# 3. Install native shell completions (zsh, bash, or fish — auto-detects $SHELL)
macup completion install

# 4. Enable Touch ID first (password fallback) in /etc/pam.d/sudo_local (macOS 14+)
macup touchid --enable

# 5. Run 11-check environment & shell diagnostics
macup doctor
```

### Shell Prompt & Greeting Integration (`<1ms`)

Add unsnoozed pending badges (`↑4` / `↑4!`) to **Starship** (`~/.config/starship.toml`):

```toml
[custom.macup]
command = "macup status --prompt"
when = "test -s ~/.local/share/macup/pending.json"
format = "[$output]($style) "
style = "bold yellow"
```

Or add an instant badge + deduplicated 1-line startup greeting in **Zsh** (`~/.zshrc`):

```zsh
macup_badge() { local b="$(macup status --prompt 2>/dev/null)"; [[ -n "$b" ]] && echo " %F{yellow}${b}%f"; }
# Optional quiet 1-line greeting on new shell (0 output when spotless or unchanged):
macup status --greeting 2>/dev/null
```

---

## Command Reference

| Command | Description |
|---|---|
| `macup` | Run full DAG-parallel update → 7-Tab Interactive Report |
| `macup autopilot [mode\|pause\|resume\|run-now\|status]` | Interactive Autopilot Control Plane (`off` / `prefetch` / `smart-apply`, live guards, `--explain`) |
| `macup rollback [--list\|<pkg>\|--last\|--prune]` | Inspect or restore Cellar/APFS CoW rollback snapshots & clear quarantine (`--unquarantine <pkg>`) |
| `macup settings [theme\|brand\|icons\|density\|width\|font]` | Interactive Preferences & Theme Studio (6 adaptive themes, custom brand icons, layout & Autopilot config) |
| `macup status [--prompt\|--greeting]` | Instant `<1ms` split digest (`While You Worked` / `Needs Your Call`), prompt badge, or 1-line greeting |
| `macup -i` | Open native lane-grouped Step Picker before running |
| `macup check` | Fast parallel read-only check of available updates (`--dry-run`) |
| `macup report [N]` | Open 7-Tab Interactive Report for run `#N` (default `1`) |
| `macup schedule <action>` | Manage `launchd` agent: `status`, `install`, `pause`, `resume`, `uninstall`, `run-now` |
| `macup daemon` | Run one background pass (`--mode prefetch\|smart-apply`, `--explain`, `--force`) |
| `macup init` | Interactive first-run setup (config, icons, completions, Touch ID, schedule) |
| `macup icons [status\|preview\|setup]` | Inspect, preview, or set up Nerd Font / Unicode / ASCII terminal icons |
| `macup audit [--deep]` | 4-tier unmanaged `/Applications` audit (`--deep`: deprecated brew, Rosetta apps & Go tools, orphans) |
| `macup adopt [cask...]` | Adopt unmanaged apps into Homebrew Cask (`--dry-run`, `--all`, `--force`) |
| `macup pin / unpin <pkg...>` | Pin/unpin Homebrew formulae (`brew pin`) or casks (`ignore_casks`) |
| `macup diff [A] [B]` | Coalesced package changelog across runs or `--since 7d` (`24h`, `2w`, `30d`) |
| `macup snapshot [diff\|list]` | Export `snapshot.json` + `Brewfile`, list archive, or diff archived snapshots |
| `macup doctor` | 11-check environment, terminal icons, shell, Homebrew hygiene, Docker, and LaunchAgent diagnostics |
| `macup providers` / `list` | List discovered providers (with autonomy tier) or active steps in execution order |
| `macup history` / `last [N]` | Browse recent runs table or inspect past run `#N` |
| `macup config [show\|init\|edit\|path]` | Inspect, initialize, or edit `~/.config/macup/config.toml` with TOML validation |
| `macup touchid [--enable]` | Check or enable Touch ID first (password fallback) for `sudo` |
| `macup completion [zsh\|bash\|fish\|install]` | Print or install native Zsh, Bash, or Fish completions |

### Common Flags

```text
-n, --dry-run         Preview updates without modifying the machine
-i, --interactive     Select steps in the native Bubble Tea Step Picker
    --only LIST       Run only matching step numbers, IDs, or names (comma-separated)
    --since DUR       Window for 'macup diff' (e.g. 24h, 7d, 2w, 30d)
    --icons MODE      Icon tier override: auto | nerd | unicode | ascii
    --explain         Explain Autopilot policy decision & risk tags for each pending package
    --greeting        Emit 1-line deduplicated digest for shell startup ('macup status --greeting')
    --prompt          Emit compact badge for shell prompt ('macup status --prompt')
    --deep            Enable deep hygiene checks in 'macup audit'
    --full            Static full Bento report (every step, every change, full timings)
    --compact         Force compact Hero + KPI card
    --no-stay         Auto-exit after live run and print static Bento summary
    --md / --json     Output GitHub-flavored Markdown or structured JSON
    --plain           Pure 7-bit ASCII, no ANSI color, no TUI animation
-v, --verbose         Stream raw subprocess output directly to stdout
    --serial          Disable DAG parallelism
```

---

## Interactive Report Shortcuts

Inside `macup report` (or automatically after a live run):

| Key | Action |
|---|---|
| `1`–`7` / `Tab` / `Shift+Tab` | Switch tabs (`Overview`, `Changes`, `Attention`, `Steps`, `Logs`, `Apps`, `History`) |
| `P` / `S` / `:` / `?` | **Autopilot Control Plane** / **Preferences & Theme Studio** / **Command Palette** / **Help** |
| `↑`/`↓` or `j`/`k` | Navigate list or scroll viewport (`PgUp`/`PgDn`, `g`/`G`, or mouse wheel & click) |
| `/` | Glowing in-header live filter (`Changes`, `Steps`, `Logs`, `Apps`); `Esc` clears |
| `u` / `U` | Upgrade 1st/selected deferred formula or cask / **Apply all cached updates** (`>=2`) |
| `z` / `Z` | **Snooze** item (`7d` or until next version) / Toggle showing snoozed items on Attention |
| `t` / `p` | Cycle **Auto-Policy** (`default` → `always-auto` → `manual-only`) / Unified **Pin or Ignore** |
| `m` / `b` | **Migrate** deprecated formula → replacement / Open **Rollback & Version Inspector** |
| `a` / `Space` / `A` | **Attention / Apps tabs:** Select & approve/update unmanaged apps via Homebrew Cask |
| `r` / `R` | Retry selected step / Retry all failed & warned steps (or rescan Apps) |
| `d` | **History tab:** Toggle multi-run coalesced Changelog Diff |
| `l` / `[` `]` / `e` | Jump to step logs / cycle steps / open full log in `$PAGER` |
| `c` / `y` / `o` | Copy Markdown report / copy fix command / open Software Update or reveal app in Finder |
| `q` / `Esc` | Layered `Esc` (clear search → clear selection → Overview); `q` exits cleanly to Scrollback Receipt |

---

## Configuration

`macup` works out of the box with zero configuration. Customize interactively with `macup settings` or edit `~/.config/macup/config.toml` directly (`macup config edit`):

```toml
# Appearance & Personalization (live-previewed in `macup settings`)
theme = "cyberwarm"                # "cyberwarm" | "midnight" | "tokyo" | "gruvbox" | "catppuccin" | "mono"
brand_icon = "sparkle"             # "sparkle" | "bolt" | "rocket" | "fire" | "apple" | "terminal"
icons = "auto"                     # "auto" | "nerd" | "unicode" | "ascii"
ui_density = "comfortable"         # "compact" | "comfortable" | "spacious"
max_width = 0                      # 0 = auto full width (up to 220 cols), or cap at 80..220

# Policies & Safety
node_channel = "lts"               # "lts" | "current"
nvm_prune_old = false              # prune superseded patch Node versions
greedy_casks = "all"               # "all" | "none"
auto_discover_ecosystems = true    # pnpm, yarn, asdf, gh ext, composer, mise, deno, flutter, gcloud, agy, lazy.nvim
fetch_jobs = 6
max_parallel_steps = 8
batch_brew_formulae = true
prefer_touchid = true              # Touch ID first, password fallback
defer_running_apps = true          # pre-fetch & defer running GUI casks
auto_retry_transient = true        # retry transient network/5xx/lock failures once
auto_remove_orphans = false        # opt-in 'brew autoremove' in housekeeping
auto_snapshot = true               # archive snapshot.json + Brewfile after full runs

# Autonomous Autopilot & Notifications (`macup autopilot` / `macup schedule`)
[schedule]
mode = "prefetch"                  # "off" | "prefetch" | "smart-apply"
interval_hours = 6                 # or set hour = 8, minute = 30 for daily schedule
hour = -1
minute = 0
min_battery_pct = 40
allow_low_power = false            # respect Low Power Mode even on AC
min_free_disk_gb = 5
skip_on_metered = true
skip_during_calls = true
auto_apply_major = false
app_quit_grace_min = 5             # apply staged pure-.app casks 5m after quit
rollback_retention_days = 7        # preserve prior Cellar kegs & APFS CoW backups
notify_policy = "actionable"       # "actionable" | "critical" | "weekly" | "off"
quiet_start = "22:00"
quiet_end = "08:00"

# Optional lifecycle hooks & webhook alerts
[hooks]
pre_run = ""
post_run = ""                      # receives MACUP_RESULT, MACUP_CHANGES, MACUP_DURATION, MACUP_LOG
on_failure = ""
webhook_url = ""                   # HTTPS POST JSON payload (https:// only — ntfy, Slack, custom)

# Exclusions
disable_steps = []
ignore_casks = []
ignore_go_tools = []
ignore_apps = []
```

---

## Architecture & File Layout

```text
cmd/macup/               CLI entrypoint, subcommands (autopilot, rollback, settings, status, schedule, daemon, doctor, diff, completion)
internal/
  automate/              TCC-free macOS SystemContext guards, LaunchAgent manager, policy engine, zero-spam notify, health gates & rollback
  config/                TOML config loader, defaults, env overrides & section-aware atomic TOML editors
  engine/                EWMA + b-level Critical-Path DAG scheduler, fail-closed Step.Autonomy & transient retry runner
  plist/                 Pure-Go binary (bplist00) & XML plist parser with selective subtree filtering
  providers/             Update providers, Brew 7 JWS catalog, CellarGraph, FeedCache, PrefetchPlan handoff & 4-tier app audit
  runner/                Subprocess runner, Touch ID/sudo manager, log secret redactor & lifecycle hooks
  state/                 Flock single-instance locking, risk classifier, rules.json, daemon-state.json, plan.json, rollbacks & snapshots
  ui/                    Bubble Tea Step Picker, Live DAG, 7-Tab Report, Autopilot Control Plane, Settings Studio, adaptive themes & 3-tier icons
```

### Runtime Files

- **Config:** `~/.config/macup/config.toml`
- **State & History:** `~/.local/share/macup/` (`runs/*.json`, `pending.json`, `plan.json`, `rules.json`, `daemon-state.json`, `rollbacks/`, `cache/feeds.json`, `snapshot.json`, `snapshots/`, `Brewfile`, `last-report.md`, `arcade.json`)
- **Logs:** `~/Library/Logs/macup/` (`macup-*.log`, `daemon.log` auto-rotated at `> 2 MiB`)
- **LaunchAgent:** `~/Library/LaunchAgents/dev.macup.agent.plist` (only created when Autopilot / `macup schedule install` is enabled)

---

## Development

```zsh
make fmt-check # verify gofmt formatting across cmd/ and internal/
make vet       # static analysis (go vet ./...)
make test      # full test suite with race detector (go test -race -count=1 ./...)
make build     # build stripped local binary at bin/macup
make install   # atomic install to ~/.local/bin/macup
```

## Security, Contributing & License

- **Security:** Hardened via a full OWASP & macOS AppSec review (pinned SIP system paths, `--` option terminators, SSRF-validated public-HTTPS clients, `0700`/`0600` + `O_NOFOLLOW` local files, plist/Mach-O parser bounds, CWE-150 terminal/Markdown sanitization, expanded secret redaction, and SHA-pinned CI). See [SECURITY.md](SECURITY.md) for the complete security model and vulnerability disclosure policy.
- **Contributing:** See [CONTRIBUTING.md](CONTRIBUTING.md) and [AGENTS.md](AGENTS.md).
- **License:** [MIT](LICENSE) © 2026 HMarzban.
