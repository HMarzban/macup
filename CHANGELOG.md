# Changelog

All notable changes to `macup` are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [6.5.0] - 2027-01-01

### Behaviour changes to check when upgrading

- **Held packages can delay other updates.** A formula is now skipped when upgrading it would also move a formula that is deferred, manual-only, snoozed or quarantined.
- **More versions wait for review.** A version that cannot be read (such as `r3108` or `latest`), a pre-release, and a move from 0.x to 1.x are no longer applied unattended unless an always-auto rule allows it.
- **Smart-apply holds more major upgrades:** uv and pipx tools, mise tools, GitHub CLI extensions, npm itself and Google Cloud SDK, unless `auto_apply_major = true`. When a tool cannot say what is outdated, nothing in it is upgraded unattended.
- **A failed `pre_run` hook stops the run** before anything is changed. It also stops a background change.
- **Failed Homebrew, App Store and npm global upgrades and custom commands exit `1`** and run `on_failure`. This includes failures while offline; npm global failures show as one item. Most other tool updates, such as gcloud, rustup, uv, pipx and gem, only warn when they fail and do not change the exit code.
- **Unknown commands, flags and extra arguments exit `2`.** Before, a mistyped flag or a stray word was accepted, and `macup --plain -- name` ran a full upgrade. `macup`, `macup run` and `macup check` also refuse a flag that belongs to another command, such as `--explain`, and `-i` without an interactive terminal. A live run refuses `--exit-code`. Every other command also refuses a flag it does not read, such as `schedule install --explain` or `adopt --all --explain`, instead of ignoring it and making the change. An on/off flag given a value, such as `audit --deep=true`, is refused too.
- **`macup -v` on its own prints the version**, as `brew -v` does. In 6.4.0 it started a full upgrade with raw output; use `macup run -v` for that.
- **`autopilot pause` is refused while a background pass is running**, as `schedule pause` is. In 6.4.0 it stopped the pass.
- **`sudo macup` is refused.** macup no longer runs as root, which left root-owned files in your home folder. It asks for the password itself when a step needs it. Help, version and printing a completion script still work.
- **`run-now` really runs.** `schedule run-now` and `autopilot run-now` start a scan even when one ran recently; in smart-apply that pass can apply low-risk updates. With Autopilot off they say so.
- **Older fleet collectors** reject a report whose security check did not complete, because it carries the new `security_check_incomplete` field.
- **More commands can exit `1`.** `macup snapshot` does when packages from untrusted taps are left out of the Brewfile. `macup report N` and `macup report --last N` (N above 1) do when that run does not exist.
- **The prompt badge can show `?`.** With nothing to upgrade it shows `?`, not an empty string, when no check has run, the last one is older than 24 hours (`max_check_age_hours`) or it was partial.
- **Closed apps stay closed.** Raycast and container engines are only reopened when this run's cask upgrade quit them. Remote container engines are not started, changed or pruned.
- **`macup://run` is removed.** No link can start an upgrade.
- **More changes ask first.** Batch, major, migrate and rollback confirmations need `y`, not Enter, and so does any change to an app that is open. Adopting or updating an app needs `y` whenever it can replace the installed copy, as does retrying the Homebrew or App Store step. `macup rollback --last` asks at a terminal; `--yes` skips the question.
- **A pinned nvm default stays.** macup rewrites the `default` alias only when it is unset or already follows `node_channel`.
- **Config mistakes are reported.** Unknown keys, keys in the wrong table and invalid values warn. An unrecognized `schedule.mode` now means `off`, not `prefetch`. Skipped `[[custom_steps]]` entries and unusable environment settings warn too. One key written in two letter cases now stops the config from loading.
- **An unrecognized environment switch keeps the configured value** and is reported. Before, it meant `false`.
- **aqua and mise users:** run `macup schedule install` again so the background agent follows upgrades. It now refuses to install a launcher that cannot start.

### Added

- `macup check` and the report list every waiting update with old and new versions, major and running-app warnings, what was not checked, and the next commands.
- One confirmation checklist for downloaded updates, in the report and in `macup autopilot`, with versions, major bumps, dependents, apps that will quit and password needs.
- After a stopped run, each package is reported as upgraded, unknown or not started.
- `macup doctor` reports unfinished upgrades and rollbacks, the size of rollback backups, untrusted taps, a stale completion file, the owner of an unwritable Homebrew, and a missing or outdated agent binary.
- `macup plan`, `macup status --md` and `macup status --json` say which sources the last check did not cover, how old each failed one is, and how many formulae the CVE check cannot cover.
- `t` in the report opens a rule chooser for the selected package.
- `macup help all` prints every command and option; `macup --help` is now one screen.
- A binary built with `go install` or `go build` shows the commit and its date after the version.

### Changed

- A check says "not checked" for tools it only detects, instead of reporting them as OK.
- Items are ordered by urgency: exploited flaws, failures, high security fixes, restart, warnings, deferred updates. Terminals under 30 rows show items before tiles.
- In Autopilot, arrow keys highlight a mode and Enter applies it. Turning on smart-apply or installing the agent also needs `y`.
- A formula that fails its health check is rolled back and quarantined but no longer pinned. Pins left by earlier versions are reported with the command that releases them. A manual rollback still pins and now says so.
- A formula version that failed its health check is skipped in interactive runs too. Other quarantined versions are retried there, and the run says so.
- Unattended formula upgrades are skipped when a rollback record cannot be saved.
- Homebrew pinned casks are skipped and left out of outdated counts.
- Root-owned apps are checked for updates and marked as needing an administrator, instead of being labelled MDM-managed. They are still not offered for adoption.
- Custom steps in the `wrapup` lane now run. They were listed and then dropped.
- Settings only touches the background agent when you change the Autopilot mode.
- Manual runs, checks and `macup doctor` use the proxy from System Settings, as the background agent already did.
- A live run keeps the Mac awake, as does a background pass with work to do. A live run warns when free disk space is under `min_free_disk_gb`.
- The background upgrade time limit grows with the number of outdated packages, up to two hours.
- `init` defaults to No for changes to the system, and Ctrl+C or Ctrl+D stops setup.
- Environment switches accept `on`, `off`, `yes`, `no`, `true`, `false`, `1` and `0`. Any other value keeps the current setting and is reported.
- History and snapshots are ordered by when they happened, so a time zone or clock change does not reorder them.
- Background runs have their own log limit and no longer push out manual run logs.
- `macup plan` lists Homebrew updates of unknown risk for review instead of calling them routine, and shows updates that a tool only counts as one line with the number.
- `macup audit` no longer lists Google Drive and browser web-app shortcuts as unmanaged apps.
- `fleet report` and `menubar --json` keep `security_checks_enabled` true when a check fails or a fix is unconfirmed, and report that as `security_check_incomplete`.
- Shell completion offers setting values and `rollback` package names, and only suggests `--only` groups that work on your Mac. Run `macup completion install` again.
- Without the background agent, pause and run-now in Autopilot say what to do.
- The background log no longer calls Homebrew's ordinary leftover lock files stale.
- The Homebrew cask lists what to remove before uninstalling and supports `brew uninstall --zap`.
- Releases are built and tested without write access, uploaded as a draft, attested, published, and only then added to the Homebrew tap.
- Documentation now states SLSA build level 2, and states the limits of rollback, CVE checks and provider testing.

### Fixed

- **Homebrew:** Final check waits for the upgrade to finish and no longer suggests a raw `brew upgrade`. Interrupted upgrades are verified on the next run. A cask upgrade that left an app damaged is reported. Updates hidden by untrusted taps are flagged instead of reading as up to date.
- **Tap packages:** A snooze or update rule saved under a short name now applies to a formula or cask from a tap. Before, `status` showed it as snoozed and the upgrade ran anyway.
- **Missing rollback:** A manual upgrade that cannot be rolled back because its record or snapshot could not be saved now ends with a warning naming the packages.
- **Rollback:** Rolling back a cask no longer discards a later update without `--force`; a damaged app is restored without it. Rolling back a forced adoption removes the receipt it created. Snapshots of apps an upgrade never changed are dropped. Old snapshots expire after any saved run; the saved copy of a cask upgrade that has not passed its check is kept. Rolled-back updates are no longer reported as installed. A cask left stuck by an interrupted install now suggests `macup rollback` when that can restore it.
- **Adopt:** An older cask is never forced over a newer installed app. An older copy of a self-updating app is no longer linked, which hid its pending update; macup shows both versions and the `--force` command that updates it. `adopt --all` leaves it alone and still exits `0`; naming the app exits `1`.
- **Reporting:** A partial, interrupted or failed run no longer erases earlier findings. Failed upgrades stay listed with their reason. Snapshots say which parts could not be read and exit `1`. A stale or partial cache shows `?` in the prompt badge instead of nothing. When Homebrew cannot be found, its cached updates and security flags are kept and marked as not checked.
- **Providers:** Local Go builds are not replaced. npm warns when it blocked an install script. pnpm 11 global packages are detected. rustup 1.29 results are read. The removed `elan update` command is no longer run. Neovim plugins are updated, not synced, so unlisted plugins are kept. Supabase upgrades respect pins, snoozes and rollback.
- **App checks:** Beta, non-macOS and incompatible Sparkle releases are ignored, build numbers are compared with build numbers, and a failing feed keeps the last known update instead of reading as latest.
- **Network and locks:** One offline wait no longer blocks later steps after the network returns. An orphaned `brew` keeps the run lock. Lock and password refusals no longer count toward quarantine.
- **Background agent:** Alerts raised in quiet hours are sent afterwards. Apps installed from the queue are recorded and summarized. A failed enable no longer leaves a half-configured schedule. A `run-now` soon after a pass says the request is saved instead of reporting a failure.
- **Suggested commands:** Warnings no longer suggest a command that cannot help. An item no longer shows another package's command, or keeps its upgrade command after the upgrade. `rollback --dry-run` refuses what the real rollback would refuse, including an app that is open.
- **Counts:** The status card and `status --md` breakdowns add up to their totals, a failed update is no longer counted as available, an adopted app no longer stays pending, and counts of one use the singular.
- **Small terminals:** The step picker fits 80×24, the Autopilot panel keeps its border and confirmation, and footers list only keys that work.
- **Terminal:** Closing the window cancels like Ctrl+C. Ctrl+C at the password prompt exits. Enter no longer confirms stopping a run. Fix commands are one per line and copy only the command. Messages show above open overlays.
- **Commands:** `macup rollback --last` and Changes only offer snapshots that exist. A missing run number exits `1`, and empty history prints valid Markdown and JSON. Shell completion, the login greeting, fleet summaries with one bad report, and a symlinked `config.toml` are handled correctly.
- **Failed and blocked updates:** `status` and `plan` name failed and quarantined updates instead of calling them ready. A cask upgrade that has not passed its check stays reported and keeps its saved copy. Every upgrade run checks it again, including records left by 6.4.0: once the app passes the checks its saved copy passes, the alert clears and the copy is kept for one more retention period. If the app is gone and Homebrew no longer lists it, the alert clears and the copy stays in the rollback folder. A rollback that is refused, or that fails and leaves the app working, changes nothing. An upgrade that needs a pinned or held formula names it, and `plan` and `daemon --explain` no longer call it automatic.
- **After an interrupt:** An upgrade that finished but was not checked is checked on the next run instead of staying failed. An interrupted background run no longer logs that nothing is pending.
- **Output:** `--plain` prints no escape codes on a terminal. Run warnings, such as an incomplete snapshot, are listed in Attention. History is read again after a task, and suggests only runs that exist.
- **Alerts:** With `report_macos = false`, a failed CVE lookup no longer clears a known high-severity flag. The rollback alert clears once a later background run installs a good release.

### Security

- The CVE check merges records for one CVE and takes the highest severity. It no longer drops serious advisories; ones whose fix cannot be confirmed are listed as "fix unverified". Counts can be higher than in 6.4.0.
- A formula that `brew vulns` cannot check is listed as not covered instead of failing the whole CVE check.
- `sudo` is requested only when something needs it, casks that need it are upgraded last, and the ticket is revoked when the run ends.
- A declined password skips the admin casks. It is not asked again for each one and does not count as a failed upgrade.
- Enabling Touch ID for `sudo` needs an explicit yes.
- Redaction also covers JSON keys, secret command flags, values with spaces and `hf_` tokens.
- Webhook messages write your home folder as `~`.

---

## [6.4.0] - 2026-12-28

### Added

- **Unified In-Place Terminal Popovers:** Confirmations, snooze menus, run menus (`x`), Touch ID and password prompts, and live package tasks now render as floating dimmed-backdrop modals inside the active terminal UI instead of dropping out of the alternate screen or replacing the report with full-screen views.
- **Foreground Streaming Task Modal:** Adopting apps, upgrading deferred or cached packages, migrating deprecated packages, restoring rollback snapshots, retrying failed steps, and unpinning blocking Homebrew formulae now stream progress live inside a floating modal with a phase stepper, folded untrusted-tap output, `[l]` expandable logs (up to 2,000 lines), and rollback interruption protection.
- **Single-Session `x` Re-Run & Step Picker:** Pressing `x` from the interactive report (including `macup report` and `macup last`) now transitions in place to the Step Picker (`-i`) or a fresh Live DAG run and returns to the report with reloaded configuration and updated exit-code and receipt tracking, without terminal flicker.
- **Attention `[f]` Quick-Fixes:** Tab 3 now shows update guidance, impact, and rollback notes inline and offers one-key `[f]` quick-fixes to unpin blocking or pinned Homebrew formulae (with a follow-up `[r]` step retry shortcut) and clear quarantine records in place.
- **Upgraded In-Tab Workflows & Read-Only Providers View:** Tab 2 starts on the first updated item and fills sparse views with a verified-current grid and detail strip; global `e` jumps directly to the bottom of Tab 5 (`Logs`, with `y` to copy logs and a 4 MiB read cap, while external `$PAGER` remains available in the `:` palette); Tab 6 prioritizes `notes`, `filter`, `reveal`, and `rescan` at 118 columns; Tab 7 `d` expands to a full-height scrollable Run Diff (`<`/`>` baseline stepping) with an `[s]` Snapshot Drift toggle; and the `:` palette is grouped into `Tabs`, `Control Planes`, and `Utilities`, adding a read-only `Providers` view showing all 65 providers and disabled reasons.

### Changed

- Updated Go terminal UI dependencies (`bubbles` `v1.0.1`, `bubbletea` `v1.3.11`, `lipgloss` `v1.1.1`, `x/ansi` `v0.12.2`, `x/term` `v0.49.0`, `x/sys` `v0.51.0`) (`#5`, `#7`).
- Updated the GitHub Pages workflow artifact upload action (`actions/upload-pages-artifact` `v5.0.0` to `v5.0.1`) (`#6`).
- Security advisory release dates now format as `YYYY-MM-DD` in Tab 3 and `macup plan` instead of raw ISO-8601 timestamps.
- Interactive terminal runs now enter the Live DAG immediately instead of printing a pre-flight network wait to standard error (non-interactive `--plain`, `--json`, `--md`, and `--exit-code` modes keep the pre-flight check unchanged).
- Improved WCAG AA contrast across all 6 Dark and Light themes (including `mono` warning pills and Light primary action buttons), aligned `NO_COLOR` keycap emphasis, and anchored `[Esc] Cancel`/`Close` in modal button bars so it never drops on compact screens.
- Pressing `Enter` in the `x` Run Menu now launches the highlighted read-only `Dry-Run Check` directly on live reports, and `Ctrl+C` cancels active search or palette text inputs first while exiting cleanly from non-typing overlays.

### Security

- Interactive terminal administrator authentication now runs through a single `sudo` session supporting native Touch ID and an in-memory password buffer cleared immediately after use (never storing passwords in immutable strings and never suspending the terminal UI), failing closed on mid-run escalation prompts and stopping the keepalive helper as soon as each live run or task finishes.
- In-TUI rollback restores now run under an uninterruptible completion guard and clean shutdown wait so pressing `Ctrl+C` or closing the terminal cannot abort an in-flight app bundle or Cellar restore mid-swap.
- Formula unpin quick-fixes require a complete backtick-delimited command and validate every Homebrew package token before invoking `brew unpin --`.

### Fixed

- Cancelling administrator authentication or an in-TUI task now shows an amber cancelled summary instead of a failure banner, preserves unselected or unstarted app checkboxes, reconciles already-completed items in partial batches, and limits `[r]` batch retries to remaining unfinished items only.
- Fixed Command Palette mouse hit-testing and scroll alignment across grouped sections, Tab 7 diff `Esc`/click handling and `80×24` toolbar/Autopilot border fit, Tab 6 `118`-column `[R] rescan` footer fit, Tab 5 wrapped-log bottom scrolling (`G`/`e`/`n`), Tab 4 `/` cursor clamping, Settings click-outside preview revert, accurate `1 day`/`7 days`/`30 days` Snooze toasts, Overview status tags, failed task stepper stage indicators, and upfront authentication run-clock timing.
- `macup settings` now validates subcommands, values, and extra arguments even with `--json`, returning exit code `2` on invalid input instead of silently printing current settings.
- `macup adopt` and `macup snapshot` now reject unrecognized flags, subcommands, and extra arguments with exit code `2`; `macup snapshot list --plain` and `snapshot diff --plain` emit strictly 7-bit ASCII output.
- `macup init --quick` now keeps valid dotfile symlinks pointing to an existing regular configuration file intact while still rejecting dangling symlinks, directory targets, and named pipes.
- Interactive `sudo` prompts no longer hold the single-instance lock while waiting for Touch ID or a password, and abort cleanly if another run acquires the lock in the meantime.
- Interactive `macup autopilot` now stops its `sudo` keepalive helper on exit, and all interactive terminal views shut down cleanly on interrupt and termination signals.
- Cross-volume Homebrew formula rollbacks now move displaced kegs via a hidden sibling path before cleanup (leaving the original keg untouched on failure), and rollback recovery unlinks an intermediate keg before restoring the original formula link.
- Compressed HTTP feed downloads that hit the download size limit now report truncation accurately when partial reads are allowed and fail with a size-cap error otherwise, without masking genuinely corrupted gzip responses.
- Buffered subprocess line streaming so slow log handlers cannot trip the post-exit wait deadline on cleanly completed commands, fast-discarded raw progress-meter redraws before secret-redaction scans, and vectorized line splitting for large single-line command output.

---

## [6.3.0] - 2026-12-24

### Added

- `macup init --quick` creates a missing starter configuration without prompts. Add `--dry-run` to preview the change.
- `macup plan` ranks cached updates and explains their risk, impact, and rollback requirements. The Attention tab shows guidance for individual updates. `macup status --json` includes recommendations.
- `macup menubar` shows the cached update count and opens the plan, a new check, the latest report, Autopilot, or rollback history. The SwiftBar menu-bar script also adds an Open Plan shortcut.
- A shared `[team]` configuration can limit Autopilot to prefetch or off. `macup fleet report` and `macup fleet summary` check local policy and combine reports offline.
- Attention highlights actively exploited macOS issues and high or critical Homebrew formula fixes. The same counts appear in `macup status --json`. Set `check_security_advisories = false` to disable advisory lookups.
- Press `n` in Changes, Attention, or Apps to load release notes from Sparkle or GitHub. Notes are fetched on demand and cached for 24 hours.
- Install through aqua or mise with `aqua g -i HMarzban/macup` or `mise use -g aqua:HMarzban/macup`.

### Changed

- Interactive checks, background downloads, and upgrades use the same Homebrew eligibility rules. A version downgrade requires manual review.
- The report, status, notifications, and scripted checks share pending update and snooze rules. A known update still returns exit code 10 if an advisory lookup fails.
- Plans respect saved update preferences. Editing a rule in an older report preserves newer policies and snoozes. Shell greetings preserve quarantine records.

### Security

- Feed downloads validate destinations and limit both compressed and expanded data. Cached files reject links and non-regular files.
- Forced adoption and same-app migrations stop if macup cannot check running processes or back up the app. Both verify the replacement before accepting it.
- Reports filter terminal control sequences and escape Markdown. Blocked or advisory-only items no longer offer invalid actions.

### Fixed

- Rollback checks that the selected snapshot is still available and refuses to replace a different app at the saved path. If a restore succeeds but Homebrew cannot pin the version, macup reports the pin failure.
- Autopilot checks quiet hours when sending a notification. Cancelled scans preserve previous findings. Failed cache writes trigger a retry without marking the scan complete.
- Security reports exclude fixes that require a later release than the offered update. Cached results respect Command Line Tools snoozes.
- Rollback stages the app and its Homebrew metadata together. If a restore fails after an interruption, macup reports the failure and keeps the backup for retry.
- A failed or interrupted Homebrew upgrade keeps its backup when the result is uncertain. Cancelling verification during an upgrade, adoption, or migration keeps the backup without forcing a rollback or creating a versionless quarantine.
- A dry run cannot enable scheduled updates. Autopilot respects disabled schedules and stops if rules or quarantine records are unreadable. Ordinary runs pause if free space is zero or unknown.
- Menus and notifications flag incomplete checks. Opening two menu actions in quick succession preserves both commands. Older fleet reports need a new check to confirm security coverage.
- Updating a cask preserves warnings for a formula with the same name. Cleanup skips staged packages and protects failed rollbacks past their normal expiry.
- Notification clicks and menu-bar actions now open cleanly when Ghostty, Alacritty, WezTerm, or kitty is already running. Resolving an item in an older or dry-run report preserves the original scan time and updates cached status cleanly.
- Expired rollback snapshots now prune during regular Autopilot scans instead of waiting for weekly maintenance.
- Background app updates now stop tight retry loops on failed upgrades, preserve clean scan status after a successful apply, avoid hanging on long single-line command output, enforce public-IP checks through HTTP proxies, and guard broken Homebrew links and macOS firmlink paths against privacy prompts.

---

## [6.2.0] - 2026-12-06

### Added

- **43 Auto-Detected Providers (65 Total):** Detects tools via file checks without spawning subprocesses for JS/Node (`npm-global`, `fnm`, `volta` globals), Python (`uv-python`, `poetry`, `pdm`, `pixi`, `conda`/`mamba` base manager only, `pyenv`), JVM/Ruby/.NET/Elixir (`sdkman`, `coursier`, `jbang`, `rbenv`, `ruby-gems`, `dotnet-tools`, `elixir-mix`), Systems (`ghcup`, `juliaup`, `opam --no-depexts`, `elan`, `zvm`, `proto`), DevOps/Packages (`krew`, `helm-plugins`, `azure-cli`, `cocoapods`, `nix-profile`, opt-in `macports` gated by `update_macports = false`, `tldr`, `chezmoi-self`), plus `vim-plug`, Prezto, Oh My Fish, Kiro, and Positron.
- **Offline Detection & Automatic Retries:** Added ~2ms macOS route detection with zero privacy prompts (Personal Hotspot and VPN compatible; skip with `--force`), a shared offline wait (45s interactive, 15s Autopilot, 0s dry-run) with captive-portal detection, automatic retries for Brew downloads and updaters (up to 3 tries interactively / 2 in Autopilot; skips auth, 403/404, captive-portal, checksum, and TLS errors without quarantining healthy packages), and instant offline skip for remote feeds while keeping local `/Applications` scans.
- **Live DAG Status, Report Recovery, `x` Re-Run & Step Picker Filter:** Added Live DAG status badges (`OFFLINE`, `CAPTIVE PORTAL`, `RECONNECTED`) and 1-line retry countdowns, an updating pre-flight offline countdown, Report `net` badges, an Attention recovery bar, `recovered (N retries)` counts, smarter `R` retry targeting (read-only on dry-runs, excluding security rollbacks and open deferred apps), a global `x` re-run shortcut & clickable top-right `x run` / `x update` tab-bar button (plus `:` palette actions to launch a fresh live update, dry-run check, or Step Picker directly from the report), and live `/` filtering in `macup -i` by name, lane, `safe`, `idle`, or `sudo`.
- **Native macOS Notifications & `macup://` Click Deeplinks:** Added an ad-hoc signed `~/Library/Application Support/macup/macup.app` helper bundle embedding `AppIcon.icns` (replacing the generic AppleScript scroll icon), upgraded banners to 3-line Title / Subtitle / Body hierarchy with top pending package previews and middle-dot separators, added click-to-open `macup://` deeplinks (`macup://attention`, `macup://report`, `macup://rollback`, `macup://autopilot`) opening your preferred terminal with zero privacy prompts, and added `macup notify [status|setup|--test]`, `macup open [macup://route]`, and `macup report --tab <tab>`.
- **`--only` Group Aliases & `macup providers [--active]`:** `--only` now matches step numbers, exact IDs, or group aliases (`python`, `go`, `node`, `k8s`, `jvm`, `ruby`, `editors`) with clear notes if a tool is missing or disabled; `macup providers` sorts active tools first with Autopilot tiers, `disabled` status, `--active`, `--md`, `--json`, and 7-bit ASCII `--plain`.
- **Per-Step Timeouts & Dynamic Scheduling:** Added a 15-minute per-step timeout ceiling in Autopilot, automatic dependency-cycle checks so misconfigured steps cannot hang, and dynamic waiting so dependent steps only wait when Homebrew actually has outdated formulae or casks.
- **Corporate CA Certificates, Live Proxies & PAC Diagnostics:** Trusts `SSL_CERT_FILE` (corporate CA bundle) alongside macOS system certificates, blocks redirects to local or private network addresses, reads live macOS System Settings proxies during Autopilot runs, and reports Proxy Auto-Config (PAC) URLs in `macup doctor`.
- **Dry-Run Exit Parity & 8-Editor Snapshots:** Tracks pending update counts explicitly for `macup check --exit-code` and `macup status`; `macup snapshot` reads `extensions.json` across all 8 editors without launching editor CLIs, detects Workbrew prefixes, and prioritizes `$GOBIN`.
- **CI Guardrails, Toolchain Auditability & Doctor CoW Checks:** Added a CI file-size check (`< 1,000` lines per Go file), pinned `GOTOOLCHAIN=local` with explicit Go version and binary build-info logging across CI and Release workflows (plus release-tag vulnerability checks), surfaced the compiled Go version and read-only APFS CoW volume readiness in `macup doctor`, and added race-detector test suites covering all 65 providers, Brew fetch retries, offline waits, corporate TLS/PAC, non-APFS/cross-volume refusal, TUI recovery/picker, and pre-flight checks.

### Changed

- **Broader Automatic Network Retries:** Added automatic retries on temporary network errors across ecosystem updaters, git plugin pulls, `supabase-cli`, `bun`, `cargo`, `nvm`, `sdk`, shell plugins, 8-editor extension updates, `nvim-lazy`, `vim-plug`, and `softwareupdate -l`, merging partial output without duplicates.
- **Claude Code Without Homebrew:** `claude-code` now runs even on Macs without Homebrew (checking Brew Cask → Brew npm → native `~/.local/bin/claude`), and user-bin `PATH` setup no longer depends on Homebrew.
- **TUI Polish & Menu-Bar Scripts Without Xcode Popups:** Persisted Live DAG scroll position, added wide-mode `Enter` full-log view, added a rollback-scope notice on non-Brew rows in Changes, standardized 1-cell step icons, updated Zsh/Bash/Fish completions with `--force`, `notify`, `open`, `report --tab`, and `--only` group aliases, and replaced `/usr/bin/python3` in `docs/integrations/*.sh` with `jq` and built-in macOS JavaScript automation (`osascript`) so menu-bar widgets never trigger Xcode Command Line Tools prompts.
- **Smarter App Adoption & Verified Zero-Popup Quit/Reopen:** Made Tab 6 Apps and Tab 3 Attention adoption prompts open-app aware with optional verified quit, update, and reopen (`[u]`/`[y]`, using zero-popup user-owned termination, exit polling that refuses to overwrite running apps, an ancestor guard that never quits your active terminal/IDE, and safe bundle-path reopen); added per-app Tab 6 outcome status (`adopted`, `open`, `disabled`, `failed`) in rows, the bottom inspector, and breakdown toasts (replacing `"No apps were adopted"`), auto-unchecking resolved/disabled/failed rows while keeping open apps selected for immediate follow-up, plus `f`/`F` filter cycling and clickable Filter / Approve header pills.
- **Codebase Simplification & Website Polish:** Split Go files over 1,000 lines and removed duplicate updater, download, plain-output, and scroll helpers (~3,400 net lines removed); added the interactive `v6.2.0` release modal, Dark/Light preview toggle across all 4 tabs, and a clickable macOS notification banner preview on the website's Autopilot tab.

### Security

- **Isolated Working Directory & Locked Retries:** Built-in updaters, snapshots, and `r`/`R` retries run inside a per-user `0700` working directory so stray files in your current folder cannot hijack tools (`[[custom_steps]]` preserve your folder or accept `dir`); live retries hold `macup.lock`, while dry-run retries stay strictly read-only.
- **Locked 65-Provider Autonomy Tiers & Ownership Checks:** Assigned every provider to a tested Autopilot tier (`12` safe-anytime, `29` idle-only, `24` manual-only), required root-ownership checks for opt-in `macports`, validated SDKMAN! directories and Homebrew Cellar symlinks for `nvm.sh`, and ignored relative `PATH` entries during snapshots.
- **Private `0600` Files, Zero-Secret LaunchAgent & Redact-Before-Truncate:** Set `0600` permissions on the LaunchAgent plist, snapshots, and version caches; restricted LaunchAgent env vars to a non-secret allowlist (never saving tokens or proxy passwords); validated webhook URLs before reading Pushover secrets; redacted secrets before truncating logs, TUI status lines, and webhooks; and stripped untrusted terminal escape codes across step output.

### Fixed

- Fixed `macup settings` and `macup init` wiping corporate environment variables (`SSL_CERT_FILE`, `HOMEBREW_API_DOMAIN`, `CARGO_HOME`) from existing LaunchAgent plists.
- Fixed `MACUP_STALL_SECS=0` being ignored, explicit connectivity endpoints being overwritten, macOS update pending counts being double-counted, cask wait checks diverging, and a rare dependency-notification deadlock.
- Fixed Setapp and JetBrains Toolbox app-audit guards, single-call Homebrew Caskroom cleanup, `gcloud-cli` `:latest` cask updates, `uv 0.13+` Python upgrade detection, `nvm.sh` Homebrew symlinks, `mise` wrapper detection, `/usr/local/go/bin/go` hygiene lookup, History/Steps/Logs scroll sync, and silent error masking in `docs/integrations/macup.15m.sh`.
- Fixed captive-portal TLS mismatches and HTTP `511` being treated as online, `macup check --exit-code` returning `0` or overwriting cached state while offline, daemon runs overwriting saved state during outages, `r`/`R` retries ignoring `Ctrl+C` or mutating packages inside dry-run reports, sudo keepalive goroutines outliving early exits, webhooks hanging after `Ctrl+C`, and temporary Wi-Fi drops triggering false package quarantines.
- Fixed disabled Homebrew casks (such as `muse`) still being offered as adoptable across Tab 6 Apps, Tab 3 Attention, Overview, `macup adopt`, and `macup doctor` (with runtime disabled-cask detection as a fallback), and fixed macOS app extensions (`Contents/PlugIns/*.appex`) and `Contents/XPCServices/` helpers falsely marking closed apps as `[open]`.
- Fixed APFS Copy-on-Write cask backups silently falling back to full copies on same-volume non-APFS filesystems, switched cask restores to copy into a hidden sibling before swapping (with automatic standard-copy fallback and retryable failed snapshots so temporary errors never lock out recovery or let cleanup delete prior kegs), fixed cross-volume formula quarantine moves using APFS clone flags, evicted CoW-ineligible, vanished, and post-preflight snapshot-failed staged casks immediately without 15-minute retry loops, and ensured `Ctrl+C` during post-upgrade verification never triggers false rollbacks or quarantines.
- Fixed macOS app adoption and upgrade edge cases: switched app-to-cask matching to Bundle-ID-first identity matching (indexing `:uninstall` and `:zap` preferences/saved-state Bundle IDs), refusing ambiguous colliding `.app` names, Bundle ID contradictions (such as Telegram Desktop `com.tdesktop.Telegram` vs Homebrew's `telegram` `ru.keepcoder.Telegram`), and `target:`-renamed casks that would install duplicate apps, with upfront identity refusal before adopting, downloading, or upgrading; preserved `--appdir` when adopting apps outside `/Applications` (such as `~/Applications`) so Homebrew updates them in place; excluded `.pkg`-only casks from adoption; added on-disk `Info.plist` version checks so self-updating apps (Discord, Chrome, Slack, VS Code, Plex) are never silently downgraded; added fail-closed checks for apps running from alternate self-updater paths and mid-run reopened apps; and added LaunchServices re-registration (including `macup.app` icon and `macup://` deeplink registration) plus regression-only macOS Gatekeeper checks and timeout-safe code-signature verification so large bundles do not falsely roll back.
- Fixed cached/deferred cask upgrades (`[u]`/`[U]` and Autopilot Flush) skipping APFS backup, verification, rollback, version-aware quarantine, and configured `greedy_casks` flags (and fixed duplicate `.app.app` paths when flushing staged casks); added single-instance locking and automatic broken-version snoozing to manual cask rollbacks; fixed same-app cask migrations and vendor signing-transfer retries (`[r]`); protected staged cask caches during Homebrew cleanup while filtering third-party tap formulae so untrusted taps do not abort cleanup and parsing dry-run `"would free approximately"` estimates; added read-only broken Caskroom/CLI link and stale Dock icon checks to `macup audit --deep` and `macup doctor` (`Brew hygiene`); and fixed Homebrew Cask post-install `xattr -dr`, Zsh first-`<Tab>` autoload completions, clean `--md` stdout, read-only `macup check --exit-code`, fresh-install `macup status --json`, `macup icons --mode`, macOS `~/Downloads` privacy-prompt avoidance, pure ASCII `--plain` sudo prompts, and idle HTTP socket cleanup.

---

## [6.1.1] - 2026-12-01

### Added

- **Safe Touch ID Disable (`macup touchid --disable`):** Implemented `runner.DisableTouchID` and `runner.BuildDisabledSudoLocalContent` (`internal/runner/sudo.go`), wired `--disable`/`disable` in `cmdTouchID`, added per-subcommand `macup touchid --help`, updated Zsh/Bash/Fish completions, and added unit tests covering zero-residue Touch ID-only removal, preserving unrelated custom PAM entries (such as `pam_reattach.so`), symlink rejection, and refusing to modify Apple's `/etc/pam.d/sudo`.
- **Dedicated Interactive Documentation Portal (`/macup/docs/`):** Built a zero-dependency, canvas-first documentation site (`docs/docs/index.html`, `docs/docs.css`, `docs/docs.js`) organized into 6 task-first Guide & Reference chapters with a 3-card Start Here chooser, a 4-tab Reference Workbench (`CLI & Flags` defaulting to 5 everyday commands, `config.toml` starting with a 10-line Starter tab, `Work Macs & Doctor` with all 13 checks, and `Security & Privacy` with exact outbound network endpoints and runtime paths), progressive `<details>` drawers, multi-word tokenized search (`/` & `⌘K`, `Enter`/`Shift+Enter` highlight cycling, auto-opening matching drawers and nested tabs), a zero-dependency real-terminal syntax highlighter (`zsh`, `toml`, `toml / zsh`, `json` with macOS dots and `$`-free Copy), and a single-row mobile Search + `Jump ▾` drawer with stacked reference tables.
- **Dedicated Editorial Changelog Page (`/macup/changelog/`):** Built and refined a visual-twin release history page (`docs/changelog/index.html`, `docs/changelog.css`, `docs/changelog.js`) featuring a canvas-first reading column, sidebar-integrated search and category filters (`All`, `Added`, `Changed`, `Security`, `Fixed`), a syntax-colored `$ brew upgrade --cask macup` pill, latest release expanded upfront, scannable Highlights + auto-opening full release drawers for earlier releases, and a single-row mobile Jump & Filter drawer.
- **Structured GitHub Feedback Flows & 100% Community Health:** Added `.github/ISSUE_TEMPLATE/feature_request.yml`, `.github/ISSUE_TEMPLATE/config.yml`, `.github/PULL_REQUEST_TEMPLATE.md`, `CODE_OF_CONDUCT.md`, enabled GitHub Discussions, wired unified `Overview · Docs · Changelog` navigation across all three GitHub Pages views, and added non-intrusive Feedback links and end-of-page callout cards.
- **Cookie-Free Pages Analytics (GoatCounter + SRI):** Added SRI-pinned, cookie-free GoatCounter pageview counting (`count.v5.js`) across `/`, `/docs/`, and `/changelog/`, clarifying on `/docs/` that the `macup` CLI itself collects zero telemetry.
- **Go Native Fuzz Tests:** Added `FuzzParsePlist` (`internal/plist/fuzz_test.go`) and `FuzzSanitizeText` (`internal/ui/fuzz_test.go`) to continuously fuzz the pure-Go binary/XML plist parser and CWE-150 ANSI/7-bit ASCII terminal sanitizer.

### Security

- **Patched Go `1.26.x` CI & Release Toolchain:** Switched `.github/workflows/ci.yml` and `.github/workflows/release.yml` from exact `go-version-file: go.mod` (`go1.26.0`) to `go-version: "1.26.x"` (`check-latest: true`), eliminating 28 `go1.26.0` stdlib CVEs caught by `govulncheck` and ensuring releases compile with the latest security-patched Go `1.26.x` compiler (`go1.26.11`).
- **SLSA Level 3 Build Provenance, CodeQL, OpenSSF Scorecard & Dependabot:** Added `actions/attest-build-provenance` to `.github/workflows/release.yml` (verifiable via `gh attestation verify`), `govulncheck` to CI, CodeQL Go SAST (`.github/workflows/codeql.yml`), OpenSSF Scorecard (`.github/workflows/scorecard.yml`, achieving `10/10` on 11 checks), `.github/dependabot.yml` (`gomod` + `github-actions`), GitHub Secret Scanning + Push Protection + Dependabot Security Updates, top-level `permissions: {}` + Node 24 SHA-pinned actions across all workflows, and SSH-signed verified commits & tags.

### Changed

- **Streamlined, High-Trust `README.md`:** Reduced `README.md` from 471 to ~200 lines by eliminating duplicated reference manuals in favor of verified deep links into `/docs/`, trimming the badge row to 4 uniform `flat-square` badges (`CI`, `OpenSSF Scorecard`, dynamic `Release`, `MIT`), elevating **Safety, Verification & Uninstall**, documenting explicit rollback scope boundaries, and standardizing `<10ms` local-cache status timing across `README.md` and `docs/integrations/README.md`.
- **Hardened GitHub Pages Workflow:** Split `.github/workflows/pages.yml` into separate `build` and `deploy` jobs with minimal job-level permissions to eliminate transient artifact-API deployment races.
- **Dependency Update:** Bumped `github.com/charmbracelet/x/ansi` from `v0.11.6` to `v0.12.0` (`#1`).

---

## [6.1.0] - 2026-11-30

### Added

- **Interactive Rollback Parity, Code-Signing Identity Guard & Snooze Parity:**
  - Shared `buildRollbackHooks` across both interactive runs and Autopilot (`cmd/macup/rollback_hooks.go`): interactive `macup` runs now automatically preserve Homebrew Cellar kegs and create instant APFS Copy-on-Write backups for pure-`.app` casks across `/Applications`, `~/Applications`, and quoted `HOMEBREW_CASK_OPTS --appdir` paths, running post-upgrade verification with automatic rollback and 3-strike quarantine on failure.
  - Added pure-Go `LC_RPATH` resolution (`@rpath`, `@loader_path`, `@executable_path`, scoped `/usr/lib/swift/libswift*.dylib` exemption) to Mach-O dylib verification and a TCC-free `/usr/bin/codesign -dv` **`TeamIdentifier` + `CFBundleIdentifier` continuity guard** (`internal/automate/verify.go`) that detects signing-identity swaps or dropped bundle IDs and rolls back automatically.
  - Interactive runs now honor `rules.json` snoozes for formulae and casks by default (bypassable with `--include-snoozed`).
- **Brew Intelligence & Corporate Survival Kit:**
  - Zero-network `depends_on :macos` guard (covering macOS 15 Sequoia, macOS 26 Tahoe, and macOS 27 Golden Gate) prevents doomed cask downloads and surfaces clear `macOS XX+` badges.
  - Added opt-in `defer_major_casks` config toggle and promoted `greedy_casks` default to `"auto-updates"` (`--greedy-auto-updates`) so self-updating casks are tracked accurately without `:latest` churn.
  - Added **Workbrew wrapper precedence** (`HOMEBREW_FORCE_BREW_WRAPPER` / `/opt/workbrew/bin/brew`) and **MDM / root-owned `.app` auto-protection** (skipping managed apps from auto-upgrade and adoption).
  - Added structured Brew error triage (`internal/providers/brew_errors.go`) for SHA-256 mismatches, Cloudflare 403 / GitHub 403 rate limits, and `ghcr.io` registry failures with kind-aware fix hints.
  - Expanded **`macup doctor` to 13 checks**: added `$PATH` binary shadowing detection, Intel + Apple Silicon dual-Brew coexistence checks, Workbrew & MDM app counts, and zero-network-when-idle read-only corporate TLS/Proxy diagnostics (with `System.keychain` PEM export guidance).
- **Depth-2 Apps, Rosetta Go Tools, `mas` v4, CLT, Webhooks & Automation:**
  - Upgraded `/Applications` & `~/Applications` audit to **depth-2 directory scanning** (`scanAppBundlesDepth2`) with deduplication and honest `UpdateSource` attribution.
  - Expanded `macup audit --deep` with `RosettaGoTools` detection and ARM64 Homebrew cask migration hints.
  - Unified **`macup pin` / `unpin`** with `--list`, `--app`, `--go`, and `--mas` flags (`ignore_mas`, `ignore_go_tools`, `ignore_apps`, `ignore_casks`, and `brew pin`), reading Caskroom and pinned state without unnecessary subprocesses.
  - Added `mas` v4 error triage, `ignore_mas` exclusions, copyable `sudo softwareupdate -i "<label>"` commands, **`BSI` (Background Security Improvement)** and **`CLT`** tags, opt-in rebootless `install_macos_clt = true`, and `$GOBIN` `go install <pkg>@<old>` undo hints.
  - Wired `stall_sec` (`StallTimeout`, `0` disables) for silent-hang detection on active subprocesses (excluding naturally quiet installers/compilers), added webhook format presets (`auto` / `json` / `slack` / `discord` / `ntfy` / `pushover`), and added `CustomStep` `requires` + `interval` gating.
  - Added live **Settings Studio → LaunchAgent sync** (reconciling `dev.macup.agent.plist` on save), **`macup check --exit-code`** (CI/script exit code `0` clean / `10` updates available / `1` error without clobbering `pending.json`), frozen **`macup status --json` (`schema_version: 2`)**, and zero-RAM menu-bar integration scripts for **SwiftBar**, **SketchyBar**, and **Raycast** (`docs/integrations/`).
- **UI/UX v6.1 Integration:**
  - Added global **`D` Doctor overlay** from any tab, 1-cell `Blocked` icon (`\uF05E`/`⊗`/`X`), security-rollback Tab 3 Attention (`team-id!`, `sha256!`, `http 403`, `macOS XX+`, `BSI`, `CLT`, `mdm`, `[b]` rollback, danger `[r]`, zero dead `[u]`), responsive 5/4/3-column Tab 6 Apps with MDM lock indicators and 1-line Selected App Inspector, and zero-row-overhead Live DAG slowest-first fetch elapsed timer (`>10s`, amber `>=30s`).

### Changed

- Updated `macup completion` (Zsh, Bash, Fish), `macup help`, and `DefaultTOML()` with all `v6.1.0` flags, subcommands, and config keys.
- Split oversized source files cleanly under 1,000 LOC (`brew_catalog.go`, `brew_fetch.go`, `status_cards.go`, `settings_schema.go`).
- Hardened `docs/integrations/` SwiftBar and SketchyBar scripts with absolute `$MACUP_BIN` resolution, single-pass JSON parsing, and `|` title sanitization.

### Security

- Added DNS-validated public-IP SSRF `DialContext` on `SendWebhook`, strict host-lock (`api.pushover.net`) for Pushover webhooks, `*url.Error` secret-safe error unwrapping, ASCII header sanitization for `ntfy`, and expanded Slack/Discord/Pushover token redaction in `internal/runner/redact.go`.
- Added mutex-serialized atomic `Store.UpdateDaemonState` to prevent concurrent daemon/interactive state races, serialized `RollbackFormula`, and added `codesign` identity continuity verification before trusting upgraded `.app` casks.

### Fixed

- Fixed tapped formulae (`tap/repo/name`) and `HEAD`/revision formula rollback verification via `brewShortToken` and `DetectCurrentFormulaVersion`, and eliminated duplicate `RecordStrike` increments during daemon rollback.
- Fixed `ParseHomebrewCaskAppDir` splitting quoted paths with spaces (`splitShellWords`), newest-`ModTime` Homebrew 7 JWS catalog selection, `cloudflared` Cloudflare-403 false positives, SafeMode `.pkg` cask MDM false positives, and `prefetch.go` CLT double-counting into critical macOS updates.
- Fixed `macup check` overwriting `pending.json`, bounded Help/Doctor/Changelog modal scrolling and mouse border clicks, narrow Tab 3 accordion keybindings, Tab 6 Rosetta version shadowing, duplicate unsaved pills in Settings Studio, and `--plain` ASCII footer purity.

---

## [6.0.0] - 2026-11-29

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
  - **Smart Context-Aware Footers Across All Tabs & Overlays:** Rebuilt bottom navigation footers across all 7 report tabs, modals/overlays, standalone `macup settings`, and standalone `macup autopilot` so only keybindings valid for the active tab, live selection state, and focused row are shown.
  - **NEON DAG // SECRET ARCADE 2.0 & Universal 5× Brand Emblem Unlock:** Clicking the top-left brand emblem 5× in `macup report`, `macup settings`, or `macup autopilot` (or `:` → `arcade`) unlocks a 30 FPS warm-neon terminal arcade with sub-column velocity glide steering (`←`/`→`/`a`/`d`, `Shift` dash, `↓`/`s` brake, 1:1 mouse click/drag piloting), plasma blasters (`Space`/`↑`/`w`/`k`) + toggleable **Auto-Fire (`f`)**, responsive viewport-filling arena sizing up to `92×34`, Boss Waves every 3rd wave (`STALE LOCK`, `KERNEL PANIC`, `DYLD HYDRA`, `ZOMBIE CASK`) with live HP bars & `bosses_slain` persistence in `~/.local/share/macup/arcade.json`, animated cyberpunk skyline + dynamic thruster pulse, and rank progression.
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
- **GitHub Pages Responsive Landing Page, Upgraded macOS App Icon & SEO/GEO Package (`docs/`, `.github/workflows/pages.yml`):**
  - Built a zero-dependency responsive showcase (`docs/index.html`, `docs/styles.css`, `docs/app.js`) across `320px–1920px` viewports: 42/58 single-viewport (`100dvh`) desktop split with Dark/Light macOS studio mesh backdrop, compact `1024px–1279px` split, short-window 2-column scroll preservation, centered tablet editorial spine + 3-column bento bar, and mobile above-the-fold layout (`env(safe-area-inset-*)`, native-style 4-segment switcher, icon-only copy button below `360px`, dynamic horizontal command scroll fade masks, vertical-scroll-safe touch swipe gestures, mobile thumb-zone lightbox dock with body scroll lock, and footer `Docs`/`Changelog` links).
  - Added a navbar **Star on GitHub** CTA with amber star micro-interaction and cached live star-count hydration (`api.github.com/repos/HMarzban/macup`, silent on localhost/private repos), inline `Homebrew` / `Go 1.26+` / `Source` install deck, preloaded 4-view Retina preview switcher (`Overview`, `Live DAG`, `Autopilot`, `Themes`), and keyboard/touch-navigable lightbox.
  - Designed an upgraded geometric macOS squircle app icon (`docs/favicon.svg`, `docs/apple-touch-icon.png`, `docs/icon-512.png`), `1200×630` OpenGraph/Twitter social card (`docs/og-image.png`), JSON-LD + `robots.txt` + `sitemap.xml` + `llms.txt` + `site.webmanifest`, and a SHA-pinned GitHub Actions Pages deployment workflow.
- **Build Provenance & OSS Release Infrastructure:** Added `-ldflags` build commit/date injection into `macup --version` and `macup doctor`, MIT `LICENSE`, `AGENTS.md`, `SECURITY.md`, `CONTRIBUTING.md`, GitHub bug report template, `macos-latest` GitHub Actions CI (`gofmt`, `go vet`, `-race`, cross-builds, GoReleaser validation), and `.goreleaser.yaml` (macOS `arm64`, `amd64`, universal binary, SHA-256 checksums, and Homebrew Tap Cask).

### Changed

- Overhauled `README.md` with cognitive funneling (app icon, static badges, dark/light hero, `<30s` Quickstart, outcome-first capabilities, comparison table, 5-lane auto-detected provider matrix, runnable workflows, requirements & caveats, and 7 collapsible reference drawers verified against the Go codebase).
- Updated Go module path to `github.com/HMarzban/macup` for standard `go install` compatibility.
- Removed hardcoded personal default for `supabase_filter` (defaults to `""`).
- `final-check` now reports only runtimes actually installed on the machine and handles Homebrew-less Macs cleanly.
- `macup touchid --enable` verifies macOS 14 Sonoma+ before modifying `/etc/pam.d/sudo_local`.
- Normalized all Go source files with `gofmt`, added `make fmt` / `make fmt-check` and a `gofmt` gate in CI.

### Security

- **Full Pre-Public OWASP & macOS AppSec Hardening Pass (with 7 Cross-Package `security_test.go` Regression Suites):**
  - **Command, Shell & AppleScript Injection Elimination (OWASP A03):** Replaced unsafe Bash `compgen -W` dynamic completion with `while IFS= read -r` + `cut -s -f1`, sanitized completion producers, and added `--` to Zsh `_values`; added `--` option terminators before `argv` in `/usr/bin/osascript` (`quitAppGracefully` & `SendNotification`) and before package/path operands in `brew`, `/bin/cp`, `codesign`, `go install`, and `open`; eliminated Go `%q`/unquoted `%s` interpolation in `bash -c` (`nvm`, `final-check`, `housekeeping`) via POSIX positional parameters (`"$1"`, `"$2"`, `"$3"`) + strict Node version/Go module/Brew token validation.
  - **Privilege, PATH & Daemon Hardening (OWASP A01 / A05):** Removed CWD binary hijacking in `ExecRunner.LookPath` (`lookPathIn` now requires absolute `PATH` dirs); pinned SIP-protected `/usr/bin/sudo`, `/usr/bin/osascript`, `/bin/launchctl`, `/usr/bin/codesign`, `/usr/bin/pmset`, `/bin/ps`, `/usr/sbin/ioreg`, `/usr/sbin/scutil`, `/usr/sbin/ipconfig`, `/sbin/route`, `/usr/bin/open`, `/usr/bin/sw_vers`, and `/bin/bash`; upgraded `EnableTouchID` to write `<pamDir>/sudo_local` atomically with `0444 root:wheel`, symlink rejection, and commented-`#auth` handling; hardened `RotateDaemonLog`, `AcquireLock`, `CreateLogFile`, `HealStaleBrewLocks`, and `pruneAgedSubdirs` with `O_NOFOLLOW`/`Lstat` symlink checks and `0700`/`0600` permissions; fixed `macup doctor` to probe `flock` directly without recommending `rm macup.lock`.
  - **Secret Redaction & Policy Enforcement (OWASP A02 / A04 / A09):** Fixed `RedactSecrets` fast-skip bug that missed standalone `github_pat_*` tokens, expanded coverage (standalone Bearer/Basic, URL query secrets, single-cred URLs, toolchain secret env vars, GitLab/PyPI/Supabase/Slack/AWS STS tokens), and wired redaction across logs, DAG problems/headlines/activities, errors, and webhook payloads; blocked `CustomStep.CheckCmd` in `BuildStepsForMode(..., safeMode=true)`, duplicate step IDs, `supabase-cli` policy bypasses, `RiskHigh` critical-runtime minor auto-apply, version downgrades, and quarantined/snoozed/manual-only staged casks.
  - **SSRF, Parser DoS & Terminal/Markdown Injection Protection (OWASP A10 / CWE-150):** Enforced HTTPS-only public-IP DNS-validated `http.Client` (`DialContext` + redirect checks) on Sparkle `SUFeedURL` & Electron `app-update.yml`, HTTPS-only validation on `DownloadURL` before `open --`, HTTPS + no-redirect on `SendWebhook`, and proper `GOPRIVATE`/`GONOPROXY`/`GONOSUMDB`/`GOPROXY` segment-prefix matching; added DAG-bomb node/byte/cycle budgets to `internal/plist` (`bplist00` + XML) and regular-file caps + `defer recover()` to Mach-O/plist/settings readers; added unconditional `StripTerminalControl` (ANSI/CSI/OSC/C0/C1) to `SanitizeText` & `OSCLink`, `EscapeMarkdown`/`EscapeMarkdownCell` across `--md` exports, `state.WriteAtomic` `0600` for `arcade.json`, and boundary/nil panic guards.
  - **CI/CD Supply Chain & Dependency Hygiene (OWASP A08):** Pinned all GitHub Actions across `ci.yml`, `release.yml`, and `pages.yml` by immutable 40-char commit SHA with `persist-credentials: false`, pinned GoReleaser `v2.20.3`, moved `go vet`/`go test`/completion builds out of `HOMEBREW_TAP_TOKEN` scope in `release.yml`, scoped job permissions, switched `xattr -dr` → `xattr -d`, added reproducible `-buildid=` + `{{.CommitDate}}`, and upgraded transitive `golang.org/x/text` to `v0.44.0` + `go mod tidy`.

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
