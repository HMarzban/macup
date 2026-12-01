# AGENTS.md — `macup` Engineering Memory & Handoff Guide

This file is the canonical project memory for engineers and AI agents working on `macup` (`github.com/HMarzban/macup`). Read this before making architectural, UI, daemon, or release changes.

---

## 1. Current State & Release Status (as of 2026-12-01)

- **Language / Toolchain:** Go `1.26.0` minimum in `go.mod` (`module github.com/HMarzban/macup`); CI and Releases compile on the latest patched Go `1.26.x` (`go1.26.11`, `check-latest: true`), macOS (`arm64` & `amd64`).
- **Latest Released Version:** `v6.1.1` ("Supply-Chain Hardening, Web Portal & Polish", released `2026-12-01`, building on `v6.1.0` and public `v6.0.0` at `https://github.com/HMarzban/macup` and `https://hmarzban.github.io/macup/`).
- **Shipped in `v6.1.1`:**
  - **Safe `macup touchid --disable`:** Added `runner.DisableTouchID` and `runner.BuildDisabledSudoLocalContent` (`internal/runner/sudo.go`), CLI `--disable`/`disable` wiring, per-subcommand `touchid --help`, Zsh/Bash/Fish completions, and isolated `t.TempDir()` unit tests (removes Touch ID-only `sudo_local` cleanly or preserves custom PAM entries like `pam_reattach.so`, rejects symlinks, and never modifies `/etc/pam.d/sudo`).
  - **Supply-Chain Hardening, Quality Audits & 100% Community Health:** Switched `ci.yml` and `release.yml` to `go-version: "1.26.x"` (`check-latest: true`) eliminating 28 `go1.26.0` stdlib CVEs caught by `govulncheck`; added `govulncheck` to CI, SLSA Level 3 Build Provenance (`actions/attest-build-provenance`) to `release.yml`, CodeQL Go SAST (`.github/workflows/codeql.yml`, 0 alerts), OpenSSF Scorecard (`.github/workflows/scorecard.yml`, `7.1+/10` with 11 `10/10` checks including `Fuzzing: 10/10`), `.github/dependabot.yml` (`gomod` + `github-actions`, merged PR `#1` bumping `charmbracelet/x/ansi` to `v0.12.0`), Go native fuzz tests (`internal/plist/fuzz_test.go`, `internal/ui/fuzz_test.go`), split `pages.yml` into `build` + `deploy` jobs with top-level `permissions: {}` and Node 24 SHA-pinned actions across every workflow, enabled GitHub Discussions / Secret Scanning / Push Protection / Dependabot Security Updates / solo-friendly `main` branch protection, achieved `100%` Community Health (`CODE_OF_CONDUCT.md`, `.github/PULL_REQUEST_TEMPLATE.md`, `.github/ISSUE_TEMPLATE/config.yml`), and configured Ed25519 SSH commit & tag signing (`Verified` badges on GitHub).
  - **Unified 3-Page GitHub Pages Site (`/` · `/docs/` · `/changelog/`), Cookie-Free Analytics & Streamlined `README.md`:** Dedicated editorial Documentation (`docs/docs/index.html`, `docs/docs.css`, `docs/docs.js`) and refined Changelog (`docs/changelog/index.html`, `docs/changelog.css`, `docs/changelog.js`) sharing Space Black / Daylight tokens, tokenized search auto-opening `<details>` and tabs, zero-dependency real-terminal syntax highlighter (`zsh`/`toml`/`json`), 4-tab Reference Workbench, structured `.github/ISSUE_TEMPLATE/feature_request.yml` + Feedback links, SRI-pinned cookie-free GoatCounter (`https://macup.goatcounter.com`, `count.v5.js`) across all 3 pages, private automated daily GitHub traffic archive (`https://github.com/HMarzban/macup-analytics`, `01:15 UTC`), and a 2-specialist-reviewed streamlined `README.md` (~200 lines, 4 uniform `flat-square` badges, verified `/docs/` deep links, explicit rollback scope, and Verify & Clean Uninstall).
- **Shipped in `v6.1.0`:**
  - **Interactive Rollback & Snooze Parity + Ownership Guards:** Interactive runs share `buildRollbackHooks` (formula Cellar + pure-`.app` APFS CoW across `/Applications`, `~/Applications`, and quoted `HOMEBREW_CASK_OPTS --appdir`), pure-Go `LC_RPATH` Mach-O dylib verification (scoped `/usr/lib/swift/libswift*.dylib` exemption), TCC-free `/usr/bin/codesign -dv` `TeamIdentifier` + `CFBundleIdentifier` change guard with auto-rollback & quarantine, `brewShortToken` + `DetectCurrentFormulaVersion` tapped/`HEAD` formula verification, mutex-serialized `Store.UpdateDaemonState`, and interactive `rules.json` snooze parity (`--include-snoozed`).
  - **Brew Intelligence & Corporate Survival Kit:** Zero-network `depends_on :macos` guard (Sequoia 15 / Tahoe 26 / Golden Gate 27), optional `defer_major_casks`, `--greedy-auto-updates` default, Workbrew wrapper precedence (`HOMEBREW_FORCE_BREW_WRAPPER` / `/opt/workbrew/bin/brew`), MDM/root-owned `.app` auto-protection, kind-aware SHA256/Cloudflare-403/GitHub-403/`ghcr.io` error triage (`brew_errors.go`), and 13-check `doctor` (`$PATH` shadowing, zero-network-when-idle read-only corporate TLS/Proxy diagnostics, Workbrew/MDM, Intel Brew coexistence).
  - **Depth-2 Apps, Rosetta, `mas` v4, CLT, Webhooks & Automation:** Depth-2 `/Applications` & `~/Applications` scan with deduplication & honest `UpdateSource`, `audit --deep` `RosettaGoTools` + ARM64 cask migration hints, zero-fork unified `macup pin --list/--app/--go/--mas`, `mas` v4 error triage + `ignore_mas`, copyable `sudo softwareupdate -i "<label>"` + `BSI`/`CLT` tags + opt-in rebootless `install_macos_clt`, `$GOBIN` undo hints, wired `StallTimeout` (`0` disables, silent installers excluded), DNS-validated SSRF-safe webhook format presets (`auto`/`json`/`slack`/`discord`/`ntfy`/`pushover` with Pushover host-lock & Slack/Discord/Pushover secret redaction), `CustomStep` `requires`/`interval`, live Settings → LaunchAgent sync, `macup check --exit-code` (preserves `pending.json`), frozen `macup status --json` (`schema_version: 2`) + hardened SwiftBar/SketchyBar/Raycast integrations (`docs/integrations/`).
  - **UI/UX v6.1 Integration:** Strictly 7 tabs with global `D` Doctor overlay (pinned header/bounded scroll), 1-cell `Blocked` icon, security-rollback Tab 3 Attention (`team-id!`, `sha256!`, `http 403`, `macOS XX+`, `BSI`, `CLT`, `mdm`, `[b]` rollback, danger `[r]`, zero dead `[u]`), responsive 5/4/3-col Tab 6 Apps with MDM lock & 1-line Selected App Inspector, and zero-row-overhead Live DAG slowest-first fetch elapsed timer (`>10s`, amber `>=30s`).
- **Included in Public `v6.0.0`:**
  - Autonomous Autopilot Engine, TCC-free macOS guards, pure-Go `internal/plist`, `CellarGraph`, `FeedCache`/`PrefetchPlan`, APFS CoW + Homebrew 7 Cellar offline rollback, health gates & 3-strike quarantine, Preferences & Theme Studio (6 adaptive themes), 3-tier iconography, and full mouse/trackpad TUI (`37786e0`, `4e19511`).
  - **Smart Context-Aware Footers** & **NEON DAG // SECRET ARCADE 2.0** with smooth 30 FPS sub-column velocity glide steering, mouse click/drag piloting, `f` auto-fire toggle, responsive arena up to `92×34`, Boss Waves, and universal 5× brand emblem unlock (`7cc2e86`, `a7a4712`).
  - **Full Pre-Public OWASP & macOS AppSec Hardening Pass** (`7aba811`, `4218c3a`) with 7 cross-package `security_test.go` suites, SHA-pinned CI/Release/Pages workflows, and `gofmt` CI gate.
  - **GitHub Pages Responsive Landing Page, Upgraded macOS App Icon, SEO/GEO Package & `README.md` Overhaul** (`bfab332`, `ad5b13c`, plus navbar Star CTA & `320px–1920px` responsive polish).
- **Local-Only Folder (`Note/`):** Strictly gitignored (`.gitignore`). Holds local marketing copy and Retina 2× preview archives (`Note/previews/v4.1/`, `v5.1/`, `v5.2-mockup/`, `v6.0/`). **Never `git add Note/`.**

---

## 2. Architecture Map

```text
cmd/macup/               CLI entrypoint & subcommands:
                         main, run, autopilot, rollback, rollback_hooks, settings, status,
                         schedule, daemon, doctor, diff, audit, adopt, pin, snapshot, init,
                         icons, touchid, completion, exec_actions (+ _test)
docs/                    GitHub Pages unified 3-page site: responsive single-viewport landing
                         page (index.html, styles.css, app.js — 320px–1920px, navbar Star CTA,
                         touch swipe & mobile lightbox dock), editorial interactive Docs
                         (docs/index.html, docs.css, docs.js — canvas-first 6-chapter Guide +
                         4-tab Reference Workbench, zero-dependency real-terminal syntax
                         highlighter, tokenized search with auto-opening <details>/tabs), and
                         matching editorial Changelog (changelog/index.html, changelog.css,
                         changelog.js — syntax-colored upgrade pill, category filters,
                         Highlights + auto-opening release drawers), upgraded macOS squircle
                         app icon (favicon.svg, icon-512.png, apple-touch-icon.png), 1200x630
                         og-image.png, SEO/GEO files (robots.txt, sitemap.xml, llms.txt,
                         site.webmanifest, .nojekyll), Retina README preview screenshots
                         (preview*.png), and zero-RAM menu-bar integration scripts
                         (docs/integrations/: SwiftBar, SketchyBar, Raycast)
.github/                 Node 24 SHA-pinned workflows with top-level permissions: {} — CI +
                         govulncheck (ci.yml), GoReleaser + SLSA provenance (release.yml),
                         split build+deploy Pages (pages.yml), CodeQL Go SAST (codeql.yml),
                         OpenSSF Scorecard (scorecard.yml), dependabot.yml, PR template, and
                         structured ISSUE_TEMPLATE forms (bug_report.yml, feature_request.yml,
                         config.yml)
internal/
  automate/              TCC-free parallel SystemContext guards (~15ms), launchd manager
                         (dev.macup.agent), explainable RiskTier/[]RiskTag policy engine,
                         opportunistic 5m app-quit pure-.app APFS CoW apply, zero-spam
                         notifications (quiet hours + SHA-256 dedup), post-apply health
                         gates (Mach-O dylib + 3s smoke + codesign), Cellar/CoW rollback
                         & 3-strike quarantine
  config/                TOML config loader, defaults, env overrides, section-aware atomic
                         TOML writers (theme, brand_icon, icons, density, width, schedule,
                         ignore_casks, ignore_apps)
  engine/                EWMA (alpha=0.45) + b-level Critical-Path DAG scheduler,
                         fail-closed Step.Autonomy (InteractiveOnly=0 / IdleOnly=1 / Safe=2),
                         transient retry runner (RunCmdSmart)
  plist/                 Pure-Go binary (bplist00) + XML plist parser with selective subtree
                         filtering & DAG-bomb node/byte/cycle budgets (+ security_test.go)
  providers/             Update providers (Homebrew 7 JWS + legacy fallback, CellarGraph,
                         FeedCache + PrefetchPlan handoff, 4-tier app audit incl. Electron
                         & Sparkle, SSRF DNS-validated HTTPS client & token/GOPRIVATE
                         validators in security.go, zero-fork Node/Go/pnpm/yarn/gh/asdf/
                         shell-plugins/tmux, generic Docker/OrbStack/Colima/Rancher/Podman,
                         age+size-gated housekeeping, Rosetta x86_64 app & Go binary detection)
  runner/                Subprocess runner (absolute-PATH LookPath, 4 MiB output caps),
                         atomic Touch ID-first sudo manager, expanded log/hook/webhook secret
                         redactor, HTTPS-only webhook & lifecycle hooks (+ security_test.go)
  state/                 Kernel syscall.Flock single-instance locking (0700/0600, O_NOFOLLOW),
                         CalVer-safe semver risk classifier, rules.json (snooze/auto-policy/
                         quarantine), daemon-state.json, plan.json, rollbacks/, snapshots/
                         & history (+ security_test.go)
  ui/                    Unified Bubble Tea shell: Step Picker (-i), Live DAG (+ wide split
                         inspector), 7-Tab Report, Autopilot Control Plane (macup autopilot/P),
                         Rollback Inspector (b), Preferences & Theme Studio (macup settings/S),
                         6 background-adaptive WCAG themes (iTerm2 plist + OSC 11), 3-tier
                         icons (v2+v3 Nerd / Unicode / ASCII), smart context-aware footers,
                         CWE-150 terminal/Markdown sanitizers, full mouse/trackpad support,
                         and NEON DAG // SECRET ARCADE 2.0 (+ security_test.go)
```

---

## 3. Non-Negotiable Engineering Invariants

1. **File Size Hygiene:** Keep every `.go` source file strictly **under 1,000 LOC**. Split cohesive concerns before crossing the threshold.
2. **Minimal Dependency Footprint:** Do **not** add new external `go.mod` dependencies without explicit owner sign-off (keep standard library first; current direct deps are limited to Bubble Tea, Bubbles, Lipgloss, `x/ansi`, `BurntSushi/toml`, and `golang.org/x/term`).
3. **Atomic Apple Silicon Installs:** Always install locally via `make install` (builds `bin/macup` with `-ldflags` Commit/BuildDate, copies to `~/.local/bin/macup.tmp`, `chmod 755`, then `mv -f`). Never overwrite `~/.local/bin/macup` in place or macOS AMFI code-signature cache invalidation can kill it with `SIGKILL` (exit 137).
4. **Pure 7-Bit ASCII `--plain` Contract:** `--plain` output must contain zero ANSI escape sequences and zero non-ASCII bytes (`> 0x7F`).
5. **Universal Nerd Font v2 + v3 1-Cell Glyphs:** Every Nerd Font glyph must render in **both** Nerd Font v2 (`MesloLGS NF`) and Nerd Font v3 (`Symbols Nerd Font Mono`), and every 1-cell icon slot (including Unicode fallbacks) must satisfy `lipgloss.Width(g) == 1` (never use 2-cell emojis like `⚡` in 1-cell slots; use `↯` U+21AF).
6. **TCC-Free macOS Probes Only:** Background guards must never trigger macOS privacy/TCC prompts (no reading `~/Library/Calendars`, no Screen Recording capture, no Full Disk Access scans, no `WatchPaths` LaunchAgent storms). Use `pmset`, `ipconfig getsummary`, `scutil --nwi`, `ioreg`, `kern.waketime`, `vm.loadavg`, `syscall.Statfs`, and `ps -axo comm=`.
7. **Fail-Closed `Step.Autonomy`:** New steps default to `InteractiveOnly` (`0`) so autonomous background runs can never accidentally launch GUI apps, Docker/OrbStack daemons, or destructive cleanups unless explicitly opted into `IdleOnly` (`1`) or `Safe` (`2`).
8. **Zero Real-HOME Mutations in Tests:** Unit and integration tests must isolate config, state, cache, and LaunchAgent paths inside `t.TempDir()` and stub network clients — never write to real `~/.config/macup`, `~/.local/share/macup`, or `~/Library/LaunchAgents`.
9. **Smart Context-Aware Footers:** Every footer in `internal/ui/report_chrome.go`, `settings.go`, and `autopilot_tui.go` must advertise **only** keybindings that actually function on the active tab/overlay, focused row, and live state (no dead keys). Keep `TestSmartContextAwareFooters` in `internal/ui/v5_test.go` up to date whenever adding or changing keybindings.
10. **Strict Log Redaction & Safe Subprocess Invocation:** Preserve expanded secret scrubbing in `internal/runner/redact.go` across logs, DAG notes/headlines/errors, and webhooks; pin SIP Apple binaries by absolute path (`/usr/bin/sudo`, `/usr/bin/osascript`, `/bin/launchctl`, `/usr/bin/codesign`, etc.); always pass `--` before `osascript` `argv` and package/path operands (`brew`, `/bin/cp`, `codesign`, `go install`, `open`); never interpolate Go strings into `bash -c` (use POSIX `"$1"` positional args); and keep `LookPath` restricted to absolute `PATH` directories (no CWD hijacking).
11. **Filesystem, SSRF & Parser Safety:** Keep local config/state/log directories `0700` and files `0600` (`0444 root:wheel` for `/etc/pam.d/sudo_local`), enforce `O_NOFOLLOW` / `EvalSymlinks` containment checks on locks, logs, CoW backups, and rollbacks, preserve `bplist00`/XML node/byte/cycle budgets and Mach-O size caps, and route external feeds/webhooks exclusively through SSRF-validated public-HTTPS clients (`internal/providers/security.go`).
12. **Terminal/Markdown Sanitization & Supply-Chain Hygiene:** Strip ANSI/CSI/OSC/C0/C1 control sequences unconditionally on untrusted text (`SanitizeText`, `OSCLink`), escape Markdown exports (`EscapeMarkdown`/`EscapeMarkdownCell`), keep all `.go` files `gofmt`-clean, and keep all GitHub Actions pinned by immutable 40-char commit SHA with `persist-credentials: false` and test/completion steps isolated from release tokens.

---

## 4. Major Milestones Shipped

- **v4.0.0 – v4.1.0:** Go rewrite, DAG-parallel orchestrator, native Bubble Tea Step Picker (`macup -i`), 7-Tab Report, Fuzzy Command Palette (`:`), Touch ID sudo, Sparkle audit & adoption, `doctor`, `diff`, `config edit`, Zsh completion.
- **v5.0.0:** ETag Node/nvm & Go proxy fast-paths, Homebrew 7 JWS catalog reader, LPT DAG scheduling, running-app cask deferral, semver `MAJOR` badges, `pin`/`unpin`, `launchd` background schedule, `audit --deep`, `snapshot diff`, lifecycle hooks/webhooks.
- **v6.1.1 ("Supply-Chain Hardening, Web Portal & Polish", `2026-12-01`):**
  - Added safe `macup touchid --disable` (`runner.DisableTouchID`, `BuildDisabledSudoLocalContent`, CLI/help/completions + isolated tests), switched CI & Release to latest patched Go `1.26.x` (`go1.26.11`, eliminating 28 `go1.26.0` stdlib CVEs caught by `govulncheck`), added SLSA Level 3 Build Provenance (`actions/attest-build-provenance`), CodeQL Go SAST, OpenSSF Scorecard (`7.1+/10` with 11 `10/10` checks), Go native fuzz tests (`FuzzParsePlist`, `FuzzSanitizeText`), `.github/dependabot.yml` (merged PR `#1`), split `pages.yml` (`build`+`deploy`) with top-level `permissions: {}` and Node 24 SHA-pinned actions, enabled Discussions / Secret Scanning / Push Protection / solo-friendly `main` branch protection, reached `100%` Community Health (`CODE_OF_CONDUCT.md`, PR template, issue config), enabled Ed25519 SSH `Verified` commit & tag signing, shipped the unified 3-page GitHub Pages portal (`/` · `/docs/` · `/changelog/`) with SRI-pinned cookie-free GoatCounter (`macup.goatcounter.com`), launched private daily GitHub traffic archiving (`HMarzban/macup-analytics`), and streamlined `README.md` via a 2-specialist review.
- **v6.1.0 ("Trust, Craft & Corporate-Ready", `2026-11-30`):**
  - Full interactive rollback + snooze parity (`buildRollbackHooks`, pure-Go `LC_RPATH`, TCC-free `/usr/bin/codesign -dv` `TeamIdentifier` + `CFBundleIdentifier` continuity guard, `--include-snoozed`), corporate survival kit (zero-network `depends_on :macos`, Workbrew precedence, MDM/root-owned `.app` auto-protection, structured Brew/`mas` v4 error triage, 13-check `doctor`), depth-2 `/Applications` & `~/Applications` scan, `RosettaGoTools` + ARM64 migration hints, unified `macup pin --list/--app/--go/--mas`, `BSI`/`CLT` + opt-in `install_macos_clt`, `StallTimeout`, SSRF-hardened webhook presets (`auto`/`json`/`slack`/`discord`/`ntfy`/`pushover`), `CustomStep` `requires`/`interval`, live Settings → LaunchAgent sync, `macup check --exit-code`, frozen `macup status --json` (`schema_version: 2`) + SwiftBar/SketchyBar/Raycast menu-bar scripts (`docs/integrations/`), global `D` Doctor overlay, security-rollback Tab 3 Attention, responsive Tab 6 Apps Inspector, and a full 3-specialist Advisory Review Board audit & hardening pass with 5 dedicated `v61_test.go` regression suites.
- **v6.0.0 Public Launch (`37786e0` → public `v6.0.0`):**
  - Full **Autopilot Engine** (18 background reliability/speed/safety fixes, TCC-free `SystemContext` guards, pure-Go `internal/plist`, `debug/buildinfo`, `CellarGraph`, `FeedCache` + `plan.json` handoff, explainable `RiskTier`/`[]RiskTag` + `--explain`, 5m app-quit APFS CoW pure-`.app` apply, offline Homebrew 7 Cellar rollback + health gates + 3-strike quarantine, zero-spam notifications, `<1ms` split `macup status [--greeting|--prompt]`).
  - **Autopilot Control Plane (`macup autopilot` / `P`)**, **Rollback Inspector (`macup rollback` / `b`)**, collision-free 1-key **Smart Rules** (`z`/`Z`, `t`, `p`, `U`, `m`), **Smart Context-Aware Footers**, **Preferences & Theme Studio (`macup settings` / `S`)** with 6 background-adaptive WCAG themes, 6 custom brand icons, 3-tier universal iconography (`macup icons`), mouse/trackpad support, multi-shell completions (`zsh`/`bash`/`fish`), and **NEON DAG // SECRET ARCADE 2.0** (30 FPS smooth glide steering, mouse drag piloting, `f` auto-fire, responsive arena up to `92×34`, Boss Waves, universal 5× brand emblem unlock).
  - **Full Pre-Public OWASP & macOS AppSec Hardening Pass (`7aba811`, `4218c3a`):** Eliminated Bash `compgen -W` injection, added `--` option terminators (`osascript`, `brew`, `cp`, `codesign`, `go install`, `open`), fixed `bash -c` positional args (`nvm`/`final`/`housekeeping`), eliminated CWD `LookPath` hijacking, pinned SIP system binary paths, hardened `sudo_local` atomic `0444` write & `0700`/`0600` state/config/log perms + `O_NOFOLLOW` symlink checks, fixed `github_pat_` redaction + expanded secret patterns, added SSRF DNS-validated HTTPS client & `GOPRIVATE`/`GONOPROXY` segment matching, added `bplist00`/XML DAG-bomb & recursion caps, added unconditional CWE-150 terminal escape stripping + Markdown escaping, pinned CI/Release/Pages Actions by SHA + separated tests from release tokens, added `gofmt` CI gate, and added 7 cross-package `security_test.go` regression suites.
  - **GitHub Pages Responsive Landing Page, Upgraded App Icon, SEO/GEO Package & `README.md` Overhaul (`bfab332`, `ad5b13c` + responsive/Star CTA polish):** Zero-dependency `320px–1920px` splash showcase (`docs/`) live at `https://hmarzban.github.io/macup/` with 42/58 desktop split, centered tablet bento layout, above-the-fold mobile showcase with native-style 4-segment switcher, horizontal swipe navigation, mobile thumb-zone lightbox dock, safe-area insets, dynamic install command overflow fade masks, navbar **Star on GitHub** CTA (auto-hydrating star count once public), upgraded geometric macOS squircle icon (`favicon.svg`, `apple-touch-icon.png`, `icon-512.png`), `1200×630` `og-image.png`, JSON-LD + `robots.txt` + `sitemap.xml` + `llms.txt`, SHA-pinned `.github/workflows/pages.yml`, and restructured `README.md`.

---

## 5. Verification Checklist

Run before every commit:

```zsh
make fmt-check                                  # verify gofmt cleanliness across cmd/ and internal/
make vet                                        # go vet ./...
make test                                       # go test -race -count=1 ./...
node --check docs/app.js docs/changelog.js docs/docs.js # syntax-check Pages scripts (bump ?v= in docs/*.html on CSS/JS edits)
wc -l cmd/macup/*.go internal/*/*.go | sort -n  # verify every .go file < 1,000 LOC
make install && ~/.local/bin/macup --version    # atomic Apple Silicon install + provenance check
git status --short                              # confirm clean tree & Note/ stays untracked
```
