# Changelog

All notable changes to `macup` are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [5.1.0] - 2026-11-28

### Added

- **3-Tier Terminal Icon System & Guided Setup (`macup icons [status|preview|setup]`):** Added universal Nerd Font v2+v3 (1-cell BMP PUA, compatible with both Powerlevel10k `MesloLGS NF` and Nerd Font v3 Mono), macOS-safe Unicode, and pure 7-bit ASCII icon tiers (`icons = "auto" | "nerd" | "unicode" | "ascii"` in `config.toml`, `MACUP_ICONS`, and `--icons`), zero-false-positive read-only macOS terminal detection (Ghostty, WezTerm, Kitty, Alacritty, iTerm2 binary/XML plist + `Use Non-ASCII Font` check, VS Code/Cursor/Windsurf/VSCodium/Antigravity, safe Unicode fallback on Terminal.app/Warp/tmux/SSH), guided opt-in `Symbols Nerd Font Mono` setup, and 11th `macup doctor` check (`Terminal & icons`).
- **UI/UX Shell Redesign & Unified Design System Across Picker, Live DAG, 7-Tab Report & CLI:**
  - Unified rounded-panel architecture (`RenderTitledCard` with `RoundedBorder`, 2-col inner padding, clean inner title/metadata row + quiet hairline divider, tight `0`-row vertical / `1`-col horizontal Bento card seams, and generous 1-row breathing gaps below top chrome & above footers) plus 7×3 half-block brand banner on entry screens (`--help`, `init`, `doctor`, `icons`), grouped `--help` with per-subcommand help (`macup schedule --help`, `adopt`, `audit`, `diff`, `icons`), and symmetric outer margins (`ShellMarginCols`).
  - Added automatic terminal background RGB detection (`theme_adaptive.go`: iTerm2 active profile `Background Color` plist reader even inside Zellij/tmux + `termenv` OSC 11 fallback) driving a WCAG contrast-enforced **Warm Neon Cyberpunk** palette (warm dusk rose-copper card borders, sunset coral-amber focus borders & underline rail, lifted twilight-plum highlight rows & keycaps, electric teal data bars, and soft neon mint updates) that automatically stays crisp across pure black, One Dark/Nord slate (`#262A33`), charcoal, and light terminals.
  - Added **Interactive Preferences & Theme Studio (`macup settings` + `S` / `:` palette inside `macup report`)** with instant live preview, revert-on-Esc, and atomic `config.toml` persistence (`s` save) for **6 background-adaptive color themes** (`cyberwarm`, `midnight`, `tokyo`, `gruvbox`, `catppuccin`, `mono`), **6 custom brand icons** (`sparkle`, `bolt`, `rocket`, `fire`, `apple`, `terminal`, all v2+v3 Nerd Font universal), **icon tiers** (`auto`/`nerd`/`unicode`/`ascii`), **layout density** (`compact`/`comfortable`/`spacious`), **max layout width cap** (`0` auto or `80..220`), **terminal/font telemetry & sizing guide** (`macup settings font`), plus safety & performance toggles (`defer_running_apps`, `prefer_touchid`, `max_parallel_steps`, `fetch_jobs`, `greedy_casks`, `node_channel`, etc.).
  - Added **Custom Clickable Brand Emblem Easter Egg (`NEON DAG // SECRET ARCADE`)**: clicking the top-left custom brand icon 5 times in `macup report` (or searching `"arcade"` in the `:` palette) unlocks a playable warm-neon terminal mini-game where you pilot your custom brand icon ship to catch falling bottles, casks, and `2×` parallel overdrive boosts while dodging broken dependencies and open-app locks, with persistent local high scores (`~/.local/share/macup/arcade.json`).
  - Upgraded **Tab 6 Apps (`Approve & Update`)** so selecting apps with `Space` and pressing `Enter` or `a` runs smart batch approval (`--force` update+manage on closed outdated apps, safe `--adopt` link on current open apps, automatic `--force` fallback on version mismatch), registering approved apps into Homebrew Caskroom so every subsequent `macup` run automatically updates them.
  - Enabled full native terminal mouse/trackpad support (`tea.WithMouseCellMotion`) across Step Picker, Live DAG, and 7-Tab Report: wheel scrolling (including Palette/Doctor/Help overlays), 1-click tab switching, click-to-focus rows across Live DAG / Changes / Attention / Steps / Logs sidebar / Apps / History / Command Palette, and 1-click checkbox toggling & CTA launch in Step Picker & Apps.
  - Upgraded **Step Picker (`macup -i`)** with unified selection/CTA rail, persistent viewport scroll, lane-ordered cursor, `←/→/Tab` lane switching, `b` (Brew only), `t` (Toolchains only), `f` (fast non-sudo), and `x` (invert) presets with live active-preset badge, live DAG duration estimate, and `[sudo]` badges.
  - Upgraded **Live DAG Dashboard** with unified progress/telemetry rail, wide-terminal (`>=130` cols) side-by-side Live Step Log Inspector and narrow drawers with semantic log highlighting (`ColorizeLogLine`), tail-following `l` full-log mode (`FOLLOW`/`PAUSED`), inline `q` cancel confirmation, live `upd/warn/fail` counters, and step problem rendering in drawers.
  - Upgraded **7-Tab Interactive Report** & **Exit Scrollback Receipt** with deduplicated Attention items synced live with the masthead verdict pill (`N ACTIONS` → `ALL GOOD`), direct Overview `u` deferred-cask upgrade shortcut, rich emerald **All systems current** empty state (hiding redundant empty tables and showing active background schedule cadence), centered floating 80-col Command Palette modal (`:`), glowing in-header `/` search with live match counts across Changes/Steps/Logs/Apps, semantic log highlighting (Tab 5), persistent scroll state + `PgUp`/`PgDn`, non-destructive layered `Esc`, scrollable Doctor/Help overlays with keycap footers, rose `MAJOR` badges, interactive Overview jump cues (`+N more [2]`, `[3] triage`), 2/3-column Verified Versions grid, swapped Attention focus borders + keycap Quick Actions, Apps open-app adopt guard (`open` pill) & `o` reveal-in-Finder, and History uppercase hairline table with keycap `d` Changelog Diff toggle.
- **Universal Auto-Detected Providers:** Optional ecosystems (`brew-npm`, `claude-code`, `supabase-cli`, `nvm`, `rust`, `uv`, `pipx`, `bun`, `go-tools`, `shell-plugins`, `editor-extensions`, `mas`, `docker`, `containers`, `raycast`) now activate only when detected on the host Mac, eliminating `"not installed"` clutter across diverse machines.
- **Generic Container Engine Detection:** Replaced hardcoded OrbStack assumption with automatic detection of **OrbStack**, **Docker Desktop**, **Colima**, **Rancher Desktop**, **Podman**, or generic `docker` CLI, plus generic opt-in `container_filter` (retaining `supabase_filter` as a backwards-compatible alias).
- **Interactive First-Run Onboarding (`macup init`):** Concise setup wizard for new users (starter `config.toml`, native shell completion, opt-in Touch ID on macOS 14+, opt-in background `prefetch` schedule) with non-TTY safe fallback.
- **Multi-Shell Completions (`zsh`, `bash`, `fish`):** Added native Bash and Fish completion generators (`macup completion zsh|bash|fish|install [shell]`) with automatic `$SHELL` detection.
- **Homebrew 4/5/6 Legacy Catalog Fallback:** Added `ParseLegacyBrewJWS` fallback (`cask.jws.json` + `formula.jws.json`) alongside Homebrew 7's `packages.*.jws.json.payload` reader.
- **Automatic Log Secret Redaction:** Scrubs `Authorization` headers, URL basic-auth credentials, GitHub tokens (`ghp_`, `gho_`, `github_pat_`), npm tokens (`npm_`, `_authToken=`), API keys (`sk-`), and AWS keys (`AKIA...`) before persisting logs or displaying Tab 5 Logs.
- **Build Provenance & OSS Release Infrastructure:** Added `-ldflags` build commit/date injection into `macup --version` and `macup doctor`, MIT `LICENSE`, `SECURITY.md`, `CONTRIBUTING.md`, GitHub bug report template, `macos-latest` GitHub Actions CI, and `.goreleaser.yaml` (macOS `arm64`, `amd64`, universal binary, SHA-256 checksums, and Homebrew Tap formula).

### Changed

- Updated Go module path to `github.com/HMarzban/macup` for standard `go install` compatibility.
- Removed hardcoded personal default for `supabase_filter` (defaults to `""`).
- `final-check` now reports only runtimes actually installed on the machine and handles Homebrew-less Macs cleanly.
- `macup touchid --enable` verifies macOS 14 Sonoma+ before modifying `/etc/pam.d/sudo_local`.

### Fixed

- Fixed Apple Silicon (`arm64`) `make install` overwriting `~/.local/bin/macup` in-place (which could invalidate macOS AMFI code-signature cache and cause exit 137 / `SIGKILL`) by installing atomically via `.tmp` + `mv -f`.

---

## [5.0.0] - 2026-11-28

### Added

- **Smart Speed Fast-Paths & Critical-Path-First DAG Engine**
  - **Zero-bash Node/npm fast-path (`Node (nvm)`):** Resolves `$NVM_DIR/alias/default` and local npm versions directly in Go and checks `nodejs.org/dist/index.json` + `registry.npmjs.org/npm/latest` with conditional HTTP ETag caching (reducing no-op checks from ~10s to ~1s).
  - **Direct Go module proxy fast-path (`Go tools`):** Queries `proxy.golang.org/<mod>/@latest` concurrently (honoring `GOPRIVATE`) and skips `go install` when binaries are already current (reducing no-op checks from ~6s to <1s).
  - **Zero-Ruby Homebrew 7 catalog reader:** Reads `~/Library/Caches/Homebrew/api/internal/packages.*.jws.json.payload` (+ `.index`) once per process to detect `auto_updates`, cask `.app` bundles, `sudo` artifact requirements, and deprecated/disabled packages without spawning extra `brew` subprocesses.
  - **Critical-Path-First (LPT) DAG scheduling:** Launches longest-estimated ready steps first into worker slots so heavy tasks never queue behind tiny checks.
  - **Automatic transient error retry (`auto_retry_transient = true`):** `RunCmdSmart` automatically retries transient network, HTTP 429/5xx, and lock errors once after backoff.
- **Smart Safety & Risk Guards**
  - **Running-App Cask Guard (`defer_running_apps = true`):** Always pre-fetches outdated casks into Homebrew's cache, but defers installation whenever a cask's `.app` bundle is currently running (`ps -axo comm=`). Deferred apps surface in `Needs attention` and Tab 3 (`Attention`) with one-key `[u]` to cleanly quit, install from cache, and reopen.
  - **Semver Major-Bump Risk Badges (`MAJOR`):** Automatically classifies major version jumps (e.g., `2.x -> 3.x`, `11.x -> 12.x`) across Bento cards, Markdown reports, and Tab 2 (`Changes`).
  - **Package Pinning (`macup pin` / `macup unpin` + TUI `[p]`):** Pin Homebrew formulae via `brew pin` or pin casks via `ignore_casks` in `~/.config/macup/config.toml` directly from the CLI or Tab 2 (`Changes`).
- **Autonomous Background Scheduler, Pre-Warm Cache & Shell Prompt Status**
  - **`macup schedule [install|status|pause|resume|uninstall|run-now]`:** Manages a native macOS `launchd` LaunchAgent (`dev.macup.agent`) with `ProcessType=Background`, `LowPriorityIO=true`, and `Nice=10`.
  - **`macup daemon [--mode prefetch|safe-apply] [--force]`:** Supports zero-disruption `prefetch` mode (checks + `brew fetch` cache pre-warm) and `safe-apply` mode (auto-applies non-sudo, non-GUI, non-major CLI updates while pre-fetching GUI casks).
  - **macOS Environment Guards:** Automatically defers background runs on low battery (`< 40%`), Low Power Mode, offline networks, metered Personal Hotspots, or active video calls (Zoom, FaceTime, Webex, Teams).
  - **`macup status [--prompt | --json | --md | --plain]`:** Sub-10ms local status reader backed by `~/.local/share/macup/pending.json`; outputs compact shell badges (`↑4`, `↑4!`) with zero output when up to date.
  - **Lifecycle Hooks & Webhooks (`[hooks]`):** Supports `pre_run`, `post_run`, `on_failure` shell hooks (with `MACUP_*` env vars) and optional JSON `webhook_url` delivery.
- **Deep Hygiene Intelligence & Machine Drift Tracking**
  - **`macup audit --deep`:** Concurrently checks installed Homebrew formulae/casks for deprecated or disabled status (via local Homebrew 7 catalog), scans `/Applications` & `~/Applications` for Rosetta `x86_64`-only apps using pure-Go `debug/macho`, lists orphaned Homebrew leaves (`brew autoremove --dry-run`), and reports stale `nvm` Node versions.
  - **Timestamped Snapshot Archive & `macup snapshot diff [1] [2]`:** Archives snapshots under `~/.local/share/macup/snapshots/` and diffs added, removed, and version-changed packages/apps to detect out-of-band machine drift.
  - **Opt-in Orphan Removal (`auto_remove_orphans`):** Optional `brew autoremove` cleaner job inside parallel housekeeping.
  - **Expanded `macup doctor` (10 checks):** Added `Background schedule` status and `Brew hygiene` deprecated/disabled package checks.
  - **Updated Zsh Completions:** Added completion specs for `status`, `schedule`, `daemon`, `pin`, `unpin`, `audit --deep`, and `snapshot diff|list`.

### Fixed

- Fixed `Node (nvm)` `PATH` shadowing where `/opt/homebrew/bin/npm` preceded `$NVM_DIR/versions/node/<ver>/bin` during `nvm install-latest-npm`, preventing nvm's bundled npm from upgrading.
- Fixed Homebrew 7 deprecation date evaluation so future-dated EOL metadata (e.g., `openssl@3` / `python@3.15` scheduled years ahead) is not falsely flagged as currently deprecated.
- Fixed `macup snapshot` cask capture falling back to direct `Caskroom` scanning whenever an unavailable tap cask causes `brew list --cask --versions` to exit non-zero.
- Fixed non-ASCII em-dash and middle-dot leaks in `--plain` 7-bit ASCII output across KPI, receipt, schedule, and snapshot cards.

---

## [4.1.0] - 2026-11-28

### Added

- **Unified Persistent Terminal Shell:** Shared masthead, horizontal rule, and pinned bottom footer across Step Picker, Live DAG Execution, and Interactive Report.
- **Native Lane-Grouped Step Picker (`macup -i`):** Built-in Bubble Tea step selector (removed external `gum` dependency) supporting 1/2/3-column responsive layouts up to 220 columns.
- **7-Tab Interactive Report (`macup report`):** Added Tab 6 (`Apps` — live unmanaged app audit & multi-select Homebrew Cask adoption) and Tab 7 (`History` — open historical runs & inline changelog diff), alongside Overview, Changes, Attention, Steps, and Logs.
- **Fuzzy Command Palette (`:`) & Inline Doctor Overlay:** Instant keyboard command palette inside the Interactive Report with two-tier substring/subsequence ranking.
- **New CLI Subcommands:**
  - `macup doctor` — 8-check environment and shell self-check.
  - `macup diff [A] [B]` / `macup diff --since 7d` — coalesced package changelog across runs.
  - `macup config edit` — open `~/.config/macup/config.toml` in `$VISUAL`/`$EDITOR` with automatic TOML syntax validation.
  - `macup completion [zsh|install]` — native Zsh completions with dynamic step and adoptable-cask completion.
- **Full-Terminal Responsive Layout:** Removed 120-column width cap (`ShellWidth` scales smoothly to 220 cols), pinned bottom footers at full terminal height, 2-column Sparkle attention grid (`>= 112` cols), and fluid `Slowest steps` timing bars.

### Fixed

- Fixed duplicate `TOOLCHAINS & EDITORS` lane header by stably grouping active steps by `state.LaneOrder`.
- Fixed fuzzy palette ranking so substring matches always beat loose subsequence matches.

---

## [4.0.0] - 2026-11-28

### Added

- **Go Rewrite & DAG-Parallel Orchestrator:** True dependency-aware parallel execution across Homebrew, toolchains (`nvm`, Rust/Cargo, `uv`, `pipx`, `bun`, auto-discovered Go tools), shell & editor extensions (`oh-my-zsh`, VS Code, Cursor, Windsurf, Antigravity, Codium), macOS & App Store (`mas`), unmanaged `/Applications` Sparkle audit, Docker/OrbStack/Supabase services, and parallel housekeeping.
- **Fast Homebrew Pipeline:** Single `brew outdated --json=v2 --greedy` plan, sliding-window concurrent download pool (`fetch_jobs = 6`, casks first), batched formula upgrades with per-package retry fallback, and automatic sudo cask detection.
- **Touch ID-First Sudo Auth:** Defaults to Touch ID with password fallback (`prefer_touchid = true`), one-command `/etc/pam.d/sudo_local` setup (`macup touchid --enable`), and upfront auth priming before the run clock starts.
- **Unmanaged Apps Audit & Adoption:** Scans `/Applications` and `~/Applications` for non-Brew/non-MAS apps, checks Sparkle `SUFeedURL` appcasts, maps Homebrew casks offline, and adopts apps via `macup adopt [--force] [--all]`.
- **Cohesive Bento Result Card & 5-Tab Interactive Report:** Adaptive color/mono/ASCII/Markdown report renderer, 5-lane DAG waterfall timeline, and interactive Bubble Tea viewer.
- **Declarative Config & Snapshots:** `~/.config/macup/config.toml` with `[[custom_steps]]` extensibility, auto-discovered dormant ecosystems (`pnpm`, `gh`, `composer`, `mise`, `deno`, `flutter`, `gcloud`, `agy`, `lazy.nvim`), and `snapshot.json` + `Brewfile` exports.
