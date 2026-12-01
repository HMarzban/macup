<div align="center">
  <a href="https://hmarzban.github.io/macup/">
    <img src="docs/favicon.svg" alt="macup app icon" width="76" height="76" />
  </a>

  <h1>macup</h1>

  <p>
    <strong>Update Homebrew, language toolchains, editor extensions, and macOS apps in one parallel pass — with silent <code>launchd</code> Autopilot and offline rollback.</strong>
  </p>

  <p>
    <a href="https://github.com/HMarzban/macup/actions/workflows/ci.yml"><img src="https://github.com/HMarzban/macup/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
    <a href="https://scorecard.dev/viewer/?uri=github.com/HMarzban/macup"><img src="https://img.shields.io/ossf-scorecard/github.com/HMarzban/macup?label=OpenSSF%20Scorecard&style=flat-square" alt="OpenSSF Scorecard" /></a>
    <a href="https://hmarzban.github.io/macup/"><img src="https://img.shields.io/badge/Homepage-hmarzban.github.io%2Fmacup-F06E43?style=flat-square" alt="Homepage" /></a>
    <a href="https://hmarzban.github.io/macup/docs/"><img src="https://img.shields.io/badge/Docs-Guide%20%26%20Reference-7D72F0?style=flat-square" alt="Documentation" /></a>
    <a href="https://github.com/HMarzban/macup/releases/tag/v6.1.0"><img src="https://img.shields.io/badge/Release-v6.1.0-5CD4E8?style=flat-square" alt="Release v6.1.0" /></a>
    <img src="https://img.shields.io/badge/macOS-14%2B%20(arm64%20%7C%20x86__64)-202638?style=flat-square&logo=apple&logoColor=white" alt="macOS 14+ arm64 and x86_64" />
    <img src="https://img.shields.io/badge/Go-1.26-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26" />
    <a href="https://pkg.go.dev/github.com/HMarzban/macup"><img src="https://img.shields.io/badge/pkg.go.dev-reference-007D9C?style=flat-square&logo=go&logoColor=white" alt="Go Reference" /></a>
    <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-3B82F6?style=flat-square" alt="MIT License" /></a>
  </p>

  <p>
    <a href="https://hmarzban.github.io/macup/"><strong>Website</strong></a> ·
    <a href="https://hmarzban.github.io/macup/docs/"><strong>Docs</strong></a> ·
    <a href="https://hmarzban.github.io/macup/changelog/"><strong>Changelog</strong></a> ·
    <a href="https://github.com/HMarzban/macup/discussions"><strong>Discussions</strong></a> ·
    <a href="https://github.com/HMarzban/macup/issues/new/choose"><strong>Feedback</strong></a>
  </p>
</div>

<p align="center">
  <a href="https://hmarzban.github.io/macup/demo.mp4">
    <img src="docs/demo.gif" alt="macup 20-second live terminal walkthrough showing Homebrew install, 5-lane parallel DAG with live step logs, 7-tab report, Autopilot control plane, offline rollback, live adaptive theme switching, and secret arcade" width="100%" />
  </a>
  <br />
  <sub><b>20-second live walkthrough:</b> Install → 5-lane parallel DAG → 7-tab Report → Autopilot &amp; Rollback → Live Adaptive Themes → Secret Arcade · <a href="https://hmarzban.github.io/macup/demo.mp4">Watch full-HD 30fps MP4</a></sub>
</p>

---

## Quickstart

```zsh
# 1. Install the universal macOS binary + Zsh, Bash, and Fish completions
brew install HMarzban/tap/macup

# 2. Preview available updates (read-only — changes nothing)
macup check

# 3. Run parallel updates and open the 7-tab report
macup
```

Run `macup init` for guided first-run setup (config file, terminal icons, completions, optional Touch ID `sudo`, and optional background scheduling). See [Alternative Installation](#reference) below for Go 1.26+ or source builds.

---

## Key Capabilities

- **5-lane parallel DAG:** Runs Homebrew (including Workbrew wrappers), language toolchains, editor extensions, system/app checks, container services, and housekeeping concurrently with critical-path scheduling, batched formula upgrades, and zero-fork local probing.
- **Silent, TCC-free `launchd` Autopilot:** Opt-in background agent (`0 MB` idle RAM, 15-minute fast-tick) checks battery, Apple Silicon Low Power Mode, thermal load, active calls or presentations, metered networks, free disk, and active builds in ~15ms — with zero macOS privacy prompts.
- **Interactive + Autopilot offline rollback & signing guard:** Never interrupts open GUI apps or MDM/root-owned corporate apps, and skips incompatible `depends_on :macos` casks upfront. Both interactive runs and Autopilot preserve prior Homebrew Cellar kegs for 7 days and create instant APFS Copy-on-Write backups for eligible pure-`.app` casks, verify pure-Go `LC_RPATH` Mach-O dylibs / 3s smoke tests / `codesign` `TeamIdentifier` + `CFBundleIdentifier` continuity, and auto-roll back & quarantine broken versions.
- **Unified terminal shell, corporate diagnostics & integrations:** Moves cleanly from Step Picker (`macup -i`) to Live DAG Inspector to the 7-tab interactive report (`macup report`, plus global `D` Doctor overlay) with mouse support, smart context-aware footers, 6 background-adaptive WCAG themes (`macup settings`), `<1ms` shell prompt badges & zero-RAM SwiftBar/SketchyBar/Raycast scripts (`docs/integrations/`), depth-2 `/Applications` auditing, Rosetta `x86_64` checks, structured Brew/`mas` error triage, and `Brewfile` drift snapshots.

---

## Why `macup`?

| Capability | `macup` | `brew upgrade` | `topgrade` |
|---|---|---|---|
| **Scope** | macOS: Brew, toolchains, editors, MAS, `/Applications`, services | Homebrew only | Cross-platform packages & tools |
| **Execution** | 5-lane critical-path DAG (parallel) | Sequential upgrades | Sequential steps |
| **Background mode** | Opt-in `launchd` Autopilot + TCC-free macOS guards | Manual cron | None |
| **Rollback** | Offline 7d Cellar kegs + APFS CoW `.app` backups + health gates | Manual reinstall | None |
| **Running GUI apps** | Defers open casks; applies 5m after quit | Can interrupt open apps | Delegates to `brew` |
| **UI & scripting** | 7-tab Bubble Tea TUI + `--json` / `--md` / `--plain` | Plain stdout | Plain stdout |

---

## What `macup` Updates

Optional ecosystems activate automatically only when installed on your Mac — nothing extraneous runs or clutters your report.

| Lane | Auto-Detected Providers |
|---|---|
| **Homebrew** | Homebrew / Workbrew index, formulae & casks (`--greedy-auto-updates` default, `depends_on :macos` guard, batched + sliding-window fetch, SHA-256/403/GHCR triage), cache cleanup, Brew npm, Claude Code, Supabase CLI |
| **Toolchains & Editors** | `nvm` (Node/npm via ETag), `rustup` (+ `cargo-install-update`), `uv`, `pipx`, `bun`, Go `$GOBIN` tools (`proxy.golang.org` + undo hints), shell plugins (`oh-my-zsh`, `antidote`, `sheldon`, `fisher`), editor extensions (`code`, `code-insiders`, `cursor`, `windsurf`, `antigravity`, `codium`), plus optional `pnpm`, `yarn`, `gh` extensions, `composer`, `asdf`, `mise`, `deno`, `flutter`, `agy`, `gcloud`, `tmux` (TPM), and `lazy.nvim` |
| **System & Apps** | macOS Software Update (`BSI`/`CLT` tags, opt-in rebootless `install_macos_clt`), Mac App Store (`mas` v4 triage + `ignore_mas`, skips Xcode by default), depth-2 4-tier `/Applications` & `~/Applications` audit (Brew 7 JWS, Sparkle, Electron `app-update.yml`, Squirrel/Setapp/JetBrains, MDM protection) |
| **Services** | Container engines (`OrbStack`, `Docker Desktop`, `Colima`, `Rancher Desktop`, `Podman`, `docker` CLI), opt-in container health filters, Raycast |
| **Wrap-up & Custom** | Age- and size-gated cache housekeeping, runtime health verification, `snapshot.json` + `Brewfile` archive, and user-defined `[[custom_steps]]` |

---

## Everyday Workflows

```zsh
# Pick specific lanes or steps interactively
macup -i
macup --only brew,rust,go-tools

# Configure silent background Autopilot and inspect policy decisions
macup autopilot
macup daemon --explain
macup status

# Inspect preserved rollback snapshots or restore the last upgrade offline
macup rollback --list
macup rollback --last

# Audit unmanaged /Applications, deprecated formulae, Rosetta apps & drift
macup audit --deep
macup adopt --dry-run
macup diff --since 7d
macup snapshot diff

# Machine-readable output for scripts, CI & menu-bar widgets
macup check --exit-code           # exits 0 (clean), 10 (updates available), or 1 (error)
macup status --json               # frozen schema_version: 2 (see docs/integrations/)
macup report --md
```

---

## Requirements & Caveats

- **macOS only:** Native universal binary for Apple Silicon (`arm64`) and Intel (`x86_64`). Opt-in Touch ID `sudo` (`macup touchid --enable`) requires **macOS 14 Sonoma+** on local non-SSH sessions and preserves password fallback.
- **Opt-in Autopilot:** `macup` installs zero background agents on install. `~/Library/LaunchAgents/dev.macup.agent.plist` is created only when you enable Autopilot (`macup autopilot` or `macup schedule install`). The default `prefetch` mode performs read-only checks and download pre-warming without installing software or prompting for `sudo`.
- **Conservative `smart-apply` scope:** Autonomous apply updates only low-risk formulae and verified pure-`.app`, non-sudo, user-writable casks after quit. It skips open apps, `.pkg`/sudo installers, major/critical-runtime bumps, and custom `[[custom_steps]]`.
- **Network & privacy:** `macup audit` fetches public HTTPS Sparkle and Electron update feeds declared by unmanaged `/Applications` bundles (disable with `check_sparkle_updates = false`). Zero telemetry, zero stored credentials, and automatic secret redaction in logs and webhooks.
- **Apple Silicon source installs:** Always install local builds with `make install` (atomic write prevents macOS AMFI code-signature invalidation).

---

## Reference

<details>
<summary><strong>More screenshots (Overview Dark/Light, Autopilot, Theme Studio, Live DAG, Step Picker)</strong></summary>

<br />

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/preview.png" />
    <source media="(prefers-color-scheme: light)" srcset="docs/preview-light.png" />
    <img src="docs/preview.png" alt="macup interactive 7-tab terminal report showing parallel macOS updates, attention triage, system health, and a 5-lane timeline" width="100%" />
  </picture>
  <br /><sub><b>7-Tab Interactive Report (<code>macup report</code>)</b> — Adaptive Dark/Light Overview, KPI strip, Autopilot Pulse &amp; 5-lane timeline</sub>
</p>

<table>
  <tr>
    <td width="50%" align="center">
      <img src="docs/preview-autopilot.png" alt="macup Autopilot Control Plane with live 2x3 macOS environment guards and staged queue" width="100%" />
      <br /><sub><b>Autopilot Control Plane (<code>macup autopilot</code> / <code>P</code>)</b> — Mode toggle, live 2×3 macOS guards &amp; staged queue</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/preview-settings.png" alt="macup Preferences and Theme Studio with 6 adaptive themes and live preview" width="100%" />
      <br /><sub><b>Preferences &amp; Theme Studio (<code>macup settings</code> / <code>S</code>)</b> — 6 adaptive themes, brand icons &amp; live preview</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src="docs/preview-dag.png" alt="macup Live DAG execution with split-pane Step Log Inspector" width="100%" />
      <br /><sub><b>Live DAG Execution</b> — Wide split-pane Step Log Inspector &amp; live fetch progress</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/preview-picker.png" alt="macup interactive 5-lane Step Picker" width="100%" />
      <br /><sub><b>Interactive Step Picker (<code>macup -i</code>)</b> — 5-lane navigation, presets (<code>b</code>/<code>t</code>/<code>f</code>/<code>x</code>), sudo badges &amp; ETA</sub>
    </td>
  </tr>
</table>

</details>

<details>
<summary><strong>Alternative installation &amp; first-run setup (Go 1.26+, Source, Touch ID)</strong></summary>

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

`make install` compiles a stripped binary (`bin/macup`) with commit and build-date metadata and installs it atomically to `~/.local/bin/macup` (ensure `~/.local/bin` is on your `PATH`).

### Configure Individual Features

```zsh
macup init                  # Interactive onboarding wizard
macup settings              # Customize theme, brand icon, density & Autopilot
macup autopilot             # Enable & monitor background Autopilot
macup completion install    # Install Zsh, Bash, or Fish completions (auto-detects $SHELL)
macup touchid --enable      # Enable Touch ID first in /etc/pam.d/sudo_local (macOS 14+)
macup doctor                # Run 13-check environment, PATH, TLS/Proxy, Workbrew/MDM & daemon diagnostics
```

</details>

<details>
<summary><strong>Shell prompt badge, startup greeting (&lt;1ms) &amp; menu-bar widgets</strong></summary>

`macup status --prompt` reads cached local state (`~/.local/share/macup/pending.json`) in under 1ms with zero network calls and prints nothing when your workstation is clean. For zero-RAM menu-bar widgets powered by `macup status --json` (`schema_version: 2`), see ready-to-use **SwiftBar**, **SketchyBar**, and **Raycast** scripts in [docs/integrations/](docs/integrations/).

**Starship** (`~/.config/starship.toml`):

```toml
[custom.macup]
command = "macup status --prompt"
when = "test -s ~/.local/share/macup/pending.json"
format = "[$output]($style) "
style = "bold yellow"
```

**Zsh** (`~/.zshrc`):

```zsh
macup_badge() { local b="$(macup status --prompt 2>/dev/null)"; [[ -n "$b" ]] && echo " %F{yellow}${b}%f"; }
# Optional deduplicated 1-line greeting on new shells (silent when clean or unchanged):
macup status --greeting 2>/dev/null
```

</details>

<details>
<summary><strong>CLI reference: commands, flags &amp; TUI shortcuts</strong></summary>

### Subcommands

| Command | Description |
|---|---|
| `macup` / `macup run` | Run full 5-lane DAG update → 7-Tab Interactive Report |
| `macup -i` | Open native lane-grouped Step Picker before running |
| `macup check [--exit-code]` | Fast parallel read-only check (`--exit-code`: `0` clean, `10` updates available, `1` error) |
| `macup report [N]` | Open 7-Tab Interactive Report for run `#N` (default `1`) |
| `macup autopilot [mode\|pause\|resume\|run-now\|status]` | Interactive Autopilot Control Plane (`off` / `prefetch` / `smart-apply`, guards, `--explain`) |
| `macup schedule [status\|install\|pause\|resume\|uninstall\|run-now]` | Manage `launchd` agent (`install` accepts `--mode`, `--every <N>h`, `--at HH:MM`; defaults to `status`) |
| `macup daemon` | Run one background pass (`--mode off\|prefetch\|smart-apply`, `--explain`, `--force`) |
| `macup status [--prompt\|--greeting\|--json]` | `<1ms` split digest (`While You Worked` / `Needs Your Call`), prompt badge, greeting, or `schema_version: 2` JSON |
| `macup rollback [--list\|<pkg>\|--last\|--prune\|--unquarantine <pkg>]` | Inspect or restore Cellar/APFS CoW snapshots (`--force` for running casks, `--no-pin` to skip pinning) |
| `macup settings [show\|theme\|brand\|icons\|density\|width\|font]` | Interactive Preferences & Theme Studio (6 adaptive themes, 6 brand icons, layout & live-synced Autopilot knobs) |
| `macup init` | Interactive first-run setup (config, icons, completions, Touch ID, schedule) |
| `macup icons [status\|preview\|setup]` | Inspect, preview, or set up Nerd Font / Unicode / ASCII terminal icons (`setup --mode <tier>`) |
| `macup audit [--deep]` | Depth-2 4-tier unmanaged `/Applications` & `~/Applications` audit (`--deep` adds deprecated brew, Rosetta apps & Go binaries + ARM64 cask hints, orphans, stale `nvm`) |
| `macup adopt [cask...]` | Adopt unmanaged `/Applications` bundles into Homebrew Cask (`--dry-run`, `--all`, `--force`; skips MDM apps) |
| `macup pin / unpin [--list\|--app\|--go\|--mas] <pkg...>` | Unified pin/ignore management for Homebrew formulae, casks, apps, Go tools, and Mac App Store apps |
| `macup diff [A] [B]` | Coalesced package changelog across runs or `--since 7d` (`24h`, `2w`, `30d`) |
| `macup snapshot [diff\|list]` | Export `snapshot.json` + `Brewfile`, list archive, or diff snapshots for drift |
| `macup doctor` | 13-check environment, `$PATH` shadowing, corporate TLS/Proxy, Workbrew/MDM, Intel Brew, icons, shell, Homebrew hygiene, Docker, and LaunchAgent diagnostics |
| `macup providers` / `list` | List discovered providers (`--json` includes autonomy tiers) or active steps in execution order |
| `macup history` / `last [N]` | Browse recent runs table or inspect past run `#N` |
| `macup config [show\|init\|edit\|path]` | Inspect, initialize, or edit `~/.config/macup/config.toml` with TOML validation |
| `macup touchid [--enable]` | Check or enable Touch ID first (password fallback) in `/etc/pam.d/sudo_local` |
| `macup completion [zsh\|bash\|fish\|install [shell]]` | Print or install native Zsh, Bash, or Fish completions |
| `macup version` / `help [cmd]` | Print version/provenance metadata or per-subcommand help |

### Common Flags

```text
-n, --dry-run         Preview updates without modifying the machine
-i, --interactive     Select steps in the native Bubble Tea Step Picker
    --only LIST       Run only matching step numbers, IDs, or names (comma-separated)
    --include-snoozed Include snoozed formulae/casks during an interactive run
    --exit-code       For 'macup check': exit 0 (clean), 10 (updates available), or 1 (error)
    --since DUR       Window for 'macup diff' (e.g. 24h, 7d, 2w, 30d)
    --icons MODE      Icon tier override: auto | nerd | unicode | ascii
    --explain         Explain Autopilot policy decision & risk tags for each pending package
    --greeting        Emit 1-line deduplicated digest for shell startup ('macup status --greeting')
    --prompt          Emit compact badge for shell prompt ('macup status --prompt')
    --deep            Enable deep hygiene checks in 'macup audit'
    --list / --last   List active steps / inspect the last run
    --full / --full-card / --compact   Static Bento report layout overrides
    --stay / --no-stay   Stay in interactive report after run / auto-exit with static receipt
    --force           Force daemon pass, cask adoption, or running-cask rollback
    --md / --json     Output GitHub-flavored Markdown or structured JSON
    --plain           Pure 7-bit ASCII, no ANSI color, no TUI animation
-v, --verbose         Stream raw subprocess output directly to stdout
    --serial          Disable DAG parallelism
-V, --version         Print version, commit, and build date
-h, --help            Show help (also works per subcommand: 'macup <cmd> --help')
```

### Interactive Report Shortcuts (`macup report`)

| Key | Action |
|---|---|
| `1`–`7` / `Tab` / `Shift+Tab` | Switch tabs (`Overview`, `Changes`, `Attention`, `Steps`, `Logs`, `Apps`, `History`) |
| `P` / `S` / `D` / `:` / `?` | **Autopilot Control Plane** / **Preferences & Theme Studio** / **Doctor Overlay** / **Command Palette** / **Help** |
| `↑`/`↓` or `j`/`k` | Navigate list or scroll viewport (`PgUp`/`PgDn`, `g`/`G`, or mouse wheel & click) |
| `/` | Live in-header filter (`Changes`, `Steps`, `Logs`, `Apps`); `Esc` clears |
| `u` / `U` | Upgrade selected deferred formula or cask / **Apply all cached updates** (`>=2`) |
| `z` / `Z` | **Snooze** item (`7d` or until next version) / Toggle showing snoozed items |
| `t` / `p` | Cycle **Auto-Policy** (`default` → `always-auto` → `manual-only`) / **Pin or Ignore** |
| `m` / `b` | **Migrate** deprecated formula → replacement / Open **Rollback Inspector** |
| `a` / `Space` / `A` | **Attention / Apps:** Select & approve/adopt unmanaged apps via Homebrew Cask |
| `r` / `R` | Retry selected step / Retry all failed & warned steps (or rescan Apps) |
| `d` | **History:** Toggle multi-run coalesced Changelog Diff |
| `l` / `[` `]` / `e` | Jump to step logs / cycle steps / open full log in `$PAGER` |
| `c` / `y` / `o` | Copy Markdown report / copy fix command / open Software Update or reveal in Finder |
| `q` / `Esc` | Layered `Esc` (clear search → clear selection → Overview); `q` exits to Scrollback Receipt |

*(Easter egg: click the top-left brand emblem 5× in `macup report`, `macup settings`, or `macup autopilot` — or search `arcade` in `:` — to unlock **NEON DAG // SECRET ARCADE 2.0**.)*

</details>

<details>
<summary><strong>Configuration (<code>~/.config/macup/config.toml</code>)</strong></summary>

`macup` works with zero configuration. Customize interactively via `macup settings` or edit `~/.config/macup/config.toml` directly (`macup config edit`). All keys also accept `MACUP_*` environment overrides.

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
greedy_casks = "auto-updates"      # "auto-updates" (default) | "all" | "none"
auto_discover_ecosystems = true    # pnpm, yarn, gh ext, composer, asdf, mise, deno, flutter, agy, gcloud, tmux-plugins, lazy.nvim
fetch_jobs = 6
max_parallel_steps = 8
batch_brew_formulae = true
prefer_touchid = true              # Touch ID first, password fallback
defer_running_apps = true          # pre-fetch & defer running GUI casks
defer_major_casks = false          # opt-in: defer major-version cask bumps to Attention
install_macos_clt = false          # opt-in: install rebootless macOS Command Line Tools
auto_retry_transient = true        # retry transient network/5xx/lock failures once
auto_remove_orphans = false        # opt-in 'brew autoremove' in housekeeping
auto_snapshot = true               # archive snapshot.json + Brewfile after full runs
stall_sec = 120                    # silent-hang timeout in seconds (0 disables)

# Autonomous Autopilot & Notifications (opt-in via `macup autopilot` / `macup schedule install`)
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
webhook_url = ""                   # https:// (DNS-validated public IP; redirects disabled)
webhook_format = "auto"            # "auto" | "json" | "slack" | "discord" | "ntfy" | "pushover"

# Exclusions (also supports per-provider toggles, timeouts, and [[custom_steps]] with requires/interval)
disable_steps = []
ignore_casks = []
ignore_go_tools = []
ignore_apps = []
ignore_mas = []
```

</details>

<details>
<summary><strong>Architecture, internals &amp; runtime files</strong></summary>

### Engineering Internals

- **Scheduling:** EWMA-learned critical-path (*b*-level) DAG scheduler across 5 lanes (`max_parallel_steps = 8`, `fetch_jobs = 6` sliding-window Homebrew fetches, automatic single transient retry).
- **Zero-fork local probing:** Pure-Go binary (`bplist00`) and XML plist parser (`internal/plist`, avoiding 50+ `plutil` forks), stdlib `debug/buildinfo` for `$GOBIN` tools, pure-Go `CellarGraph` (`INSTALL_RECEIPT.json`), single-pass Homebrew 7 JWS catalog parsing (with Homebrew 4/5/6 fallback), ETag-cached Node/npm checks, and concurrent `proxy.golang.org` checks honoring `GOPRIVATE`/`GONOPROXY`/`GONOSUMDB`.
- **Prefetch handoff:** Background runs save fingerprinted `plan.json` + `FeedCache` (`cache/feeds.json`) so interactive runs reuse fresh metadata and pre-warmed downloads.
- **Health gates & rollback:** Preserves prior Cellar kegs (`HOMEBREW_NO_INSTALL_CLEANUP=1`, 7-day retention) and creates instant APFS CoW backups (`cp -cRp`) before applying eligible pure-`.app` casks; post-apply gates check Mach-O dylibs (`debug/macho`), run a 3s crash/dyld smoke test, verify `codesign`, auto-roll back failures, and apply 3-strike quarantine.

### Source Layout

```text
cmd/macup/               CLI entrypoint & subcommands
internal/
  automate/              TCC-free macOS SystemContext guards, LaunchAgent manager, policy engine, notifications, health gates & rollback
  config/                TOML config loader, defaults, env overrides & atomic TOML writers
  engine/                EWMA critical-path DAG scheduler, fail-closed Step.Autonomy & retry runner
  plist/                 Pure-Go binary (bplist00) & XML plist parser with selective subtree filtering & bomb budgets
  providers/             Update providers, Brew 7 JWS catalog, CellarGraph, FeedCache, PrefetchPlan & 4-tier app audit
  runner/                Subprocess runner, Touch ID/sudo manager, log secret redactor & lifecycle hooks
  state/                 Flock single-instance locking, CalVer-safe risk classifier, rules, snapshots & history
  ui/                    Bubble Tea Step Picker, Live DAG, 7-Tab Report, Autopilot, Settings Studio, adaptive themes & 3-tier icons
```

### Runtime Files

- **Config:** `~/.config/macup/config.toml`
- **State & History:** `~/.local/share/macup/` (`runs/*.json`, `pending.json`, `plan.json`, `rules.json`, `daemon-state.json`, `rollbacks/`, `cache/feeds.json`, `snapshot.json`, `snapshots/`, `Brewfile`, `last-report.md`, `arcade.json`)
- **Logs:** `~/Library/Logs/macup/` (`macup-*.log`, `daemon.log` auto-rotated at `> 2 MiB`)
- **LaunchAgent:** `~/Library/LaunchAgents/dev.macup.agent.plist` (created only when Autopilot is enabled)

</details>

<details>
<summary><strong>Development &amp; testing</strong></summary>

```zsh
make fmt       # format Go sources (gofmt -w cmd internal)
make fmt-check # verify gofmt formatting across cmd/ and internal/
make vet       # static analysis (go vet ./...)
make test      # full test suite with race detector (go test -race -count=1 ./...)
make build     # build stripped local binary at bin/macup
make install   # atomic install to ~/.local/bin/macup
make clean     # remove bin/
```

</details>

<details>
<summary><strong>Verify releases &amp; clean uninstall</strong></summary>

### Verify Release Binaries

Every tagged release is built in GitHub Actions with `CGO_ENABLED=0 -trimpath -buildid=` and publishes SHA-256 checksums (plus SLSA Build Provenance attestations from the next release onward):

```zsh
# Verify tarball SHA-256 against checksums.txt
shasum -a 256 -c checksums.txt --ignore-missing

# Verify SLSA Build Provenance attestation (releases after v6.1.0)
gh attestation verify macup-v*.tar.gz --repo HMarzban/macup

# Inspect every compiled-in Go module directly from the installed binary
go version -m "$(command -v macup)"
```

> **Note on macOS Gatekeeper:** Because `macup` is a free MIT project without a paid Apple Developer ID certificate yet, the Homebrew cask removes `com.apple.quarantine` during install. If you prefer zero pre-built binaries, install straight from source with `go install github.com/HMarzban/macup/cmd/macup@latest`.

### Clean Uninstall (Zero Residue)

```zsh
# 1. Remove optional Autopilot agent and Touch ID sudo config (safe no-ops if never enabled)
macup schedule uninstall
macup touchid --disable

# 2. Uninstall the binary and remove local config, state, and logs
brew uninstall --cask macup
rm -rf ~/.config/macup ~/.local/share/macup ~/Library/Logs/macup
```

</details>

---

## Security, Contributing & License

- **Security:** Hardened via a full OWASP & macOS AppSec audit — SIP-pinned system binary paths, `--` option terminators, `0700`/`0600` + `O_NOFOLLOW` local files, `codesign` `TeamIdentifier` + `CFBundleIdentifier` continuity verification, MDM/root-owned app protection, DNS-validated public-HTTPS update feeds & webhooks, bounded plist/Mach-O parsers, CWE-150 terminal/Markdown sanitization, expanded secret redaction, `govulncheck`, CodeQL SAST, OpenSSF Scorecard, Dependabot, Secret Scanning, and SHA-pinned CI. See [SECURITY.md](SECURITY.md) for the complete threat model and disclosure policy.
- **Contributing:** See [CONTRIBUTING.md](CONTRIBUTING.md), [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md), and [AGENTS.md](AGENTS.md).
- **License:** [MIT](LICENSE) © 2026 HMarzban · [Homepage](https://hmarzban.github.io/macup/) · [Docs](https://hmarzban.github.io/macup/docs/) · [Changelog](https://hmarzban.github.io/macup/changelog/) · [Discussions](https://github.com/HMarzban/macup/discussions) · [Feedback](https://github.com/HMarzban/macup/issues/new/choose)
