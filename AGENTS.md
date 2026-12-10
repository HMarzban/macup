# AGENTS.md — `macup` Engineering Memory & Handoff Guide

Canonical project memory for engineers and AI agents working on `macup` (`github.com/HMarzban/macup`). Kept strictly under Antigravity's 24 KB rule cap so all Invariants, Checklists, and Review Lenses stay in context (see `CHANGELOG.md` for release history and `CONTEXT.md` for canonical domain glossary).

---

## 1. Current State & Release Status (as of 2026-12-10)

- **Language / Toolchain:** Go `1.26.0` minimum in `go.mod` (`module github.com/HMarzban/macup`); CI/Release compile on latest patched Go `1.26.x` with `GOTOOLCHAIN: local`, macOS (`arm64` & `amd64`), `CGO_ENABLED=0`.
- **Latest Public Release:** `v6.2.0` (`2026-12-06`) at `https://github.com/HMarzban/macup` and `https://hmarzban.github.io/macup/`.
  - **Shipped in `v6.2.0`:** 65 providers (`22 core + 43 auto-detected`) locked to `12 Safe / 29 IdleOnly / 24 InteractiveOnly` (`autonomy_matrix_test.go`); Tarjan cycle detection, dynamic `WaitForFormulae`/`WaitForAnyOutdatedCask`, `15m` SafeMode `Step.Timeout`, `--only` group aliases, `macup providers [--active]`; flaky-network resilience (`scutil --nwi`, captive portal, single-flight `NetworkGate`, two-pass `runBrewFetchPool`, `0700` `PrepareNeutralWorkDir`, Darwin `SSL_CERT_FILE` CA trust, proxy-aware SSRF client, live `scutil --proxy` + PAC in `doctor` Check #13, `0600` zero-secret LaunchAgent + `CaptureLaunchdEnv` allowlist, redact-before-truncate); native ad-hoc signed `macup.app` (`AppIcon.icns`, `macup://` deeplinks, `macup notify`/`open`/`report --tab`, `lsregister -f` without `--`); Bundle-ID-first app-to-cask matching (`brew_cask_identity.go`), `--appdir` preservation, APFS CoW verification (`CheckCoWVolumes`/`CheckCoWPathReadiness`) + stage-first hidden-sibling swaps, `IsOnDiskAtOrNewer` self-updater guard, timeout-safe `codesign --verify` + regression-only `spctl --assess`, core-catalog `brew cleanup` filtering, `audit --deep` & `doctor` Check #9 hygiene, Zsh `$funcstack[1]` autoload guard, symmetric Dark/Light site previews, `jq`/JXA menu-bar scripts (`docs/integrations/*.sh`), and `make loc-check` (`< 1,000` LOC).
- **Distribution Channels & Upstream PRs (as of 2026-12-10):**
  - **Live:** Homebrew Cask (`brew install HMarzban/tap/macup`), **`aqua` & `mise`** (`aquaproj/aqua-registry#65432` merged `2026-12-08`: `aqua g -i HMarzban/macup` / `mise use -g aqua:HMarzban/macup`), `go install github.com/HMarzban/macup/cmd/macup@latest`, GitHub Releases (SLSA L3), and GitHub Pages (`/` · `/docs/` · `/changelog/`).
  - **Open Upstream PRs:** MacPorts (`macports/macports-ports#37622`, `sysutils/macup/Portfile`) and `toolleeo/awesome-cli-apps-in-a-csv#742`. Merged curated lists: `jaywcjlove/awesome-mac#5217`, `serhii-londar/open-source-mac-os-apps#2694`.
- **Implemented Locally on `main` for `v6.3.0` (Not Tagged/Pushed Yet — commits `682d8dc..f9b7a78`):**
  1. **Security Priority Triage (`682d8dc`):** `brew_vulns.go` (`brew vulns --fix-available --json` with isolated stdout/stderr `cappedResetWriter`), `sofa.go` (Apple SOFA v2 4h ETag/7d stale cache + RSR `compareMacOSVersion`), `check_security_advisories` / `MACUP_CHECK_SECURITY`, `status --json` v2 additive security counts/object, Tab 3 `report_security.go` Unified Severity Ladder + `ResolvedInRun` & `pending.json` sync.
  2. **On-Demand Release Notes `n` Modal (`682d8dc`):** `htmltext.go`, `releasenotes.go`, `releasenotes_atom.go`, `report_notes_modal.go`, Brew 7 `firstJSONString` `url_args`, Sparkle multi-locale + GitHub `releases.atom` `(old, new]` matcher, 24h `flock` cache, 0ms normal-run overhead, 3 fuzzers.
  3. **Waves 0–6 Source-of-Truth Engine Consolidation (`b1b82b5..f9b7a78`, 9 flat `internal/*` packages, zero new `go.mod` deps, 22 verified defects/vulnerabilities closed):**
     - **W0 (`b1b82b5`):** Added `CONTEXT.md` domain glossary + Bucket A CoW fixes (`isCloneUnsupportedOutput` ENOSPC safety, random-suffix cask/formula `RollbackRecord.ID`, clean-apply strike reset) + 3-phase `ENOSPC` fault-injection suite (`internal/automate/tx_fault_test.go`).
     - **W1 (`26e29a7` — C4):** Unified macOS app/process substrate in `automate/{macapp,process}.go` (`MacAppSystem`, typed `RunningSet`, Fast User Switching `OtherUserPIDs` fail-closed, case-insensitive `IsTCCProtectedPath` incl. `Calendars`/`Mail`/`Messages`/`Reminders`/`Safari`, Squirrel alternate-path post-SIGTERM recheck); deleted global `execAppOps` & 12+ duplicates.
     - **W2 (`1a1d8bf` — C3):** Go 1.26 `os.Root` safe I/O (`state/safefile.go`: `O_NOFOLLOW|O_NONBLOCK` + `IsRegular`, `O_EXCL` + `fchmod 0o600`, fail-closed `WithLockFile`), strict unified `state.ValidateExternalURL`/`IsPublicIP` (blocks `inet_aton` numeric/octal/hex/shorthand IPv4, non-ASCII/fullwidth, dotless, IPv6 zones, NAT64/6to4/TEST-NETs + `FuzzValidateExternalURL`), 2-method `runner.FeedClient` (`httpcache.go`, two-layer wire/decoded caps, strict `ReadOnly` enforcement, `CloseIdleConnections` wired on `StepContext.Feeds` + `NetworkGate.OnRecovered`; keeps `probeBrewHTTPS` RFC1918 mirror-safe); deleted `feed_cache.go` & 7 test globals.
     - **W3 (`7b169e4` — C2):** Pure `state/neterr.go`; added the **ONLY new package `internal/triage`** (pure zero-I/O 7-bit-ASCII `FromRun`/`FromPending` -> `Projection`, 11-row `check --exit-code` truth table, legacy v0/v1 compat + `status --json` `schema_version: 2`, additive `PendingEntry`/`MASUpdates`); unified all 6 `pending.json` sync sites via `automate/pending_sync.go`; fixed MDM-hidden macOS KEV drop in Static/MD & closed CWE-150 Bidi/ANSI leaks (`ui/sanitize_test.go`).
     - **W4 (`cccbdee` — C1):** 5-method `automate.TxManager` (`UpgradeFormulae`, `UpgradeCask`, `AdoptCask`, `Migrate`, `Rollback`) + `automate/brew_errors.go`, `engine.Options.{DaemonState,TrustTeamID}`, `Ctrl+C` verify 0-strike guard, `WithoutCancel` 3m rollbacks everywhere, `AdoptCask` CoW backup + sig verify, `Migrate` `IsAppBundleIntact` partial-uninstall restore, tap-stripped `ProtectedRollbackFormulae`, protected intact `"failed"` snapshots; deleted `cmd/macup/rollback_hooks.go` (343 LOC) & `engine` pkg hooks.
     - **W5 (`dee47dd` — C6):** Single `providers.ClassifyBrewOutdated` (`brew_classify.go`) aligning `--explain`, `prefetch` (closing `BundleIDMismatch`/MDM/on-disk gap), and `brew-upgrade`; extracted `automate.RunTick` coordinator (`coordinator.go`) with `evictedThisTick` same-tick anti-restage guard; gutted `cmd/macup/daemon.go`.
     - **W6 (`f9b7a78` — C5):** 5-site `PlanAttentionActions` (`ui/attention_plan.go`, blocking `[u]`/`[U]`/`[m]`/`[t]` on `BundleIDMismatch`/`MinMacOS` & `[p]`/`[t]` on `AdvisoryOnly`/`macos`/`clt`), closed mutually-exclusive `activeOverlay` (`ui/report_overlay.go`), shrunk `ReportActions` (deleted 5 legacy callbacks while preserving `AutopilotActions.FlushCached` for standalone `macup autopilot`), unified `SaveSettings`, `reconcilePostExec` (fixing `rollbackDoneMsg` snooze clobber), strict `pinItemAction` allowlist (`formula`|`cask`|`app`), collapsed `exec_actions_autopilot.go` into `exec_actions_adopt.go`.
- **Queued / Pending (Not Shipped Yet — Never Claim as Live):** Dependabot PR `#2` (3 Go dep updates), optional Bucket B hardening (`FreeDiskKiB == 0` guard in `guard.go`/`store.go`, cross-process `daemon-state.json` flock), stashed `aqua`/`mise` site doc edits in `git stash@{0}` (`docs/docs/index.html`, `docs/llms.txt`), and tagging/releasing `v6.3.0` when ready.
- **Local-Only Folder (`Note/`):** Strictly gitignored (`.gitignore`). Holds local marketing logs (`Note/README.md`), launch/HN copy, X threads, packaging recipes, and preview archives. **Never `git add Note/`.**

---

## 2. Architecture Map (9 Flat `internal/*` Packages — Acyclic DAG)

```text
cmd/macup/               Thin CLI & TUI host adapters:
                         main, cli, help, autopilot, rollback, settings, status, schedule, daemon,
                         doctor, diff, commands_apps (audit/adopt/pin/snapshot), commands_info
                         (list/providers/history/report/config/touchid), init, icons, notify_open,
                         completion, exec_actions, exec_actions_adopt (+ preflight_test,
                         cli_providers_test, ecosystems_catalog_test, notify_open_test,
                         exec_actions_adopt_test, cask_reliability_test, pin_safety_test,
                         v61_test, v63_test)
docs/                    GitHub Pages 3-page site: landing page (index.html, styles.css, app.js),
                         interactive Docs (docs/index.html, docs.css, docs.js), editorial Changelog
                         (changelog/index.html, changelog.css, changelog.js), app icons, og-image.png,
                         SEO/GEO (robots.txt, sitemap.xml, llms.txt), Retina preview*.png pairs, and
                         zero-RAM menu-bar scripts (docs/integrations/: SwiftBar, SketchyBar, Raycast)
.github/                 Node 24 SHA-pinned workflows with permissions: {} and GOTOOLCHAIN: local —
                         ci.yml, release.yml (GoReleaser + govulncheck + thinned go version -m + SLSA),
                         pages.yml, codeql.yml, scorecard.yml, dependabot.yml, issue/PR templates
internal/                (9 flat packages — DAG: triage->state; ui has ZERO providers/runner/automate)
  automate/              MacAppSystem/RunningSet (macapp.go, process.go — FUS & case-insensitive TCC),
                         TxManager (tx.go, tx_cask.go, brew_errors.go — 5 atomic ops, WithoutCancel 3m),
                         RunTick coordinator (coordinator.go, daemon.go), SyncPending (pending_sync.go),
                         TCC-free guards, proxy/PAC, launchd agent, RiskTier policy, macup.app notifier,
                         Mach-O LC_RPATH + codesign + spctl health gates, stage-first rollback/quarantine
  config/                TOML config loader, defaults (update_macports=false, CustomStep.Dir), env
                         overrides, section-aware atomic TOML writers
  engine/                EWMA + Critical-Path DAG scheduler, dynamic WaitForFormulae/WaitForCask,
                         Tarjan cycle detection, Step.Timeout, fail-closed Step.Autonomy,
                         Feeds/DaemonState/TrustTeamID, ANSI-first redaction, thin retry.go aliases &
                         single-flight NetworkGate
  plist/                 Pure-Go binary (bplist00) + XML plist parser with DAG-bomb/recursion caps
  providers/             65 update providers + single Brew classifier (brew_classify.go), brew_cask_identity.go,
                         brew_vulns.go, sofa.go, htmltext.go, releasenotes*.go, fast_versions.go,
                         toolchains*.go, shell_editors.go, system.go, apps*.go, housekeeping.go,
                         hygiene.go, prefetch.go, final.go
  runner/                Subprocess runner (absolute-PATH LookPath, 0700 neutral CWD, ShellQuote,
                         Setpgid kill, SeparateStreams cappedResetWriter, 4 MiB caps), netroute.go,
                         FeedClient (httpcache.go), corporate CA + proxy-aware SSRF HTTP client (tls.go),
                         Touch ID, <=15-regex redact-before-truncate redactor, HTTPS-only webhooks
  state/                 os.Root safe I/O (safefile.go: O_NOFOLLOW/O_NONBLOCK/flock/0600), strict
                         ValidateExternalURL/IsPublicIP, pure neterr.go, CalVer-safe risk & on-disk version
                         comparison, security.go, releasenotes.go, rules/daemon-state/plan/rollbacks/history
  triage/                Pure zero-I/O 7-bit-ASCII projection engine (triage.go, from_run.go, pending.go)
                         driving Tab 3, Static/MD, pending.json, all 5 status modes, exit-code 10/0 & notify
  ui/                    Unified Bubble Tea shell: Step Picker (-i), Live DAG, 7-Tab Report with closed
                         activeOverlay (report_overlay.go) & 5-site PlanAttentionActions (attention_plan.go),
                         Autopilot (P), Rollback (b), Settings (S), Doctor (D), 6 adaptive themes, CWE-150 guards
```

---

## 3. Non-Negotiable Engineering Invariants

1. **File Size Hygiene:** Keep every `.go` source file (including `*_test.go`) strictly **under 1,000 LOC** (`make loc-check`).
2. **Minimal Dependency Footprint:** Do **not** add new external `go.mod` dependencies without explicit owner sign-off (keep standard library first; direct deps limited to Bubble Tea, Bubbles, Lipgloss, `x/ansi`, `BurntSushi/toml`, `golang.org/x/term`).
3. **Atomic Apple Silicon Installs:** Always install locally via `make install` (`bin/macup` -> `~/.local/bin/macup.tmp` -> `chmod 755` -> `mv -f`). Never overwrite `~/.local/bin/macup` in place or macOS AMFI code-signature invalidation kills it with `SIGKILL` (exit 137).
4. **Pure 7-Bit ASCII `--plain` Contract:** `--plain` output must contain zero ANSI escape sequences and zero non-ASCII bytes (`> 0x7F`).
5. **Universal Nerd Font v2 + v3 1-Cell Glyphs:** Every Nerd Font glyph must render in **both** v2 (`MesloLGS NF`) and v3 (`Symbols Nerd Font Mono`), and every 1-cell icon slot (including Unicode fallbacks) must satisfy `lipgloss.Width(g) == 1` (use `↯` U+21AF, never 2-cell emojis).
6. **TCC-Free macOS Probes Only:** Never trigger macOS privacy/TCC prompts (no `os.Stat`/scans on `~/Downloads`, `~/Desktop`, `~/Documents`, `~/Library/CloudStorage`, `~/Library/Mobile Documents`, `~/Library/Calendars`, `Mail`, `Messages`, `Reminders`, `Safari`, `TCC.db`, Screen Recording, FDA, or dummy writes into `.app` bundles). Guard bundle resolution with case-insensitive `automate.IsTCCProtectedPath`.
7. **Fail-Closed `Step.Autonomy`:** New steps default to `InteractiveOnly` (`0`) so background runs never launch GUI apps, container engines, or destructive cleanups unless explicitly marked `IdleOnly` (`1`) or `Safe` (`2`).
8. **Zero Real-HOME Mutations in Tests:** Tests must isolate config, state, cache, and LaunchAgent paths in `t.TempDir()` and stub network clients — never write to real `~/.config/macup`, `~/.local/share/macup`, or `~/Library/LaunchAgents`.
9. **Smart Context-Aware Footers & 5-Site Parity:** Tab 3 Attention actions must flow from `PlanAttentionActions` (`internal/ui/attention_plan.go`) across `Enter`, keys, narrow accordion, wide Quick Actions, and footer; keep `TestSmartContextAwareFooters` & `TestAttentionPlanDenialsAndFiveSiteParity` green.
10. **Strict Log Redaction & Safe Subprocess Invocation:** Preserve redact-before-truncate scrubbing (`internal/runner/redact.go`); pin SIP Apple binaries by absolute path; pass `--` before operands (`osascript`, `brew`, `/bin/cp`, `codesign`, `spctl`, `go install`, `open` — note `lsregister` rejects `--`, so validate `IsAbs` + `!HasPrefix("-")`); pass positional `"$1"` args to `bash -c`; restrict `LookPath` to absolute `PATH` dirs.
11. **Filesystem, SSRF & Parser Safety:** Keep local dirs `0700` and files `0600` (`0444 root:wheel` for `/etc/pam.d/sudo_local`), use Go 1.26 `os.Root` (`state/safefile.go`: `O_NOFOLLOW|O_NONBLOCK`, `IsRegular`, `O_EXCL`, fail-closed `WithLockFile`), preserve `bplist00`/XML and Mach-O bounds/regular-file guards, and route external feeds/webhooks through `state.ValidateExternalURL`/`IsPublicIP` + `runner.FeedClient`/`NewProxyAwareHTTPClient` with `CloseIdleConnections()` (keeping `automate/context.go` `probeBrewHTTPS` free of public-IP pinning for direct-VPN RFC1918 `$HOMEBREW_API_DOMAIN` mirrors).
12. **Terminal/Markdown Sanitization & Supply-Chain Hygiene:** Unconditionally strip ANSI/CSI/OSC/C0/C1/Bidi/U+2028/U+2029 control sequences (`SanitizeText`, `OSCLink`, `ToASCIIPlain`), escape Markdown (`EscapeMarkdown`/`EscapeMarkdownCell`), keep all `.go` files `gofmt`-clean, and pin GitHub Actions by immutable 40-char SHA with `persist-credentials: false`.
13. **Objective, Plain-English Public Copy (Permanent Rule):** User-facing copy (`docs/`, `README.md`, `CHANGELOG.md`, CLI help, TUI) must be objective, concise, and straightforward — concrete facts and numbers, zero hype or leaked internal Go identifiers/syscalls.
14. **Symmetric Dark/Light Terminal Screenshots (Permanent Rule):** Compute preview window CSS width from exact measured `ch` and rendered columns, verify `|left_margin - right_margin| <= 6` Retina px (`<= 3` CSS px) on every PNG, visually inspect, update `w`/`h` in `docs/app.js` and `docs/index.html`, and ship matching Dark + Light pairs.

---

## 4. Major Milestones (Summary — Full History in `CHANGELOG.md`)

- **v4.0.0 – v5.0.0:** Go rewrite, 5-lane DAG, Bubble Tea Step Picker (`-i`), 7-Tab Report, Fuzzy Palette (`:`), Touch ID `sudo_local`, Brew 7 JWS, Sparkle audit/adopt, `doctor`, `diff`, `pin`/`unpin`, `launchd` schedule, `snapshot`, webhooks.
- **v6.0.0 – v6.1.1:** Full Autopilot Engine, pure-Go `internal/plist`, `CellarGraph`, `PrefetchPlan`, APFS CoW + Cellar rollback & 3-strike quarantine, Control Plane (`P`), Rollback Inspector (`b`), Smart Rules, Theme Studio (`S`), `LC_RPATH` + `TeamID`/`BundleID` guard, `depends_on :macos`, 13-check `doctor` (`D`), `check --exit-code`, `status --json` v2, `touchid --disable`, Go `1.26.x` CI/Release + SLSA L3 + CodeQL + Scorecard + fuzzing + 3-page Pages portal.
- **v6.2.0 (`2026-12-06`):** 65 providers + 3-tier Autonomy matrix, flaky-network `NetworkGate`, corporate CA/proxy/PAC/neutral-CWD, native `macup.app` + `macup://` deeplinks, verified quit/reopen adoption, Bundle-ID-first cask identity matching, APFS CoW stage-first swaps, and 4-expert pre-release red-team hardening.
- **v6.3.0 (Local on `main`, Unreleased):** Security Priority Triage (`brew vulns` + Apple SOFA v2), On-Demand Release Notes (`n` modal), and Waves 0–6 Source-of-Truth Engine Consolidation (`internal/triage`, `MacAppSystem`, `os.Root` `safefile`, `FeedClient`, `TxManager`, `ClassifyBrewOutdated`, `RunTick` coordinator, `PlanAttentionActions`, `activeOverlay`).

---

## 5. Verification & Pre-Release Checklist

Run before every commit:

```zsh
make fmt-check && make loc-check && make vet && make test # gofmt, <1000 LOC, vet, -race -count=1
go list -f '{{.ImportPath}} -> {{.Imports}}' ./internal/... ./cmd/... # verify 9-pkg acyclic DAG
go test -run=^$ -fuzz=FuzzParsePlist -fuzztime=5s ./internal/plist    # + 5 other fuzz targets on parser/URL/HTML edits
node --check docs/app.js docs/changelog.js docs/docs.js   # syntax-check Pages JS (bump ?v= on edits)
bash -n docs/integrations/*.sh && shellcheck docs/integrations/*.sh # lint menu-bar scripts
make build && ./bin/macup --version && ./bin/macup check --plain --dry-run --only housekeeping
wc -c AGENTS.md && git status --short                     # <24,576 bytes; Note/ stays untracked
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

1. **OS Syscall & Silent-Fallback Lens:** Never rely on `/bin/cp -c` alone (macOS 26+ can silently degrade to full `copyfile(2)`); verify `Fstypename == "apfs"`, `Fsid`, `MNT_LOCAL`, `!MNT_RDONLY`, never match bare `"clone"` on `ENOSPC`, and use `EXDEV`-only plain `-Rp` for cross-FS moves.
2. **Crash-Safe Stage-First Swap Lens:** Materialize replacements/restores into a hidden sibling first and perform same-directory `os.Rename` swaps only after exit `0` (with `-Rp` fallback and `WithoutCancel` 3m timeout on every rollback path).
3. **Daemon Bounded-Retry & Fast-Tick Lens:** Separate structural ineligibility (evict with 0 strikes) from transient errors (`state.IsTransientError` -> 0 strikes) and block same-tick re-staging via `evictedThisTick` so ineligible items never defeat the ~5ms fast-tick exit.
4. **Read-Only Diagnostic Honesty Lens (`doctor`):** Keep `doctor` 100% read-only on fresh installs (never `MkdirAll`), never walk up unmounted `/Volumes/...` into false-green APFS, and report degraded optional safeguards as `StatusWarn`.
5. **End-to-End Build & Release Auditability Lens:** Pin `GOTOOLCHAIN: local`, log `go version` + `go version -m` (`lipo -thin arm64`), run `govulncheck` on PRs and release tags, and surface `runtime.Version()` in `doctor`.
6. **macOS Cask, Gatekeeper & App-Lifecycle Lens:** Preserve `--appdir` via `MacAppSystem.ResolveBundle`; enforce Bundle-ID-first identity checks across audits, `--explain`, `prefetch`, `adopt`, and upgrades via `ClassifyBrewOutdated`; fail closed on Fast User Switching (`OtherUserPIDs`) and alternate Squirrel paths; check `IsOnDiskAtOrNewer` for `auto_updates` casks; filter core-catalog `brew cleanup` targets; use regression-only `spctl --assess` + timeout-safe `codesign --verify` + `lsregister -f` (no `--`); **never** strip `com.apple.quarantine` on user apps, mutate `com.apple.dock.plist`, or `os.Stat` TCC-protected folders.
7. **Preflight-to-Commit & Fault-Injection Lens:** Inject failures *after* passing preflights (`cp -cRp`, `os.Rename`, `brew uninstall`, `codesign`, `Ctrl+C`) and assert: target untouched, zero debris, zero promoted manifests, immediate eviction, intact retryable `"failed"` snapshots, and `Ctrl+C` never triggering false quarantine.
8. **Single-Source-of-Truth & Boundary Lens:** Preserve the 9-package acyclic DAG (`triage -> state` only; `ui` zero `providers`/`runner`/`automate` imports); route all Homebrew mutations through `automate.TxManager`, all triage/counts/exit-codes through `internal/triage`, all external feeds through `runner.FeedClient`, all state/cache file writes through `state/safefile.go` (`os.Root`), all Tab 3 actions through `PlanAttentionActions`, and all Report modals through `activeOverlay` (keeping `AutopilotActions.FlushCached` intact for standalone `macup autopilot`).
