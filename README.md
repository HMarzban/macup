<div align="center">
  <a href="https://hmarzban.github.io/macup/">
    <img src="docs/favicon.svg" alt="macup app icon" width="64" height="64" />
  </a>

  <h1>macup</h1>

  <p>
    <strong>Update Homebrew, dev toolchains, editor extensions, and Mac apps in parallel — with scheduled Autopilot and offline rollback.</strong>
  </p>

  <p>
    <a href="https://github.com/HMarzban/macup/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/HMarzban/macup/ci.yml?branch=main&label=CI&style=flat-square" alt="CI" /></a>
    <a href="https://scorecard.dev/viewer/?uri=github.com/HMarzban/macup"><img src="https://img.shields.io/ossf-scorecard/github.com/HMarzban/macup?label=OpenSSF%20Scorecard&style=flat-square" alt="OpenSSF Scorecard" /></a>
    <a href="https://github.com/HMarzban/macup/releases/latest"><img src="https://img.shields.io/github/v/release/HMarzban/macup?style=flat-square&color=5CD4E8" alt="Latest Release" /></a>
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
    <img src="docs/demo.gif" alt="macup terminal walkthrough showing parallel macOS updates, 7-tab interactive report, Doctor self-check, Autopilot control plane, offline rollback, and adaptive themes" width="860" />
  </a>
  <br />
  <sub>22-second walkthrough: parallel updates, 7-tab report, Doctor checks, Autopilot guards, and offline rollback · <a href="https://hmarzban.github.io/macup/demo.mp4">Watch full-HD MP4</a></sub>
</p>

## Quickstart

```zsh
# 1. Install the universal macOS cask + Zsh, Bash, and Fish completions
brew install HMarzban/tap/macup

# 2. Preview available updates (read-only — changes nothing)
macup check

# 3. Run parallel updates and review the 7-tab report
macup
```

Run `macup init` for guided first-run setup. Also available via [`aqua`](https://aquaproj.github.io/) / [`mise`](https://mise.jdx.dev/) (`aqua g -i HMarzban/macup` or `mise use -g aqua:HMarzban/macup`), or from source with Go 1.26+. `go install github.com/HMarzban/macup/cmd/macup@latest` is unpinned and may include development changes. See [Install & First Run](https://hmarzban.github.io/macup/docs/#quickstart) for all install methods, completions, and Touch ID `sudo`.

## Update Plan, Menu Bar & Team Reports

For a non-interactive first run, create a starter configuration, refresh the local cache, and review the ranked update plan before choosing what to run:

```zsh
macup init --quick --dry-run    # Preview setup
macup init --quick              # Create a missing config without prompts
macup check                     # Refresh the local cache
macup plan                      # Review the proposed updates
macup -i                        # Choose which steps to run
```

Quick setup leaves existing settings, shell files, Touch ID, and scheduling alone. The guided wizard is still available with `macup init`.

**Upgrading from v6.2 or v6.3.** Keep your existing configuration, schedule, snoozes, and quarantine records (`macup init --quick` preserves valid dotfile symlinks to regular config files). If upgrading from v6.2, run `macup check` once to refresh cached results before reviewing a plan or collecting a fleet report. Check `macup rollback --list` after an interrupted upgrade; a failed restore stays available for retry beyond the normal retention period, and macup flags any new Homebrew receipt found after restoring an app.

**Update plan.** `macup plan` groups cached findings by security urgency, items to review, and routine updates. Each entry shows risk, impact, and what rollback would require. For example, a security fix that changes a major version still warrants a compatibility check. Run `macup rollback --list` to see actual backups. Snoozed and blocked items stay out of the plan. Use `macup plan --json` or the `recommendations` field in `macup status --json` for scripts. A full `macup check` refreshes the cache. A filtered check or `check --exit-code` leaves it alone.

**Menu bar.** Run `macup menubar` in a graphical macOS session. Leave the command running or choose **Quit macup menu** to stop it. It reads the local cache every minute. **Refresh cached status** rereads the cache. **Check for updates** opens a check in Terminal. No login item is installed. Use `macup menubar --plain` or `--json` for a single snapshot.

### Team policy and offline reports

Share the following optional section in each Mac's `config.toml`. The example limits background work to downloads or off. The default for `prefetch_only` is `false`. Manual updates remain available.

```toml
[team]
prefetch_only = true
max_check_age_hours = 24
max_security_findings = 0
```

Choose an alias for each device. Run the first two commands on each Mac, changing the alias and file name. Collect the JSON files through your own process and run the last command on the reviewing Mac.

```zsh
macup check
macup fleet report lab-01 --json > lab-01.json
cat lab-01.json lab-02.json | macup fleet summary --exit-code
```

The summary applies the reviewing Mac's policy. Reports contain the alias, last check time, settings, counts, and review reasons. They omit the hostname, paths, and package names. No reports are uploaded. Missing, partial, stale, or future-dated checks, disabled or unconfirmed security checks, and policy violations require review. To confirm advisory coverage, keep `report_macos` and `check_security_advisories` enabled (without disabling `macos-updates` or `brew-upgrade`) before checking. Security counts include snoozed high or critical Homebrew formula fixes and actively exploited macOS issues. Counts cover cached findings only. Local settings and reports are editable and provide no device attestation.

Both fleet commands accept `--json` and `--exit-code`. With `--exit-code`, a review returns 10 and a pass returns 0. Invalid input returns 1 or 2. Summary accepts up to 10,000 uniquely labeled reports and 8 MiB total.

## Highlights

- **Parallel updates across 65 providers:** Updates Homebrew/Workbrew, language toolchains, editor extensions, Mac App Store, and containers in parallel (**22 core + 43 auto-detected ecosystems**). — [Supported tools →](https://hmarzban.github.io/macup/docs/#ecosystems)
- **Opt-in `launchd` Autopilot:** Scheduled background runs with no resident daemon and zero macOS privacy prompts; skips low battery, Low Power Mode, metered networks, active calls, or high CPU load using 3 autonomy tiers (`safe-anytime`, `idle-only`, `manual-only`). — [Autopilot guide →](https://hmarzban.github.io/macup/docs/#autopilot)
- **Network drop recovery:** Handles Wi-Fi, Personal Hotspot, VPN, and captive-portal interruptions with shared offline waits, automatic retries, `net` badges, and one-key `R` retry from the report.
- **Guarded upgrades & offline rollback:** Defers open GUI apps (with zero-popup verified quit & reopen when you approve from the report), verifies app bundle identity before adopting or upgrading, skips MDM/root-owned, disabled, and incompatible macOS casks, keeps 7-day Homebrew backups and APFS app snapshots for eligible pure-`.app` casks, and rolls back failed launch or code-signing checks automatically. A formula backup is lost if `brew cleanup` or a later upgrade removes the old version. — [Rollback guide →](https://hmarzban.github.io/macup/docs/#rollback)
- **Corporate Mac support:** Uses Workbrew wrappers, trusts `SSL_CERT_FILE` corporate CAs and live macOS proxies, skips MDM-managed apps, classifies proxy/403/SHA-256 errors, and includes a 13-check `macup doctor`. — [Work Macs & Doctor →](https://hmarzban.github.io/macup/docs/#corporate)
- **Interactive TUI, security triage, release notes & scriptable CLI:** 7-tab terminal report with 6 adaptive themes (`macup settings`), unified in-place popovers and live streaming task modals with inline Touch ID or password authentication, Attention `[f]` quick-fixes, security priority triage for Homebrew CVEs and macOS KEV advisories (Apple SOFA v2), on-demand release notes (`n`), clickable `macup.app` notifications (`macup notify --test`), plus `--json`, `--md`, `--plain`, `--exit-code`, prompt badges, and SwiftBar/SketchyBar/Raycast scripts. — [Integrations →](https://hmarzban.github.io/macup/docs/#integrations)

## Why `macup`?

| Capability | `macup` | `brew upgrade` | `topgrade` |
|---|---|---|---|
| **Scope** | macOS: Brew, toolchains, editors, Mac App Store, `/Applications`, services | Homebrew only | Cross-platform packages & tools |
| **Execution** | 5-lane parallel DAG | Sequential upgrades | Sequential steps |
| **Background mode** | Opt-in `launchd` Autopilot + privacy-prompt-free macOS guards | None built-in (external cron/`launchd`) | None built-in (external cron/`launchd`) |
| **Rollback** | 7-day Homebrew backups + APFS app snapshots + launch/signature checks | Manual reinstall | None |
| **Running GUI apps** | Defers open casks; applies after quit | Can interrupt open apps | Delegates to `brew` |
| **UI & scripting** | Interactive 7-tab TUI + `--json` / `--md` / `--plain` | Plain stdout | Plain stdout |

## What It Updates

Covers **65 providers** (**22 core + 43 auto-detected**). Optional ecosystems stay dormant unless installed, standalone updaters skip Homebrew-managed tools and Apple system paths (`/usr/bin/gem`, `/usr/bin/python3`), and `macup providers` lists active/dormant status and autonomy tiers. See the [full provider list](https://hmarzban.github.io/macup/docs/#ecosystems).

| Group | Auto-Detected Tools |
|---|---|
| **Apps & Package Managers** | Homebrew / Workbrew formulae & casks, MacPorts (`port`, opt-in via `update_macports = false` default + root-owned check), Nix user profiles (`nix profile`), Mac App Store (`mas`, skips Xcode by default), macOS Software Update (report-only; opt-in Xcode Command Line Tools), unmanaged `/Applications` & `~/Applications` audit (Brew catalog, Sparkle, Electron) |
| **JavaScript / TypeScript** | `nvm` (Node/npm), `fnm` (`nodejs.org`), `volta` (global packages), `npm` globals (user-installed), `bun` + globals, standalone `deno`, `pnpm` & `yarn` globals, Claude Code |
| **Python & Data Science** | `uv` tools (+ standalone `uv` self-update & patch-safe `uv python upgrade`), `pipx`, standalone `poetry` & `pdm`, `pixi` + globals, user-writable `conda` / `mamba` (`base` manager only), git-backed `pyenv` & plugins |
| **JVM, Systems & Polyglot** | `sdkman` (Java, Maven, Gradle, Kotlin, Scala, sbt), `coursier`, `jbang`, `rustup` + `cargo-update`, Go (`$GOBIN`), `rbenv`, user `RubyGems` (skips Apple system Ruby), `.NET` tools, Elixir (`mix`), PHP (`composer`), `flutter`, `ghcup`, `juliaup`, `opam`, `elan`, `zvm`, plus `mise`, `asdf`, `proto` |
| **Cloud, K8s & CLIs** | `gh` extensions, standalone `gcloud`, `az` extensions, `kubectl krew`, `helm` repos & plugins, `cocoapods` specs, Supabase CLI, `agy`, `tldr` cache, standalone `chezmoi` |
| **Editors & Shell** | VS Code, VS Code Insiders, Cursor, Windsurf, Antigravity, VSCodium, Kiro, Positron extensions; Neovim (`lazy.nvim`), `vim-plug`; `tmux` (TPM); `oh-my-zsh`, `prezto`, `antidote`, `sheldon`, `fisher`, `oh-my-fish` |
| **Containers & Cleanup** | OrbStack, Docker Desktop, Colima, Rancher Desktop, Podman, Raycast, parallel cache housekeeping (`npm`, `npx`, `pnpm`, `yarn`, `bun`, `uv`, `conda`, `go`, `nvm`, `docker`/`podman`), `Brewfile` snapshots, custom `[[custom_steps]]` |

## Everyday Workflows

```zsh
# Pick specific lanes, inspect active providers, or run selected steps / group aliases
macup -i
macup providers --active
macup --only brew,python,go

# Configure scheduled Autopilot and inspect why packages are applied or held
macup autopilot
macup daemon --explain

# Inspect rollback snapshots or restore the last upgrade offline
macup rollback --list
macup rollback --last

# Audit unmanaged /Applications, Rosetta x86_64 binaries & drift
macup audit --deep
macup diff --since 7d

# Machine-readable output for scripts, CI & menu-bar widgets
macup check --exit-code           # 0 = clean, 10 = updates available, 1 = error
macup status --json               # stable JSON schema (schema_version: 2)
```

A run exits `0` on success, `1` when an update, command or `pre_run` hook failed, and `130` when interrupted.

Browse all CLI commands, flags, and TUI shortcuts in the [CLI Reference](https://hmarzban.github.io/macup/docs/#cli) and [TUI Guide](https://hmarzban.github.io/macup/docs/#tui).

<details>
<summary><strong>Screenshots (Dark/Light Report, Autopilot, Theme Studio, Live DAG, Step Picker)</strong></summary>

<br />

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/preview.png" />
    <source media="(prefers-color-scheme: light)" srcset="docs/preview-light.png" />
    <img src="docs/preview.png" alt="macup interactive 7-tab terminal report showing parallel macOS updates, attention triage, system health, and a 5-lane timeline" width="100%" />
  </picture>
  <br /><sub><b>7-Tab Interactive Report (<code>macup report</code>)</b> — Adaptive Dark/Light overview, KPI strip, Autopilot status &amp; 5-lane timeline</sub>
</p>

<table>
  <tr>
    <td width="50%" align="center">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/preview-autopilot.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/preview-autopilot-light.png" />
        <img src="docs/preview-autopilot.png" alt="macup Autopilot Control Plane with live 2x3 macOS environment guards and staged queue" width="100%" />
      </picture>
      <br /><sub><b>Autopilot Control Plane (<code>macup autopilot</code> / <code>P</code>)</b> — Mode toggle, live macOS guards &amp; staged queue</sub>
    </td>
    <td width="50%" align="center">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/preview-settings.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/preview-settings-light.png" />
        <img src="docs/preview-settings.png" alt="macup Preferences and Theme Studio with 6 adaptive themes and live preview" width="100%" />
      </picture>
      <br /><sub><b>Preferences &amp; Theme Studio (<code>macup settings</code> / <code>S</code>)</b> — 6 adaptive themes, icons &amp; live preview</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/preview-dag.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/preview-dag-light.png" />
        <img src="docs/preview-dag.png" alt="macup Live DAG execution with split-pane Step Log Inspector and live retry progress" width="100%" />
      </picture>
      <br /><sub><b>Live DAG Execution</b> — Split-pane Step Log Inspector &amp; live fetch retry progress</sub>
    </td>
    <td width="50%" align="center">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/preview-picker.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/preview-picker-light.png" />
        <img src="docs/preview-picker.png" alt="macup interactive 5-lane Step Picker with live filter and autonomy badges" width="100%" />
      </picture>
      <br /><sub><b>Interactive Step Picker (<code>macup -i</code>)</b> — 5-lane selection, live <code>/</code> filter, autonomy &amp; sudo badges</sub>
    </td>
  </tr>
</table>

</details>

## Documentation

Full guides, searchable CLI tables, and `config.toml` examples live at **[hmarzban.github.io/macup/docs/](https://hmarzban.github.io/macup/docs/)**:

- **[Quickstart & Installation](https://hmarzban.github.io/macup/docs/#quickstart)** — Homebrew, aqua/mise, Go 1.26+, source builds, completions, and Touch ID `sudo`
- **[Autopilot & Background Guards](https://hmarzban.github.io/macup/docs/#autopilot)** — `prefetch` vs `smart-apply`, quiet hours, and macOS guard thresholds
- **[Offline Rollback & Quarantine](https://hmarzban.github.io/macup/docs/#rollback)** — Cellar kegs, APFS CoW `.app` restores, and health/signing gates
- **[Prompts, Menu Bar & Webhooks](https://hmarzban.github.io/macup/docs/#integrations)** — Starship, Zsh, [SwiftBar / SketchyBar / Raycast](docs/integrations/), and Slack/Discord/ntfy/Pushover
- **[CLI Flags](https://hmarzban.github.io/macup/docs/#cli) & [`config.toml`](https://hmarzban.github.io/macup/docs/#config)** — Interactive command filter, starter config, and `[[custom_steps]]`
- **[Work Macs & 13 Doctor Checks](https://hmarzban.github.io/macup/docs/#corporate)** — Workbrew, MDM protection, corporate proxies, and `$PATH` diagnostics

## Safety, Verification & Uninstall

- **Platform & Touch ID `sudo`:** Universal `arm64`/`x86_64` binary for macOS 14+. Opt-in `macup touchid --enable` works on local non-SSH sessions and keeps password fallback.
- **No default background agent:** Installing `macup` creates no LaunchAgent. `~/Library/LaunchAgents/dev.macup.agent.plist` is created only when you enable Autopilot; its default `prefetch` mode is read-only and never runs `sudo`.
- **Rollback scope:** Covers Homebrew formulae and eligible pure-`.app` casks only. Toolchains (`rustup`, `nvm`, `uv`, `sdkman`), `.pkg`/sudo installers, Mac App Store apps, and macOS updates do not create rollback snapshots.
- **Autopilot tiers:** Steps default to manual-only (`safe-anytime`, `idle-only`, `manual-only`). `smart-apply` runs `safe-anytime` steps (plus `idle-only` when your Mac is idle/locked) and skips open GUI apps, `.pkg`/sudo/MDM/major-bump casks, MacPorts, and `[[custom_steps]]`.
- **Privacy & security:** No CLI telemetry and no stored credentials. Uses an isolated owner-only working folder for subprocesses, owner-only symlink-safe state files, app developer-identity verification via `codesign`, `SSL_CERT_FILE` corporate CA trust with HTTPS clients that block local/private network redirects (`check_sparkle_updates = false` and `check_security_advisories = false` disable optional external feeds), automatic secret redaction in logs and webhooks, and CI security checks (`govulncheck`, CodeQL, OpenSSF Scorecard). See [SECURITY.md](SECURITY.md) for details.
- **Gatekeeper / unsigned binary:** `macup` is not notarized with an Apple Developer ID, so the Homebrew cask removes `com.apple.quarantine` on install. To build the stable release from source, check out the `v6.4.0` tag and run `make test && make install`.

<details>
<summary><strong>Verify release binaries &amp; uninstall</strong></summary>

### Verify Release Binaries

Tagged releases are built in GitHub Actions with `CGO_ENABLED=0 -trimpath -buildid=` on the latest patched Go `1.26.x` toolchain and publish SHA-256 `checksums.txt` plus SLSA Build Provenance attestations (`v6.1.1+`):

```zsh
# Verify tarball SHA-256 against checksums.txt
shasum -a 256 -c checksums.txt --ignore-missing

# Verify SLSA Build Provenance attestation
gh attestation verify macup-v6.4.0-darwin-all.tar.gz --repo HMarzban/macup

# Inspect every compiled-in Go module directly from the installed binary
go version -m "$(command -v macup)"
```

### Uninstall

```zsh
# 1. Remove optional Autopilot LaunchAgent and Touch ID sudo entry (safe no-ops if never enabled)
macup schedule uninstall
macup touchid --disable

# 2. Uninstall the cask, optional tap, and local config/state/logs
brew uninstall --cask macup
brew untap HMarzban/tap
rm -rf ~/.config/macup ~/.local/share/macup ~/Library/Logs/macup "$HOME/Library/Application Support/macup"
```

</details>

## Contributing & License

- **Contributing & Development:** See [CONTRIBUTING.md](CONTRIBUTING.md) for `make` targets, tests, and local Apple Silicon install instructions (`make install`), plus [CONTEXT.md](CONTEXT.md), [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md), and [AGENTS.md](AGENTS.md).
- **License:** [MIT](LICENSE) © 2026 HMarzban
