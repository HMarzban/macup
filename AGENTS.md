# AGENTS.md — `macup` Engineering Memory & Handoff Guide

Canonical project memory for engineers and AI agents working on `macup` (`github.com/HMarzban/macup`). Kept strictly under Antigravity's 24 KB rule cap so all Invariants, Checklists, and Review Lenses stay in context (see `CHANGELOG.md` for release history and `CONTEXT.md` for canonical domain glossary).

---

## 1. Current State & Release Status (as of 2026-12-24)

- **Language / Toolchain:** Go `1.26.0` minimum in `go.mod` (`module github.com/HMarzban/macup`); CI/Release compile on latest patched Go `1.26.x` with `GOTOOLCHAIN: local`, macOS (`arm64` & `amd64`), `CGO_ENABLED=0`.
- **Latest Public Release:** `v6.2.0` (`2026-12-06`) at `https://github.com/HMarzban/macup` and `https://hmarzban.github.io/macup/` (see Section 4 & `CHANGELOG.md` for shipped history).
- **Distribution Channels & Upstream PRs (as of 2026-12-24):**
  - **Live:** Homebrew Cask (`brew install HMarzban/tap/macup`), **`aqua` & `mise`** (`aquaproj/aqua-registry#65432`: `aqua g -i HMarzban/macup` / `mise use -g aqua:HMarzban/macup`), `go install github.com/HMarzban/macup/cmd/macup@latest`, GitHub Releases (SLSA L3), and GitHub Pages (`/` · `/docs/` · `/changelog/`).
  - **Open Upstream & Repo PRs:** MacPorts (`macports/macports-ports#37622`, `sysutils/macup/Portfile`), `toolleeo/awesome-cli-apps-in-a-csv#742`, draft `HMarzban/macup#4` (`ci-v630`, CI + `GOOS=darwin` CodeQL green at `11378c6`), and Dependabot `#5` (Go deps — timed out on `v6.2.0` test flake fixed in `v6.3.0`) & `#6` (`upload-pages-artifact`, green). Merged curated lists: `jaywcjlove/awesome-mac#5217`, `serhii-londar/open-source-mac-os-apps#2694`.
- **`v6.3.0` Local-Ready (`19` SSH-signed commits ahead of `origin/main` `v6.2.0`, NOT tagged/pushed yet):**
  1. **Security Priority Triage & Release Notes (`682d8dc`):** `brew_vulns.go` (isolated `cappedResetWriter`, multi-branch CVE matching excluding fixes requiring later releases), `sofa.go` (Apple SOFA v2 4h ETag/7d stale cache validating JSON before train lookup for EOL/beta macOS, `2 MiB` wire cap, RSR `compareMacOSVersion`), `check_security_advisories`/`MACUP_CHECK_SECURITY`, `status --json` v2 security fields, Tab 3 `report_security.go`, plus `n` release-notes modal (`htmltext.go`, `releasenotes*.go`, `report_notes_modal.go`, Sparkle + GitHub `releases.atom`, 24h `flock` cache, 0ms normal-run overhead, 3 fuzzers).
  2. **Waves 0–6 Consolidation & Deep-Dive Polish (`b1b82b5..3888b9a`, 9 flat `internal/*` pkgs, 0 new `go.mod` deps):**
     - `MacAppSystem`/`RunningSet` (`automate/{macapp,process}.go`: FUS fail-closed, case-insensitive + symlink-canonicalized `$HOME` TCC via `IsProtectedUserPath` across all bundle/app/hygiene/notifier/prefetch/releasenotes sites); `notifier_app.go` `-n` launch for running Ghostty/Alacritty/WezTerm/kitty.
     - Go 1.26 `os.Root` safe I/O (`state/safefile.go`: `O_NOFOLLOW|O_NONBLOCK` + `IsRegular`, `O_EXCL` + `0600`, fail-closed `WithLockFile`), strict `state.ValidateExternalURL`/`IsPublicIP` (`FuzzValidateExternalURL`), 2-method `runner.FeedClient` (`httpcache.go`, two-layer caps, `ReadOnly`, `CloseIdleConnections`; keeps `probeBrewHTTPS` RFC1918 mirror-safe).
     - Pure zero-I/O `internal/triage` (`FromRun`/`FromPending`/`Recommend`, 11-row `check --exit-code`, `status --json` `schema_version: 2`, unified `automate/pending_sync.go`, `PersistRun` preserving `CheckedAt` on historical/dry-run report actions, CWE-150 sanitization).
     - 5-method `automate.TxManager` (`tx.go`, `tx_cask.go`, `tx_adopt_migrate.go`, `brew_errors.go`, `rollback.go`, `rollback_formula.go`): staged app+Caskroom rollback (`WithoutCancel` 3m), tap-qualified capture/settle, forced `AdoptCask` backup+versions, transient `UpgradeCask` restore without quarantine, intact `"failed"` protection vs 7d `"intent"` expiry, `IsCurrentRollback` normalization, cross-process `daemon-state.lock`.
     - Single `providers.ClassifyBrewOutdated`; `automate.RunTick` (`coordinator.go`) with `evictedThisTick`, scan-tick `PruneRollbacks`, non-interrupted `ResetBackoff()`, zero/unknown free-disk guard; `system.go` timeout/stall gating; 5-site `PlanAttentionActions`, closed `activeOverlay`, Tab 3/6 `[z]` multi-key alias unsnooze.
  3. **Product, Team, Site & Integrations (`v6.3.0`):** `init --quick [--dry-run]`, `plan [--json|--plain]` & additive `status --json` recommendations (`triage.Recommend`, high-CVE prioritized, nil-safe), foreground `menubar` (`menubar.js`, cached-only, `ResolveStableBinaryPath`, headless stderr captured, no login item), offline `fleet report`/`summary` + `[team]` (`SecurityChecksEnabled()` checks `check_security_advisories`, `report_macos`, and neither `macos-updates` nor `brew-upgrade` disabled; counts include snoozes), completions (`fleet` `--exit-code`, `menubar --dry-run`), `v6.3.0` Pages/changelog/previews (mobile `#release-dialog` fixed, `preview-plan*.png` `1476×1016` `|L-R|=0`), and SwiftBar `Open Plan`.
  4. **4-Pass Quality Pipeline (`f916a90`, `cb46217` — 2× Thermo-Nuclear + 2× `/deslop`):** Split `tx_adopt_migrate.go`, `rollback_formula.go`, `brew_cli_tools.go`, `containers.go`; deleted `providers/brew_errors.go` & thin `runner`/`engine`/`automate` pass-through wrappers; flattened deep nesting; `0` `interface{}` across branch (`max prod 910 / test 956 LOC`, all `< 1,000`).
  5. **Pre-Release Red-Team Tier A Hardening (`2026-12-24`):** Wired `PersistRun` in dry-run & historical reports (`report_tui.go`, `report_adopt.go`, `commands_info.go`), threaded cached `OldVer`/`NewVer` into TUI upgrades (`exec_actions*.go`), evicted staged casks on `SaveRollback`/timeout/apply errors without backoff reset (`tx_cask.go`, `coordinator.go`), raised `verifyReplacement` timeout to `50s` & kept `"intent"` on cancel without rollback (`tx_adopt_migrate.go`), rejected empty-`BadVersion` strikes + `actualVer` fallback (`daemon_state.go`, `tx.go`), preserved `!Incomplete` on healthy staged apply over a complete prior scan (`coordinator.go`), drained `ExecRunner.Run` pipe on `bufio.ErrTooLong` (`runner.go`), enforced `!state.IsPublicIP` on proxied external destinations (`tls.go`), and added APFS `/System/Volumes/Data/` + `missing/../Link` + `FindBrokenCaskLinks` TCC guards (`macapp.go`, `hygiene.go`).
  6. **Verified Local Evidence (`2026-12-24`):** `10/10` `-race` tests (with Tier A fault-injection suites), 2-shard cold blind review `PASS`, `6/6` fuzzers (`~5.4M` execs), `govulncheck` `0` vulns, GoReleaser `v2.20.3` check + byte-identical double-snapshot, Chrome CDP `1440px–320px`, `v6.2.0` vs `v6.3.0` benchmark (`-234 KB` arm64 binary, `-14..28%` CPU, `-24.3 MiB` RSS, `10ms` cached CLIs), `v6.2.0 -> v6.3.0` upgrade (`TestUpgradeFromV620*` + live), `TestAutopilot72HourSoak` (`2.04s`), live `Aqua` `menubar` smoke, and `macup-analytics` locally rebased (`a4f3bcc`).
- **Remaining Pre-Release / Remote / Manual Steps (Exact Order):**
  1. Rotate `HOMEBREW_TAP_TOKEN` PAT before **Mon `2026-12-28`** & verify `MACUP_TRAFFIC_TOKEN` expiry on `macup-analytics`.
  2. Update draft PR `#4` (`git push origin HEAD:ci-v630`) to re-verify `go1.26.x` CI + `GOOS=darwin` CodeQL without triggering `pages.yml` (`push: main` only).
  3. Complete live desktop checks (`make install`, `macup notify --test` click, Ghostty/terminal `-n` click, `macup menubar`, `[n]` notes modal, disposable interrupted rollback; `CONTRIBUTING.md`).
  4. Push `main` + SSH-signed tag `v6.3.0` back-to-back, replace GoReleaser auto-release body with `CHANGELOG.md` `## [6.3.0]` (`gh release edit v6.3.0`), and verify `gh attestation verify` + live Pages.
  5. Post-tag: close/delete PR `#4` (`ci-v630`), rebase/merge Dependabot PRs `#5` & `#6`, push `macup-analytics` (`a4f3bcc`), dismiss Secret Scanning Alert `#1` ("Used in tests"), and bump `macports/macports-ports#37622` + `Note/recipes/*`.
- **Local-Only Folder (`Note/`):** Strictly gitignored (`.gitignore`). Holds local marketing/ops log (`Note/README.md`), launch/HN copy, X threads, packaging recipes, and preview archives. **Never `git add Note/`.**

---

## 2. Architecture Map (9 Flat `internal/*` Packages — Acyclic DAG)

```text
cmd/macup/               Thin CLI & TUI host adapters:
                         main, cli, help, init, plan, menubar, menubar.js, fleet, autopilot,
                         rollback, settings, status, schedule, daemon, doctor, diff, commands_apps
                         (audit/adopt/pin/snapshot), commands_info (list/providers/history/report/
                         config/touchid), icons, notify_open, completion, exec_actions,
                         exec_actions_adopt (+ preflight/cli/ecosystems/notify/adopt/cask/pin/
                         menubar/fleet/integrations/upgrade_compat/v61/v63 tests)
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
                         TxManager (tx.go, tx_cask.go, tx_adopt_migrate.go, brew_errors.go — 5 atomic
                         ops, WithoutCancel 3m), RunTick coordinator (coordinator.go, daemon.go),
                         SyncPending (pending_sync.go), TCC-free guards, proxy/PAC, launchd agent,
                         RiskTier policy, macup.app notifier, Mach-O/codesign/spctl health gates,
                         stage-first rollback/quarantine (rollback.go, rollback_formula.go)
  config/                TOML config loader, defaults (update_macports=false, CustomStep.Dir), env
                         overrides, section-aware atomic TOML writers, [team] policy (team.go)
  engine/                EWMA + Critical-Path DAG scheduler, dynamic WaitForFormulae/WaitForCask,
                         Tarjan cycle detection, Step.Timeout, fail-closed Step.Autonomy,
                         Feeds/DaemonState/TrustTeamID, ANSI-first redaction, retry.go & single-flight
                         NetworkGate
  plist/                 Pure-Go binary (bplist00) + XML plist parser with DAG-bomb/recursion caps
  providers/             65 update providers + single Brew classifier (brew_classify.go), brew_cli_tools.go,
                         brew_cask_identity.go, brew_vulns.go, sofa.go, htmltext.go, releasenotes*.go,
                         fast_versions.go, toolchains*.go, shell_editors.go, system.go, containers.go,
                         apps*.go, housekeeping.go, hygiene.go, prefetch.go, final.go (uses automate errors)
  runner/                Subprocess runner (absolute-PATH LookPath, 0700 neutral CWD, ShellQuote,
                         Setpgid kill, SeparateStreams cappedResetWriter, 4 MiB caps), netroute.go,
                         FeedClient (httpcache.go), corporate CA + proxy-aware SSRF HTTP client (tls.go),
                         Touch ID, <=15-regex redact-before-truncate redactor, HTTPS-only webhooks
  state/                 os.Root safe I/O (safefile.go: O_NOFOLLOW/O_NONBLOCK/flock/0600), strict
                         ValidateExternalURL/IsPublicIP, pure neterr.go, CalVer-safe risk & on-disk version
                         comparison, security.go, releasenotes.go, rules/daemon-state/plan/rollbacks/history
  triage/                Pure zero-I/O 7-bit-ASCII projection & recommendation engine (triage.go,
                         from_run.go, pending.go, recommend.go) driving Tab 3, plan, Static/MD,
                         pending.json, all 5 status modes, exit-code 10/0 & notify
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
- **v6.3.0 (`2026-12-24`, Local-Ready):** Security Priority Triage (`brew vulns` + Apple SOFA v2), On-Demand Release Notes (`n` modal), Waves 0–6 Source-of-Truth Engine Consolidation (`internal/triage`, `MacAppSystem`, `os.Root` `safefile`, `FeedClient`, `TxManager`, `ClassifyBrewOutdated`, `RunTick`, `PlanAttentionActions`, `activeOverlay`), plus `init --quick`, `plan` (`triage.Recommend`), foreground `menubar`, offline `fleet`/`[team]` policy, and `aqua`/`mise` support.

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
