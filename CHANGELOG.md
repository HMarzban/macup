# Changelog

All notable changes to `macup` are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- **NEON DAG // SECRET ARCADE 2.0 & Universal 5× Brand Emblem Unlock:**
  - Added plasma blasters (`Space`, `↑`, `w`, `k`, or click) + toggleable **Auto-Fire (`f`)** to blast falling broken builds (`+15 ZAP!`), stale locks (`+20 FREE!`), and incoming boss bolts (`+10 PARRY`) without harming friendly bottles or casks.
  - Added smooth **30 FPS sub-column velocity glide steering** (`←`/`→`/`a`/`d` with instant direction reversal, `Shift+←/→` dash, `↓`/`s` instant brake, and 1:1 mouse click/drag-to-glide piloting), fair wave-scaled fall pacing, forgiving catch hitboxes, and brief post-hit shield invulnerability.
  - Added **responsive viewport-filling arena sizing** (scaling up to `92×34` on large terminals and adapting live on window resize), a spacious bottom legend bar with clear icon/value separation and live `AUTO-FIRE ON` badge, and context-aware game-over footers.
  - Added periodic **Boss Waves** every 3rd wave (`STALE LOCK`, `KERNEL PANIC`, `DYLD HYDRA`, `ZOMBIE CASK`) featuring patrolling boss sprites, live `BOSS:` HP bars, defensive bolts, `+250 +HP!` clear bonuses, and `bosses_slain` persistence in `~/.local/share/macup/arcade.json`.
  - Added animated warm-neon cyberpunk dusk city skyline, dynamic banking thruster pulse, and progressive rank titles (`Brew Apprentice` → `Cask Runner` → `DAG Architect` → `Kernel Breaker` → `Neon Sovereign`).
  - Enabled the 5× clickable top-left brand emblem Easter Egg across **`macup report`**, standalone **`macup settings`**, and standalone **`macup autopilot`** (in addition to `:` → `arcade`).
- **Smart Context-Aware Footers Across All Tabs & Overlays:**
  - Rebuilt bottom navigation footers across all 7 report tabs, modals/overlays, standalone `macup settings`, and standalone `macup autopilot` so only keybindings valid for the active tab, live selection state, and focused row are shown (e.g., Tab 6 `Apps` hides `Space select`, `Enter/a approve`, `t policy`, and `z snooze` on up-to-date non-adoptable rows and promotes `Enter/a approve N` / `Esc clear` when apps are checked; Tab 2 `Changes` hides update-only actions when 0 updates exist; Tab 3 `Attention` adapts to focused item kind and staged counts; Tab 5 `Logs` hides `n/N match` without active matches; Tab 7 `History` hides `load run` in diff mode; standalone `macup autopilot` omits unreachable `b rollbacks` and `p pause`/`r run now` while mode is `off`).
- **GitHub Pages Landing Page, Upgraded macOS App Icon & SEO/GEO Package (`docs/`, `.github/workflows/pages.yml`):**
  - Built a zero-dependency single-viewport (`100dvh`) 42/58 splash showcase (`docs/index.html`, `docs/styles.css`, `docs/app.js`) with an organic Dark/Light macOS studio mesh backdrop, inline `Homebrew` / `Go 1.26+` / `Source` install deck with morphing copy feedback, preloaded 4-view Retina preview switcher (`Overview`, `Live DAG`, `Autopilot`, `Themes`) with automatic Dark/Light screenshot pairing, and a keyboard-navigable lightbox.
  - Designed an upgraded geometric macOS squircle app icon (`docs/favicon.svg`, `docs/apple-touch-icon.png`, `docs/icon-512.png`) and custom `1200×630` OpenGraph/Twitter social card (`docs/og-image.png`).
  - Added full Technical SEO, Social Graph, and AI search discovery files (`WebSite` + `SoftwareApplication`/`SoftwareSourceCode` JSON-LD, `docs/robots.txt`, `docs/sitemap.xml`, `docs/llms.txt`, `docs/site.webmanifest`, `docs/.nojekyll`) plus a SHA-pinned GitHub Actions Pages workflow (`.github/workflows/pages.yml`).
- **Engineering Memory & Security Docs Refresh:** Added repository-level `AGENTS.md` architecture & invariant handoff guide, updated `SECURITY.md` for v6.0.x Autopilot/TCC-free/rollback guarantees, and updated `CONTRIBUTING.md`.

### Changed

- **README Overhaul (`README.md`):** Rewrote `README.md` with cognitive funneling (upgraded app icon, static badges, dark/light hero, `<30s` Quickstart right below the hero, outcome-first capabilities, `macup` vs. `brew upgrade` vs. `topgrade` comparison table, 5-lane auto-detected provider matrix, runnable everyday workflows, up-front requirements & caveats, and 7 collapsible `<details>` reference drawers verified directly against the Go codebase).
- **Formatting, CI Hygiene & Documentation Sync:** Normalized all Go source files with `gofmt`, added `make fmt` / `make fmt-check` and a `gofmt` gate in GitHub Actions CI, aligned `webhook_url` starter-config and README comments with HTTPS/loopback enforcement, and refreshed `AGENTS.md`, `SECURITY.md`, `README.md`, `docs/llms.txt`, and `CONTRIBUTING.md` to document the full OWASP hardening invariants.

### Security

- **Pre-Public OWASP & macOS AppSec Hardening Pass (Full Codebase Audit):**
  - **Command, Shell & AppleScript Injection Elimination (OWASP A03):** Replaced unsafe Bash `compgen -W` dynamic completion with `while IFS= read -r` + `cut -s -f1`, sanitized completion producers, and added `--` to Zsh `_values`; added `--` option terminators before `argv` in `/usr/bin/osascript` (`quitAppGracefully` & `SendNotification`) and before package/path operands in `brew`, `/bin/cp`, `codesign`, `go install`, and `open`; eliminated Go `%q`/unquoted `%s` interpolation in `bash -c` (`nvm`, `final-check`, `housekeeping`) via POSIX positional parameters (`"$1"`, `"$2"`, `"$3"`) + strict Node version/Go module/Brew token validation.
  - **Privilege, PATH & Daemon Hardening (OWASP A01 / A05):** Removed CWD binary hijacking in `ExecRunner.LookPath` (`lookPathIn` now requires absolute `PATH` dirs); pinned SIP-protected `/usr/bin/sudo`, `/usr/bin/osascript`, `/bin/launchctl`, `/usr/bin/codesign`, `/usr/bin/pmset`, `/bin/ps`, `/usr/sbin/ioreg`, `/usr/sbin/scutil`, `/usr/sbin/ipconfig`, `/sbin/route`, `/usr/bin/open`, `/usr/bin/sw_vers`, and `/bin/bash`; upgraded `EnableTouchID` to write `<pamDir>/sudo_local` atomically with `0444 root:wheel`, symlink rejection, and commented-`#auth` handling; hardened `RotateDaemonLog`, `AcquireLock`, `CreateLogFile`, `HealStaleBrewLocks`, and `pruneAgedSubdirs` with `O_NOFOLLOW`/`Lstat` symlink checks and `0700`/`0600` permissions; fixed `macup doctor` to probe `flock` directly without recommending `rm macup.lock`.
  - **Secret Redaction & Policy Enforcement (OWASP A02 / A04 / A09):** Fixed `RedactSecrets` fast-skip bug that missed standalone `github_pat_*` tokens, expanded coverage (standalone Bearer/Basic, URL query secrets, single-cred URLs, toolchain secret env vars, GitLab/PyPI/Supabase/Slack/AWS STS tokens), and wired redaction across DAG problems/headlines/activities, errors, and webhook payloads; blocked `CustomStep.CheckCmd` in `BuildStepsForMode(..., safeMode=true)`, duplicate step IDs, `supabase-cli` policy bypasses, `RiskHigh` critical-runtime minor auto-apply, version downgrades, and quarantined/snoozed/manual-only staged casks.
  - **SSRF, Parser DoS & Terminal/Markdown Injection Protection (OWASP A10 / CWE-150):** Enforced HTTPS-only public-IP DNS-validated `http.Client` (`DialContext` + redirect checks) on Sparkle `SUFeedURL` & Electron `app-update.yml`, HTTPS-only validation on `DownloadURL` before `open --`, HTTPS + no-redirect on `SendWebhook`, and proper `GOPRIVATE`/`GONOPROXY`/`GONOSUMDB`/`GOPROXY` segment-prefix matching; added DAG-bomb node/byte/cycle budgets to `internal/plist` (`bplist00` + XML) and regular-file caps + `defer recover()` to Mach-O/plist/settings readers; added unconditional `StripTerminalControl` (ANSI/CSI/OSC/C0/C1) to `SanitizeText` & `OSCLink`, `EscapeMarkdown`/`EscapeMarkdownCell` across `--md` exports, `state.WriteAtomic` `0600` for `arcade.json`, and boundary/nil panic guards.
  - **CI/CD Supply Chain & Dependency Hygiene (OWASP A08):** Pinned all GitHub Actions by immutable 40-char commit SHA with `persist-credentials: false`, pinned GoReleaser `v2.20.3`, moved `go vet`/`go test`/completion builds out of `HOMEBREW_TAP_TOKEN` scope in `release.yml`, scoped job permissions, switched `xattr -dr` → `xattr -d`, added reproducible `-buildid=` + `{{.CommitDate}}`, and upgraded transitive `golang.org/x/text` to `v0.44.0` + `go mod tidy`.

## [6.0.0] - 2026-11-28

### Added

- **Autonomous Autopilot Engine, Smart Policies & Self-Healing Rollback (`macup autopilot`, `macup rollback`, `macup status [--greeting|--prompt]`):**
  - **18 Background Reliability, Speed & Safety Fixes:** Fixed `safe-apply` wiping its own pre-fetched cache & rollback kegs (`HOMEBREW_NO_INSTALL_CLEANUP=1` + rollback-keg preservation in `brew-cleanup`); fail-closed `Step.Autonomy` (`InteractiveOnly=0`/`IdleOnly=1`/`Safe=2`) preventing background runs from launching Docker/OrbStack/Raycast or destructive cache prunes; fixed major-bumped formulae misrouted as casks (`DeferredCask.Kind` + `brew upgrade --formula` + safe AppleScript argv quit w/ 5s timeout); stable symlink binary paths in LaunchAgent plists (`StartInterval=900`, `ThrottleInterval=120`, `LowPriorityBackgroundIO`, no hardcoded `--mode`, `daemon.log` rotation at `>2 MiB`); kernel `syscall.Flock` locking; CalVer-safe `IsMajorBump` (`2026.11 -> 2027.1` no longer false-flagged); 0-change daemon runs never overwrite `last-run.json` or flood history; guard-skipped runs preserve `CheckedAt`.
  - **TCC-Free Parallel macOS Context & Guard Engine (`internal/automate`):** ~15ms parallel probes for battery + Low Power Mode (checking both `lowpowermode 1` and Apple Silicon `powermode 1`, enforced even on AC unless `allow_low_power = true`), thermal pressure (`pmset -g sysload` + Intel fallback), selective `pmset -g assertions` (camera/call/screen-share/Keynote/WebRTC/voice-input), `ipconfig getsummary` metered/hotspot detection, proxy-aware `HEAD https://formulae.brew.sh` reachability, `kern.waketime` 90s post-wake grace, `vm.loadavg` + active build detection, `syscall.Statfs` disk headroom (`>=5 GB`), `ioreg` idle/screen-lock window, and adaptive backoff (`5m -> 15m -> 30m -> 60m`).
  - **Zero-Subprocess Discovery & `PrefetchPlan` Handoff:** Promoted pure-Go `internal/plist` (`bplist00` + XML, eliminating 50+ `plutil` forks during `/Applications` audit), replaced `go version -m` with stdlib `debug/buildinfo.ReadFile` (plus Rosetta `amd64` Go binary detection), eliminated startup forks in `FindBrew`/`pnpm-global`/`yarn-global`/`gh-extensions`/`asdf`/`claude-code`/`.git/HEAD`, added pure-Go `CellarGraph` (`INSTALL_RECEIPT.json`), 4-tier non-Sparkle app audit (Brew 7 JWS offline cask versions + `:quit` Bundle IDs + `PureAppSafe` + `*_steps` sudo detection, Electron `app-update.yml`, Sparkle `minimumSystemVersion` & `DownloadURL`, Squirrel/Setapp/JetBrains classification), fingerprinted `plan.json` + `FeedCache` (`cache/feeds.json`) handoff skipping redundant fetches during interactive runs, decoupled `tmux-plugins`, unified `shell-plugins` (oh-my-zsh/antidote/sheldon/fisher), `MacOSUpdate.IsCLT`, EWMA (`alpha=0.45`) + $b$-level critical-path DAG scheduling, and age+size-gated housekeeping (`docker`/`podman --filter until=168h`, `go >=1 GiB`, `npm >=256 MiB`, `_npx >14d`).
  - **Explainable Policy Engine, Opportunistic App-Quit Apply & Offline Self-Healing Rollback:** Transparent `RiskTier` (`low|medium|high`) + `[]RiskTag` + `--explain` policy dump; 5-minute app-quit hysteresis apply for verified pure-`.app`, non-sudo, user-writable APFS casks with `/bin/cp -cRp` Copy-on-Write backup; Homebrew 7 offline Cellar rollback (unlink -> quarantine broken keg -> relink old keg or keg-only `opt/` symlink); post-apply health gates (`debug/macho` non-system dylib verification, 3s crash/dyld CLI smoke test, `codesign --verify`, targeted `brew linkage --test`); 3-strike quarantine; `flock`-checked stale Brew lock healing; and `macup rollback [--list | <pkg> | --last | --prune | --unquarantine <pkg>]`.
  - **Zero-Spam Notifications, Proactive Split Digest & Autopilot Control Plane (`macup autopilot` / `P`):** Synchronous 5s `osascript` notifications with `actionable`/`critical`/`weekly`/`off` policy tiers, quiet hours (`22:00-08:00`), SHA-256 unsnoozed deduplication, and `<15s` fast interactive suppression; `macup status` split Bento card (`WHILE YOU WORKED` vs `NEEDS YOUR CALL`) + 1-line deduplicated `--greeting` + unsnoozed `--prompt` (`↑N`/`↑N!`); interactive **Autopilot Control Plane** (`macup autopilot` + `P` overlay) with segmented `off | prefetch | smart-apply` toggle, live 2×3 macOS guard matrix, staged queue, and rule counts; compact 3-row **Overview Autopilot Pulse** (0 rows when off/manual; merged into emerald All-Clean banner); collision-free 1-keystroke **Smart Rules** (`z`/`Z` snooze, `t` auto-policy cycle, unified `p` pin/ignore incl. `ignore_apps`, `U` batch cached flush, `m` migrate deprecated -> replacement, `b` Rollback Inspector); plus Settings Studio 5-knob `AUTOPILOT & NOTIFICATIONS` section, live style preview bar, clickable rows, persisted scroll, consistent header scroll counters, and narrow 78-col mouse/layout fixes.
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
