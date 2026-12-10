# AGENTS.md — `macup` Engineering Memory & Handoff Guide

Canonical project memory for engineers and AI agents working on `macup` (`github.com/HMarzban/macup`). Kept strictly under Antigravity's 24 KB rule cap so all Invariants, Checklists, and Review Lenses stay in context (see `CHANGELOG.md` for release history and `CONTEXT.md` for canonical domain glossary).

---

## 1. Current State & Release Status (as of 2026-12-10)

- **Language / Toolchain:** Go `1.26.0` minimum in `go.mod` (`module github.com/HMarzban/macup`); CI/Release compile on latest patched Go `1.26.x` with `GOTOOLCHAIN: local`, macOS (`arm64` & `amd64`).
- **Latest Public Release:** `v6.2.0` (`2026-12-06`) at `https://github.com/HMarzban/macup` and `https://hmarzban.github.io/macup/`.
- **Shipped in `v6.2.0`:**
  - **65 Providers & Autonomy Matrix:** 22 core + 43 zero-fork auto-detected ecosystems locked to `12 Safe / 29 IdleOnly / 24 InteractiveOnly` (`autonomy_matrix_test.go`), `claude-code` 3-way precedence (works without Brew), Tarjan cycle detection, dynamic `WaitForFormulae`/`WaitForAnyOutdatedCask`, `15m` SafeMode `Step.Timeout`, 4-tier `--only` group aliases, and `macup providers [--active]`.
  - **Flaky-Network Resilience & Corporate Hardening:** TCC-free `scutil --nwi` route check, captive-portal detection, hard-deny-first retries (`retry.go`), single-flight `NetworkGate` (`45s`/`15s`/`0s`), two-pass `runBrewFetchPool`, `WithTransientFailure` quarantine protection, themed pre-flight offline countdown, `0700` `PrepareNeutralWorkDir`, Darwin `SSL_CERT_FILE` CA trust, proxy-aware SSRF client (`CloseIdleConnections()` implemented), live `scutil --proxy` + PAC check in `doctor` Check #13, `0600` zero-secret LaunchAgent + `CaptureLaunchdEnv` allowlist, and redact-before-truncate scrubbing.
  - **Native Notifications, Adoption UX & Website:** Ad-hoc signed `~/Library/Application Support/macup/macup.app` (`AppIcon.icns`, `macup://` deeplinks, `macup notify`, `macup open`, `macup report --tab`, fixed `lsregister -f` without `--`); source-level disabled/MDM/`.pkg`-only cask exclusion; `.appex`/`XPCServices`-safe process detection; single-fork zero-TCC `quitAppAndVerify` with ancestor terminal/IDE guard and alternate self-updater path fail-closed check; global `x` / `x run` relaunch; `macup -i` live `/` filter; symmetric Dark/Light previews + interactive notification preview + `jq`/JXA menu-bar scripts (`docs/integrations/*.sh`); and `make loc-check` (`< 1,000` LOC per `.go` file).
  - **APFS CoW, Cask/Gatekeeper, Identity Matching & Pre-Release Red-Team Hardening:** Strict local writable APFS checks (`CheckCoWVolumes`/`CheckCoWPathReadiness` verifying `Fsid`, `Fstypename == "apfs"`, `MNT_LOCAL`, `!MNT_RDONLY`); stage-first hidden-sibling cask restores (`renameFn` fault-injected, unconditional `-Rp` fallback, retryable `"failed"` snapshots protected in `ProtectedRollbackFormulae`, `3m` rollback timeout, `context.WithoutCancel`); `EXDEV`-only `-Rp` cross-FS moves; immediate `StagedCasks` eviction on vanished/ineligible/post-preflight snapshot failures (`ErrCoWUnavailable` = 0 strikes); **Bundle-ID-first app-to-cask identity matching (`brew_cask_identity.go`)** indexing `KnownBundleIDs` from `:uninstall :quit` + `:zap` Preferences/SavedState across Brew7 & legacy JWS catalogs, requiring exact target `.app` filename agreement for in-place `--adopt` (preventing duplicates on `target:`-renamed casks like `telegram-desktop` & `cleanmymac`), disambiguating colliding `.app` names by `CFBundleIdentifier`, refusing Bundle ID contradictions or ambiguous editions, and enforcing upfront refusal before quitting/adopting/fetching/upgrading across `apps-audit`, `audit --deep`, `adopt`, `brew-upgrade`, `FlushCached`, and `daemon`; `--appdir` preservation on adoption + authoritative `ResolveInstalledCaskPath` (Caskroom symlink + `.metadata/config.json`); on-disk `Info.plist` downgrade guard (`state.IsOnDiskAtOrNewer`) + per-cask live running re-checks; timeout- and `Ctrl+C`-safe 25s `codesign --verify` + regression-only `/usr/sbin/spctl --assess --type execute --` + `RefreshLaunchServices`; CoW rollback hooks + version-aware fail-closed quarantine + `.app` suffix dedup on cached upgrades (`[u]`/`[U]`/`FlushCached`); locked + auto-snoozed manual cask rollbacks; `[r]` one-shot vendor-transfer override; CoW-backed same-`.app` cask migrations; tightened `PureAppSafe` (single `.app`, no `binary`/`uninstall trash:`) + `zap` ignored for sudo; App Management `EPERM` triage; staged-cache cleanup, core-catalog Cellar/Caskroom filtering (prevents Homebrew 7 `UntrustedTapError` aborts), dry-run `"would free approximately"` parsing & Caskroom child mtime fingerprint fixes; read-only broken Caskroom/CLI/Dock hygiene in `audit --deep` & `doctor` Check #9 (still 13 checks, skipping TCC folders `Desktop`/`Documents`/`Downloads`/`CloudStorage`/`Mobile Documents`); `.goreleaser.yaml` `xattr -dr`; Zsh `$funcstack[1]` autoload guard; clean `--md` stdout & side-effect-free `check --exit-code`; fresh-install `status --json` `"Not checked yet"`; `icons --mode`; pure-ASCII `--plain` sudo prompt; and CI/Release `GOTOOLCHAIN: local` + `go version -m` (`lipo -thin arm64`) + release-tag `govulncheck`.
- **Distribution Channels & Upstream PRs (as of 2026-12-10):**
  - **Live:** Homebrew Cask (`brew install HMarzban/tap/macup` via `HMarzban/homebrew-tap`), **`aqua` & `mise`** (`aquaproj/aqua-registry#65432` merged `2026-12-08`: `aqua g -i HMarzban/macup` / `mise use -g aqua:HMarzban/macup`), `go install github.com/HMarzban/macup/cmd/macup@latest` (`pkg.go.dev`), GitHub Releases (SLSA L3), and GitHub Pages (`/` · `/docs/` · `/changelog/`).
  - **Open Upstream PRs:** MacPorts (`macports/macports-ports#37622`, `sysutils/macup/Portfile`, opened `2026-12-10`; fork `portindex` parsed `sysutils/macup` cleanly on `macos-15`/`macos-26`) and `toolleeo/awesome-cli-apps-in-a-csv#742`. Curated lists already merged: `jaywcjlove/awesome-mac#5217`, `serhii-londar/open-source-mac-os-apps#2694`.
  - **Implemented Locally for `v6.3.0` (Not Tagged/Released Yet):** (1) **Security Priority Triage** (`brew_vulns.go` scoped `brew vulns --fix-available --json` with isolated stdout/stderr `cappedResetWriter`, `sofa.go` Apple SOFA v2 4h ETag/7d stale cache + RSR `compareMacOSVersion`, `check_security_advisories`/`MACUP_CHECK_SECURITY`, `status --json` v2 additive security counts/object, `FilterUnsnoozedActionable` KEV/CVE escalation respecting `[z]` snooze, Tab 3 `report_security.go` zero-duplicate merge + Unified Severity Ladder + live `ResolvedInRun` & `pending.json` sync), (2) **On-Demand Release Notes (`n` Modal)** (`htmltext.go`, `releasenotes.go`, `releasenotes_atom.go`, `report_notes_modal.go`, Brew 7 `firstJSONString` `url_args`, Sparkle multi-locale + GitHub `releases.atom` `(old, new]` matcher, 24h `flock` cache, 0ms normal-run overhead, 3 fuzzers), and (3) **AppSec Hardening** (`pending.json` `0600`, NAT64 SSRF block, 2-layer `readBoundedHTTPBody`, `ReadOnlyCache` on `check --exit-code`, `U+2028`/Bidi sanitization).
  - **Queued for `v6.2.1` (Not Shipped Yet — Never Claim as Live):** Dependabot PR `#2` (3 Go dep updates, CI green), plus the 3-phase `ENOSPC` negative-control & recovery test (`@diskbee` Dev.to feedback) paired with 3 verified Bucket A fixes in `internal/automate/`: (1) inherit `os.MkdirTemp`'s random suffix into `RollbackRecord.ID` (`rollback.go`) so snapshot/manifest IDs stay distinct within 1ms, (2) clear pre-recovery quarantine strikes on verified clean apply (`daemon.go`), and (3) guard same-tick re-staging on scan ticks and tighten `isCloneUnsupportedOutput` (`rollback.go`) so `ENOSPC` is never misclassified as structural `ErrCoWUnavailable` (plus optional Bucket B items: `FreeDiskKiB == 0` guard in `guard.go`/`store.go` and cross-process `daemon-state.json` locking).
- **Local-Only Folder (`Note/`):** Strictly gitignored (`.gitignore`). Holds local marketing logs (`Note/README.md`), launch/HN copy (`Note/launch-kit.md`), X threads (`Note/x-story-pack-v620.md`), `v6.2.0` packaging recipes (`Note/recipes/`), and Retina preview archives. **Never `git add Note/`.**

---

## 2. Architecture Map

```text
cmd/macup/               CLI entrypoint & subcommands:
                         main, cli, help, autopilot, rollback, rollback_hooks, settings, status,
                         schedule, daemon, doctor, diff, commands_apps (audit/adopt/pin/snapshot),
                         commands_info (list/providers/history/report/config/touchid), init, icons,
                         notify_open (notify/open), completion, exec_actions, exec_actions_adopt,
                         exec_actions_autopilot (+ preflight_test, cli_providers_test,
                         ecosystems_catalog_test, notify_open_test, exec_actions_adopt_test,
                         cask_reliability_test, v61_test)
docs/                    GitHub Pages 3-page site: landing page (index.html, styles.css, app.js),
                         interactive Docs (docs/index.html, docs.css, docs.js), editorial Changelog
                         (changelog/index.html, changelog.css, changelog.js), app icons, og-image.png,
                         SEO/GEO (robots.txt, sitemap.xml, llms.txt), Retina preview*.png pairs, and
                         zero-RAM menu-bar scripts (docs/integrations/: SwiftBar, SketchyBar, Raycast)
.github/                 Node 24 SHA-pinned workflows with permissions: {} and GOTOOLCHAIN: local —
                         ci.yml, release.yml (GoReleaser + govulncheck + thinned go version -m + SLSA),
                         pages.yml, codeql.yml, scorecard.yml, dependabot.yml, issue/PR templates
internal/
  automate/              TCC-free SystemContext guards (~15ms), scutil proxy/PAC (proxy.go), launchd
                         manager (dev.macup.agent, 0600 plist + allowlist), RiskTier policy engine,
                         app-quit APFS CoW apply (CheckCoWVolumes, ResolveInstalledCaskPath,
                         ErrCoWUnavailable), macup.app notifier (notifier_app.go, AppIcon.icns,
                         macup:// deeplinks), health gates (Mach-O LC_RPATH + 3s smoke + codesign +
                         regression-only spctl + TeamID/BundleID), stage-first rollback & quarantine
  config/                TOML config loader, defaults (update_macports=false, CustomStep.Dir), env
                         overrides, section-aware atomic TOML writers
  engine/                EWMA + Critical-Path DAG scheduler, dynamic WaitForFormulae/WaitForCask,
                         Tarjan cycle detection, Step.Timeout, fail-closed Step.Autonomy, ANSI-first
                         redaction, hard-deny-first retry.go & single-flight NetworkGate
  plist/                 Pure-Go binary (bplist00) + XML plist parser with DAG-bomb/recursion caps
  providers/             65 update providers (ecosystems_*.go, brew_*.go, brew_cask_identity.go,
                         brew_vulns.go, sofa.go, htmltext.go, releasenotes*.go, fast_versions.go,
                         toolchains*.go, shell_editors.go, system.go, apps*.go, housekeeping.go,
                         hygiene.go, prefetch.go, final.go): Brew 7 JWS, CellarGraph, FeedCache +
                         PrefetchPlan, 4-tier app audit, Bundle-ID-first cask matching, .appex/XPC
                         guard, SSRF HTTPS client, brew vulns + SOFA v2, on-demand release notes
  runner/                Subprocess runner (absolute-PATH LookPath, 0700 neutral CWD, ShellQuote,
                         Setpgid kill, SeparateStreams cappedResetWriter, 4 MiB caps), netroute.go,
                         corporate CA + proxy-aware SSRF HTTP client (tls.go + NAT64), Touch ID,
                         <=15-regex redact-before-truncate redactor, HTTPS-only webhooks
  state/                 Flock single-instance locking (0700/0600, O_NOFOLLOW), CalVer-safe risk &
                         on-disk version comparison (risk.go), security.go, releasenotes.go,
                         rules.json, daemon-state.json, plan.json, rollbacks/, snapshots/ & history
  ui/                    Unified Bubble Tea shell: Step Picker (-i), Live DAG, 7-Tab Report
                         (report_{actions,adopt,apps,attention_view,chrome,digest,history,keys,mouse,
                         notes_modal,rules,security,tui,views}.go), Autopilot (P), Rollback (b),
                         Settings (S), Doctor (D), 6 adaptive themes, 1-cell icons, CWE-150 sanitizers
```

---

## 3. Non-Negotiable Engineering Invariants

1. **File Size Hygiene:** Keep every `.go` source file strictly **under 1,000 LOC**. Split cohesive concerns before crossing the threshold.
2. **Minimal Dependency Footprint:** Do **not** add new external `go.mod` dependencies without explicit owner sign-off (keep standard library first; direct deps limited to Bubble Tea, Bubbles, Lipgloss, `x/ansi`, `BurntSushi/toml`, `golang.org/x/term`).
3. **Atomic Apple Silicon Installs:** Always install locally via `make install` (`bin/macup` -> `~/.local/bin/macup.tmp` -> `chmod 755` -> `mv -f`). Never overwrite `~/.local/bin/macup` in place or macOS AMFI code-signature invalidation kills it with `SIGKILL` (exit 137).
4. **Pure 7-Bit ASCII `--plain` Contract:** `--plain` output must contain zero ANSI escape sequences and zero non-ASCII bytes (`> 0x7F`).
5. **Universal Nerd Font v2 + v3 1-Cell Glyphs:** Every Nerd Font glyph must render in **both** v2 (`MesloLGS NF`) and v3 (`Symbols Nerd Font Mono`), and every 1-cell icon slot (including Unicode fallbacks) must satisfy `lipgloss.Width(g) == 1` (use `↯` U+21AF, never 2-cell emojis).
6. **TCC-Free macOS Probes Only:** Never trigger macOS privacy/TCC prompts (no `os.Stat`/scans on `~/Downloads`, `~/Desktop`, `~/Documents`, `~/Library/CloudStorage`, `~/Library/Mobile Documents`, `~/Library/Calendars`, `TCC.db`, Screen Recording, FDA, or dummy writes into `.app` bundles). Use `pmset`, `ipconfig getsummary`, `scutil --nwi`, `ioreg`, `kern.waketime`, `vm.loadavg`, `syscall.Statfs`, and `ps -axo comm=`.
7. **Fail-Closed `Step.Autonomy`:** New steps default to `InteractiveOnly` (`0`) so background runs never launch GUI apps, container engines, or destructive cleanups unless explicitly marked `IdleOnly` (`1`) or `Safe` (`2`).
8. **Zero Real-HOME Mutations in Tests:** Tests must isolate config, state, cache, and LaunchAgent paths in `t.TempDir()` and stub network clients — never write to real `~/.config/macup`, `~/.local/share/macup`, or `~/Library/LaunchAgents`.
9. **Smart Context-Aware Footers:** Footers in `internal/ui/report_chrome.go`, `settings.go`, and `autopilot_tui.go` must advertise **only** functional keybindings for the active tab/row/state (keep `TestSmartContextAwareFooters` updated).
10. **Strict Log Redaction & Safe Subprocess Invocation:** Preserve redact-before-truncate scrubbing (`internal/runner/redact.go`); pin SIP Apple binaries by absolute path; pass `--` before operands (`osascript`, `brew`, `/bin/cp`, `codesign`, `spctl`, `go install`, `open` — note `lsregister` rejects `--`, so validate `IsAbs` + `!HasPrefix("-")`); pass positional `"$1"` args to `bash -c`; restrict `LookPath` to absolute `PATH` dirs.
11. **Filesystem, SSRF & Parser Safety:** Keep local dirs `0700` and files `0600` (`0444 root:wheel` for `/etc/pam.d/sudo_local`), enforce `O_NOFOLLOW`/`EvalSymlinks` containment checks, preserve `bplist00`/XML and Mach-O bounds/regular-file guards, and route external feeds/webhooks through SSRF-validated public-HTTPS clients with `CloseIdleConnections()`.
12. **Terminal/Markdown Sanitization & Supply-Chain Hygiene:** Unconditionally strip ANSI/CSI/OSC/C0/C1 control sequences (`SanitizeText`, `OSCLink`), escape Markdown (`EscapeMarkdown`/`EscapeMarkdownCell`), keep all `.go` files `gofmt`-clean, and pin GitHub Actions by immutable 40-char SHA with `persist-credentials: false`.
13. **Objective, Plain-English Public Copy (Permanent Rule):** User-facing copy (`docs/`, `README.md`, `CHANGELOG.md`, CLI help, TUI) must be objective, concise, and straightforward — concrete facts and numbers, zero hype or leaked internal Go identifiers/syscalls.
14. **Symmetric Dark/Light Terminal Screenshots (Permanent Rule):** Compute preview window CSS width from exact measured `ch` and rendered columns, verify `|left_margin - right_margin| <= 6` Retina px (`<= 3` CSS px) on every PNG, visually inspect, update `w`/`h` in `docs/app.js` and `docs/index.html`, and ship matching Dark + Light pairs.

---

## 4. Major Milestones (Summary — Full History in `CHANGELOG.md`)

- **v4.0.0 – v4.1.0:** Go rewrite, DAG orchestrator, Bubble Tea Step Picker (`-i`), 7-Tab Report, Fuzzy Command Palette (`:`), Touch ID sudo, Sparkle audit/adopt, `doctor`, `diff`, Zsh completion.
- **v5.0.0:** ETag Node/Go fast-paths, Brew 7 JWS catalog, LPT DAG, running-app deferral, `MAJOR` badges, `pin`/`unpin`, `launchd` schedule, `audit --deep`, `snapshot diff`, webhooks.
- **v6.0.0:** Full Autopilot Engine, pure-Go `internal/plist`, `CellarGraph`, `PrefetchPlan`, APFS CoW + Cellar rollback & 3-strike quarantine, Control Plane (`P`), Rollback Inspector (`b`), Smart Rules, Theme Studio (`S`), OWASP/AppSec hardening, GitHub Pages landing site, NEON DAG Arcade 2.0.
- **v6.1.0:** Interactive rollback + snooze parity, `LC_RPATH` + `TeamIdentifier`/`CFBundleIdentifier` guard, Workbrew/MDM protection, `depends_on :macos`, 13-check `doctor` (`D`), depth-2 app audit, Rosetta Go tools, `check --exit-code`, `status --json` v2, menu-bar scripts.
- **v6.1.1:** Safe `touchid --disable`, patched Go `1.26.x` CI/Release (0 CVEs), SLSA L3 provenance, CodeQL, OpenSSF Scorecard, Go fuzz tests, SSH-signed commits/tags, unified 3-page Pages portal (`/` · `/docs/` · `/changelog/`), cookie-free GoatCounter, streamlined `README.md`.
- **v6.2.0 (`2026-12-06`):** 65 providers + 3-tier Autonomy matrix, flaky-network recovery & `NetworkGate`, corporate CA/proxy/PAC/neutral-CWD hardening, native `macup.app` notifications & `macup://` deeplinks, Tab 6/3 adoption & zero-TCC quit/reopen overhaul, APFS CoW + stage-first swap + CI toolchain auditability, full macOS Cask/Gatekeeper/app-lifecycle reliability pass, Bundle-ID-first app-to-cask identity matching & upfront adopt/upgrade guards, and 4-expert pre-release red-team hardening.

---

## 5. Verification & Pre-Release Checklist

Run before every commit:

```zsh
make fmt-check                                  # gofmt cleanliness across cmd/ and internal/
make loc-check                                  # every .go file strictly < 1,000 LOC
make vet                                        # go vet ./...
make test                                       # go test -race -count=1 ./...
node --check docs/app.js docs/changelog.js docs/docs.js # syntax-check Pages JS (bump ?v= on edits)
bash -n docs/integrations/*.sh && shellcheck docs/integrations/*.sh # lint menu-bar scripts
make build && ./bin/macup --version             # local build check (use make install to update ~/.local/bin/macup)
git status --short                              # confirm clean tree & Note/ stays untracked
```

Run before every tagged release (`vX.Y.Z`):

1. **Version & metadata sync:** Bump `internal/config/config.go` (`Version`), `CHANGELOG.md`, `README.md`, `SECURITY.md`, `docs/index.html`, `docs/app.js`, `docs/docs/index.html`, `docs/changelog/index.html` (`?v=` cache-busters & exact DOM counts), `docs/llms.txt`, `docs/sitemap.xml`, and `docs/integrations/*.sh`.
2. **Social card & terminal screenshots:** Refresh `docs/og-image.png` (`1200×630`); when refreshing `docs/preview*.png`, generate Dark + Light pairs enforcing Invariant #14 (`|left - right| <= 6` Retina px), update `w`/`h`, and inspect visually.
3. **Shell completions & `DefaultTOML()`:** Verify `cmd/macup/completion.go` (Zsh autoload `$funcstack[1]` guard, Bash, Fish) and `internal/config/toml_edit.go` cover new commands/flags/keys.
4. **Plain-English copy gate (Invariant #13):** Verify public docs/changelogs for objectivity, brevity, zero leaked internal identifiers, and exact DOM counts/anchors.
5. **Security & release gate:** Run `go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...`, `git diff --check`, commit with SSH signature, push `main` and verify CI + CodeQL + Pages pass before pushing the signed tag `vX.Y.Z`.
6. **Post-release check:** Verify live GitHub Pages, `gh attestation verify` on the release archive, and update local install (`make install` or `brew upgrade --cask macup`).

---

## 6. Recurring Engineering Review Lenses

Apply these lenses whenever touching macOS filesystem ops, casks, background daemons, `doctor`, or CI/Release pipelines:

1. **OS Syscall & Silent-Fallback Lens:** Never rely on `/bin/cp -c` alone (macOS 26+ can silently degrade to full `copyfile(2)`); explicitly verify `Fstypename == "apfs"`, `Fsid`, `MNT_LOCAL`, `!MNT_RDONLY`, and use `EXDEV`-only plain `-Rp` for cross-FS moves.
2. **Crash-Safe Stage-First Swap Lens:** Materialize replacements/restores into a hidden sibling first and perform same-directory `os.Rename` swaps only after exit `0` (with automatic `-Rp` restore fallback on mid-clone error/timeout).
3. **Daemon Bounded-Retry & Fast-Tick Lens:** Separate structural ineligibility (evict from `StagedCasks` with 0 strikes + log line) from transient errors (evict immediately from 15m loop, bound across full scans via 3-strike quarantine) so ineligible items never defeat the ~5ms fast-tick exit.
4. **Read-Only Diagnostic Honesty Lens (`doctor`):** Keep `doctor` 100% read-only on fresh installs (never `MkdirAll`), never walk up unmounted `/Volumes/...` into false-green internal APFS, and report degraded optional safeguards as `StatusWarn`.
5. **End-to-End Build & Release Auditability Lens:** Pin `GOTOOLCHAIN: local`, log `go version` + `go version -m` (thinning fat Mach-O via `lipo -thin arm64`) into workflow summaries, run `govulncheck` on PRs and release tags, and surface `runtime.Version()` in `doctor`.
6. **macOS Cask, Gatekeeper & App-Lifecycle Lens:** Preserve `--appdir` from Caskroom symlinks / `.metadata/config.json` / actual bundle parent; never match `.app` bundles to casks by filename alone (index `:uninstall :quit` + `:zap` Preferences/SavedState Bundle IDs, require exact target `.app` filename for in-place `--adopt`, disambiguate colliding `.app` names by `CFBundleIdentifier`, refuse Bundle ID contradictions or ambiguous editions, and validate identity upfront before adopt/fetch/upgrade); check on-disk `Info.plist` before upgrading `auto_updates` casks; re-check live running state per cask and fail closed on alternate self-updater paths; filter both `Cellar/*` and `Caskroom/*` against the core Homebrew catalog when passing explicit `brew cleanup` targets (prevents Homebrew 7 `UntrustedTapError` aborts); use regression-only `spctl --assess` + timeout-safe `codesign --verify` + `lsregister -f` (no `--`); use `xattr -dr` in `.goreleaser.yaml` postflight; **never** strip `com.apple.quarantine` on user apps, forge `0181 -> 01c1`, mutate `com.apple.dock.plist`, or `os.Stat` TCC-protected folders.
7. **Preflight-to-Commit & Fault-Injection Lens:** Never assume a passing preflight guarantees the subsequent OS commit (`cp -cRp`, `os.Rename`, `brew uninstall`, `codesign`) will succeed. Inject failures *after* valid preflights and assert: original target untouched, zero partial debris, zero promoted manifests, immediate eviction from daemon retry loops, retryable `"failed"` snapshots, and `Ctrl+C` cancellation never triggering false rollback or quarantine.
