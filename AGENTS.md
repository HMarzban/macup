# AGENTS.md — `macup` Engineering Memory & Handoff Guide

This file is the canonical project memory for engineers and AI agents working on `macup` (`github.com/HMarzban/macup`). Read this before making architectural, UI, daemon, or release changes.

---

## 1. Current State & Release Status (as of 2026-11-29)

- **Language / Toolchain:** Go `1.26.0` (`module github.com/HMarzban/macup`), macOS (`arm64` & `amd64`).
- **Public Launch Release:** `v6.0.0` (published publicly on `https://github.com/HMarzban/macup`, with GitHub Pages live at `https://hmarzban.github.io/macup/`, GoReleaser v2 universal macOS binary `macup-v6.0.0-darwin-all.tar.gz`, SHA-256 `checksums.txt`, Zsh/Bash/Fish completions, and `Casks/macup.rb` published to `https://github.com/HMarzban/homebrew-tap`).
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
                         main, run, autopilot, rollback, settings, status, schedule,
                         daemon, doctor, diff, audit, adopt, pin, snapshot, init,
                         icons, touchid, completion, exec_actions (+ _test)
docs/                    GitHub Pages responsive single-viewport landing page (index.html,
                         styles.css, app.js — 320px–1920px, navbar Star CTA, touch swipe &
                         mobile lightbox dock), upgraded macOS squircle app icon (favicon.svg,
                         icon-512.png, apple-touch-icon.png), 1200x630 og-image.png, SEO/GEO
                         files (robots.txt, sitemap.xml, llms.txt, site.webmanifest, .nojekyll),
                         and Retina README preview screenshots (preview*.png)
.github/workflows/       SHA-pinned CI (ci.yml), GoReleaser release (release.yml), and
                         GitHub Pages deployment (pages.yml)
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
node --check docs/app.js                        # syntax-check GitHub Pages landing page script (bump ?v= in docs/index.html when changing CSS/JS)
wc -l cmd/macup/*.go internal/*/*.go | sort -n  # verify every .go file < 1,000 LOC
make install && ~/.local/bin/macup --version    # atomic Apple Silicon install + provenance check
git status --short                              # confirm clean tree & Note/ stays untracked
```
