# AGENTS.md — `macup` Engineering Memory & Handoff Guide

Canonical project memory for engineers and AI agents working on `macup` (`github.com/HMarzban/macup`). Kept strictly under Antigravity's 24 KB rule cap so all Invariants, Checklists, and Review Lenses stay in context (see `CHANGELOG.md` for release history and `CONTEXT.md` for canonical domain glossary).

---

## 1. Current State & Release Status (as of 2027-01-01)

- **In review, not released:** `v6.5.0` is on `release/v6.5.0`, pushed with the owner's approval (`2027-01-01`) for a PR into `main`. **No merge, tag or publish without the owner's fresh approval.** Release files and screenshots are dated `2027-01-01`; change the date if the tag is later. Pages deploys on merge to `main`, so tag right after. `demo.gif`/`demo.mp4` are older recordings. Update this line before merging.
- **Last round in 6.5.0:** about 30 small fixes from live testing (flags a command does not read and root are refused; `run-now` really scans; counts, fix suggestions, small-terminal layout), then an independent review. A live VM retest followed and its three message defects and two rollback-preview gaps were fixed and passed a second VM retest (9ebfeb1). That retest also noted cosmetic issues left open: a snoozed-only run still lists a "Needs attention" card in `report --last --full`, and a version equal to its build shows as `3.8 (3.8)`. Later changes (`retry all`, e1332b5, and the review fixes on PR #9) are unit-tested, not retested live.
- **Release page and social:** banner `docs/release-6.5.0-{dark,light}.png`. The release workflow posts a generated commit list; after publishing, replace it with `Note/release/v6.5.0/release-notes.md` (owner approval).
- **Next release (owner, `2027-01-01`):** 6.5.0 ships as it is. The known issues below, the speed work, findings with their age and wider automatic install move to the next version.
- **Not tested live:** Touch ID, Intel, App Store updates, menu-bar clicks and notifications, SketchyBar itself (a stub ran). Password prompts passed in the VM on an earlier build (08a2677) only; rollback from the TUI was recorded only up to its confirmation.
- **Known and left for later:** if a background run's first Homebrew dry run fails, the replan can upgrade extra formulae without a rollback record; `-i` together with `--only` skips the picker and starts the run (as in 6.4.0; showing the picker is proposed for 6.6.0); a damaged saved app copy with intact structure is restored; the saved report keeps the app warning after `adopt`; a formula fetch offline can take about 15 minutes; `history` has no record of a killed run; `pending_count` includes failed updates; `doctor` warns about Touch ID without detecting a sensor; a failed `brew list` in the tap-trust check reads as "nothing hidden"; live and daemon runs reuse CVE results up to 12 hours old without showing their age.
- **Speed work (not part of 6.5.0):** local `perf/integrated` (benchmarks via `make bench` with `BENCH_EXEC` set to the sandbox, plus four packages; changelog under Unreleased), based on the earlier candidate, so it needs the release branch merged in and the checks rerun. Simulated `check` 22.5 s -> 10.6 s and upgrade 42 s -> 31 s; in a VM with few updates `check` is unchanged within noise and `doctor` 1.6x faster. Concurrent `brew` calls have not run against real Homebrew with a large backlog. The dry-run reordering gains about 1% and is proposed for removal: revert c6a1967 and its follow-up 804d6b5 together, since the second fixes a bug the first introduced. Showing the last findings with their age while checking is proposed for 6.6.0, as is asking at setup whether to turn on `smart-apply` and summarizing what it installed.
- **Local reports (owner's Mac only, gitignored):** `Note/reviews/2027-01-01-6.5.0-final-status.md` and `2027-01-01-performance.md`.
- **Language / Toolchain:** Go `1.26.0` minimum in `go.mod` (`module github.com/HMarzban/macup`); CI/Release compile on latest patched Go `1.26.x` with `GOTOOLCHAIN: local`, macOS (`arm64` & `amd64`), `CGO_ENABLED=0`.
- **Latest Public Release:** `v6.4.0` (`2026-12-28`, `83b7af3`) at `https://github.com/HMarzban/macup` and `https://hmarzban.github.io/macup/` (see Section 4 & `CHANGELOG.md`). Remote `origin/main` is synced cleanly (`0` open PRs/issues, `main` sole remote branch); CI `52308032387` / `52316158955`, CodeQL `52308032424`, OpenSSF Scorecard `52308032365` / `52316158864`, Pages `52305057145`, Release `52309790740` (provenance verified; this is SLSA L2, not L3), Homebrew Tap `1c601c5`, and local `/opt/homebrew/bin/macup` + `~/.local/bin/macup` (`6.4.0`, `83b7af3`) are all green.
- **Distribution Channels & Upstream PRs (as of 2026-12-28):**
  - **Live:** Homebrew Cask (`brew install HMarzban/tap/macup`, `v6.4.0` at `1c601c5`), **`aqua` & `mise`** (`aquaproj/aqua-registry#65432`: `aqua g -i HMarzban/macup` / `mise use -g aqua:HMarzban/macup`), `go install github.com/HMarzban/macup/cmd/macup@latest` (unpinned), GitHub Releases (SLSA L2 provenance), and GitHub Pages (`/` · `/docs/` · `/changelog/`).
  - **Open Upstream PRs:** MacPorts (`macports/macports-ports#37622`, `sysutils/macup/Portfile` bumped to `6.4.0` at `616a6506`, `OPEN`), `toolleeo/awesome-cli-apps-in-a-csv#742` (`OPEN`/`MERGEABLE`). Merged lists: `jaywcjlove/awesome-mac#5217`, `serhii-londar/open-source-mac-os-apps#2694`.
- **Deferred Backlog & Operational Follow-Ups:**
  - **Tokens:** `HOMEBREW_TAP_TOKEN` rotated `2026-12-28` (no expiration; old `macup-homebrew-tap-release` superseded) and `MACUP_TRAFFIC_TOKEN` (`macup-analytics-reader` on `HMarzban/macup-analytics`) confirmed no expiration (daily runs green as of `2026-12-28`).
  - **Deferred past `v6.5.0`:** `[b]` background task minimization, full `internal/ui` -> `triage.Projection` cleanup, automatic install of prepared low-risk updates (owner decision open).
  - **Community Gates:** `r/commandline` opens **`2026-12-29`** (`Note/launch-kit.md` refreshed to `v6.4.0`), Show HN (hold until `HMarzban` karma `> 1`).
- **Local-Only Folder (`Note/`):** Strictly gitignored (`.gitignore`). Holds local marketing/ops log (`Note/README.md`), launch/HN copy, X threads, packaging recipes, and preview archives. **Never `git add Note/`.**

---

## 2. Architecture Map (9 Flat `internal/*` Packages — Acyclic DAG)

```text
cmd/macup/               Thin CLI & TUI host adapters:
                         main, cli, help, init, plan, menubar, menubar.js, fleet, autopilot,
                         rollback, settings, status, schedule, daemon, doctor, diff, commands_apps
                         (audit/adopt/pin/snapshot), commands_info (list/providers/history/report/
                         config/touchid), icons, notify_open, completion, exec_actions,
                         exec_actions_adopt, task_auth, task_runner, tui_host (+ preflight/cli/
                         ecosystems/notify/adopt/cask/pin/menubar/fleet/integrations/upgrade_compat/
                         v61/v63/v631_cli/v631_runtime/v64_task/v64_host tests)
docs/                    GitHub Pages 3-page site: landing page (index.html, styles.css, app.js),
                         interactive Docs (docs/index.html, docs.css, docs.js), editorial Changelog
                         (changelog/index.html, changelog.css, changelog.js), app icons, og-image.png,
                         SEO/GEO (robots.txt, sitemap.xml, llms.txt), Retina preview*.png pairs, and
                         zero-RAM menu-bar scripts (docs/integrations/: SwiftBar, SketchyBar, Raycast)
.github/                 Node 24 SHA-pinned workflows with permissions: {} and GOTOOLCHAIN: local —
                         ci.yml, release.yml (build read-only → attested draft → publish → tap),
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
                         Setpgid kill, buffered 4096-line OnLine delivery past WaitDelay, SIMD
                         bytes.IndexByte scanCRorLF, SeparateStreams cappedResetWriter, 4 MiB caps),
                         netroute.go, FeedClient (httpcache.go), corporate CA + proxy-aware SSRF
                         HTTP client (tls.go), open-pipe Touch ID/zeroable-buffer sudo.go,
                         <=15-regex redact-before-truncate redactor, HTTPS-only webhooks
  state/                 os.Root safe I/O (safefile.go: O_NOFOLLOW/O_NONBLOCK/flock/0600), strict
                         ValidateExternalURL/IsPublicIP, token.go (IsValidBrewToken/NormalizeISODate),
                         pure neterr.go, CalVer-safe risk & on-disk version comparison, security.go,
                         releasenotes.go, rules/daemon-state/plan/rollbacks/history
  triage/                Pure zero-I/O 7-bit-ASCII projection & recommendation engine (triage.go,
                         from_run.go, pending.go, recommend.go) driving Tab 3, plan, Static/MD,
                         pending.json, all 5 status modes, exit-code 10/0 & notify
  ui/                    Unified single-program Bubble Tea shell (tui.go, tui_views.go, tui_relaunch.go):
                         Step Picker (-i), Live DAG (+ inline open-pipe auth), 7-Tab Report with dimmed
                         CompositeModal (overlay_compose.go), Layer-2 action_modals.go & streaming
                         task_modal.go/task_modal_render.go, closed activeOverlay (report_overlay.go,
                         overlay_providers.go), 5-site PlanAttentionActions (attention_plan.go),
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
8. **Zero Real-HOME Mutations in Tests:** Tests must isolate config, state, cache, and LaunchAgent paths in `t.TempDir()` and stub network clients — never write to real `~/.config/macup`, `~/.local/share/macup`, or `~/Library/LaunchAgents`. Never run real tools either: test arguments at `parseFlags`, not through `runMain` (a test once ran a full upgrade this way). Homebrew is found at fixed paths, so an empty `PATH` does not hide it; `cmd/macup` `TestMain` stubs it. The app scan reads the real `/Applications`, so no assertion may depend on it.
9. **Smart Context-Aware Footers & 5-Site Parity:** Tab 3 Attention actions must flow from `PlanAttentionActions` (`internal/ui/attention_plan.go`) across `Enter`, keys, narrow accordion, wide Quick Actions, and footer; keep `TestSmartContextAwareFooters` & `TestAttentionPlanDenialsAndFiveSiteParity` green.
10. **Strict Log Redaction & Safe Subprocess Invocation:** Preserve redact-before-truncate scrubbing (`internal/runner/redact.go`); pin SIP Apple binaries by absolute path; pass `--` before operands (`osascript`, `brew`, `/bin/cp`, `codesign`, `spctl`, `go install`, `open` — note `lsregister` rejects `--`, so validate `IsAbs` + `!HasPrefix("-")`); pass positional `"$1"` args to `bash -c`; restrict `LookPath` to absolute `PATH` dirs.
11. **Filesystem, SSRF & Parser Safety:** Keep local dirs `0700` and files `0600` (`0444 root:wheel` for `/etc/pam.d/sudo_local`), use Go 1.26 `os.Root` (`state/safefile.go`: `O_NOFOLLOW|O_NONBLOCK`, `IsRegular`, `O_EXCL`, fail-closed `WithLockFile`), preserve `bplist00`/XML and Mach-O bounds/regular-file guards, and route external feeds/webhooks through `state.ValidateExternalURL`/`IsPublicIP` + `runner.FeedClient`/`NewProxyAwareHTTPClient` with `CloseIdleConnections()` (keeping `automate/context.go` `probeBrewHTTPS` free of public-IP pinning for direct-VPN RFC1918 `$HOMEBREW_API_DOMAIN` mirrors).
12. **Terminal/Markdown Sanitization & Supply-Chain Hygiene:** Unconditionally strip ANSI/CSI/OSC/C0/C1/Bidi/U+2028/U+2029 control sequences (`SanitizeText`, `OSCLink`, `ToASCIIPlain`), escape Markdown (`EscapeMarkdown`/`EscapeMarkdownCell`), keep all `.go` files `gofmt`-clean, and pin GitHub Actions by immutable 40-char SHA with `persist-credentials: false`.
13. **Objective, Plain-English Public Copy (Permanent Rule):** User-facing copy (`docs/`, `README.md`, `CHANGELOG.md`, CLI help, TUI) must be objective, concise, and straightforward — concrete facts and numbers, zero hype or leaked internal Go identifiers/syscalls.
14. **Symmetric Dark/Light Terminal Screenshots (Permanent Rule):** Compute preview window CSS width from exact measured `ch` and rendered columns, verify `|left_margin - right_margin| <= 6` Retina px (`<= 3` CSS px) on every PNG, visually inspect, update `w`/`h` in `docs/app.js` and `docs/index.html`, and ship matching Dark + Light pairs.

---

## 4. Major Milestones (Summary — Full History in `CHANGELOG.md`)

- **v4.0.0 – v5.0.0:** Go rewrite, 5-lane DAG, Bubble Tea Step Picker (`-i`), 7-Tab Report, Fuzzy Palette (`:`), Touch ID `sudo_local`, Brew 7 JWS, Sparkle audit/adopt, `doctor`, `diff`, `pin`/`unpin`, `launchd` schedule, `snapshot`, webhooks.
- **v6.0.0 – v6.1.1:** Full Autopilot Engine, pure-Go `internal/plist`, `CellarGraph`, `PrefetchPlan`, APFS CoW + Cellar rollback & 3-strike quarantine, Control Plane (`P`), Rollback Inspector (`b`), Smart Rules, Theme Studio (`S`), `LC_RPATH` + `TeamID`/`BundleID` guard, `depends_on :macos`, 13-check `doctor` (`D`), `check --exit-code`, `status --json` v2, `touchid --disable`, Go `1.26.x` CI/Release + SLSA provenance + CodeQL + Scorecard + fuzzing + 3-page Pages portal.
- **v6.2.0 (`2026-12-06`):** 65 providers + 3-tier Autonomy matrix, flaky-network `NetworkGate`, corporate CA/proxy/PAC/neutral-CWD, native `macup.app` + `macup://` deeplinks, verified quit/reopen adoption, Bundle-ID-first cask identity matching, APFS CoW stage-first swaps, and 4-expert pre-release red-team hardening.
- **v6.3.0 (`2026-12-24`):** Security Priority Triage (`brew vulns` + Apple SOFA v2), On-Demand Release Notes (`n` modal), Waves 0–6 Source-of-Truth Engine Consolidation (`internal/triage`, `MacAppSystem`, `os.Root` `safefile`, `FeedClient`, `TxManager`, `ClassifyBrewOutdated`, `RunTick`, `PlanAttentionActions`, `activeOverlay`), plus `init --quick`, `plan` (`triage.Recommend`), foreground `menubar`, offline `fleet`/`[team]` policy, and `aqua`/`mise` support.
- **v6.4.0 (`2026-12-28`):** Unified single-session in-place TUI popovers (`CompositeModal`), foreground streaming task modal with open-pipe Touch ID/zeroable-buffer `sudo` auth & uninterruptible rollback guard, single-session `x` relaunch/Step Picker, Attention `[f]` quick-fixes, upgraded Tab 2–7 workflows + 65-provider `Providers` view, WCAG AA contrast across all 6 Dark/Light themes, `v6.3.1` Tier B CLI/lock/rollback/gzip fixes, buffered `OnLine` (`WaitDelay`) + vectorized `scanCRorLF` hardening, Dependabot `#5`/`#6`/`#7`, and refreshed symmetric `v6.4.0` Dark/Light Pages previews.
- **v6.5.0 (prepared):** State-of-`macup` and UX review fixes: held-formula closure, stricter version holds, confirmations needing `y`, honest check coverage, rollback/CVE/Autopilot fixes, four-job release pipeline, and docs that state testing and rollback limits, then a round of small fixes from live testing.

---

## 5. Verification & Pre-Release Checklist

On a Mac with real tools, never run the built binary, `brew` or `make install` while developing: test live behaviour in a macOS VM, and wrap `go test` in a `sandbox-exec` profile that denies package managers and writes outside temp (`-exec`; the owner keeps one at `~/.macup-vm/test-guard.sb`). Never stop, restart or clone the test VMs without asking; doing so once cut the Mac's network.

Run before every commit:

```zsh
make fmt-check && make loc-check && make vet && make test # gofmt, <1000 LOC, vet, -race -count=1
go list -f '{{.ImportPath}} -> {{.Imports}}' ./internal/... ./cmd/... # verify 9-pkg acyclic DAG
go test -run=^$ -fuzz=FuzzParsePlist -fuzztime=5s ./internal/plist    # + 5 other fuzz targets on parser/URL/HTML edits
make scripts-check                                        # syntax-check each Pages JS and integration script (bump ?v= on edits)
shellcheck docs/integrations/*.sh                         # lint menu-bar scripts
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
8. **Single-Source-of-Truth & Boundary Lens:** Preserve the 9-package acyclic DAG (`triage -> state` only; `ui` zero `providers`/`runner`/`automate` imports); route all Homebrew mutations through `automate.TxManager`, all triage/counts/exit-codes through `internal/triage`, all external feeds through `runner.FeedClient`, all state/cache file writes through `state/safefile.go` (`os.Root`), all Tab 3 actions through `PlanAttentionActions`, all Report modals through `activeOverlay`/`CompositeModal`, and all mutating TUI actions through `ReportActions.StartTask` / `AutopilotActions.StartFlushTask` (zero `ReleaseTerminal` or action `tea.Exec`).
9. **Changed-Behaviour Lens:** When a command starts refusing something (a flag, root), check every caller macup generates (launchd plist, menu bar, deeplinks, completion, integration scripts) and name it under upgrade notes. Passing unit tests is not proof: retest in a VM.
