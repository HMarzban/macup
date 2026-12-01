<div align="center">
  <a href="https://hmarzban.github.io/macup/">
    <img src="docs/favicon.svg" alt="macup app icon" width="64" height="64" />
  </a>

  <h1>macup</h1>

  <p>
    <strong>Update Homebrew, dev toolchains, editor extensions, and Mac apps in parallel — with silent Autopilot and offline rollback.</strong>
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
    <img src="docs/demo.gif" alt="macup 20-second terminal walkthrough showing parallel macOS updates, 7-tab interactive report, Autopilot control plane, offline rollback, and adaptive themes" width="860" />
  </a>
  <br />
  <sub>20-second walkthrough: parallel updates, 7-tab report, Autopilot guards, and offline rollback · <a href="https://hmarzban.github.io/macup/demo.mp4">Watch full-HD MP4</a></sub>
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

Run `macup init` for guided first-run setup, or install from source with Go 1.26+: `go install github.com/HMarzban/macup/cmd/macup@latest`. See [Install & First Run](https://hmarzban.github.io/macup/docs/#quickstart) for source builds, completions, and Touch ID `sudo`.

## Highlights

- **Parallel updates across your stack:** Updates Homebrew (or Workbrew), language toolchains, editor extensions, Mac App Store, and container tooling concurrently in one pass. — [Supported tools →](https://hmarzban.github.io/macup/docs/#ecosystems)
- **Opt-in `launchd` Autopilot:** Runs on a schedule with no persistent daemon; skips low battery, Low Power Mode, metered networks, active calls, or heavy builds without triggering macOS privacy (TCC) prompts. — [Autopilot guide →](https://hmarzban.github.io/macup/docs/#autopilot)
- **Safe upgrades & offline rollback:** Defers running GUI apps, skips MDM/root-owned and incompatible macOS casks, keeps 7-day Cellar kegs and APFS Copy-on-Write `.app` backups, and rolls back failed binary or `codesign` checks automatically. — [Rollback guide →](https://hmarzban.github.io/macup/docs/#rollback)
- **Corporate Mac ready:** Respects Workbrew wrappers, protects MDM-managed apps, triages proxy/403/SHA-256 failures, and includes a 13-check `macup doctor`. — [Work Macs & Doctor →](https://hmarzban.github.io/macup/docs/#corporate)
- **Interactive TUI + scriptable CLI:** 7-tab terminal report with 6 adaptive themes (`macup settings`), plus `--json`, `--md`, `--plain`, `--exit-code`, `<10ms` local-cache prompt badges, and SwiftBar/SketchyBar/Raycast scripts. — [Integrations →](https://hmarzban.github.io/macup/docs/#integrations)

## Why `macup`?

| Capability | `macup` | `brew upgrade` | `topgrade` |
|---|---|---|---|
| **Scope** | macOS: Brew, toolchains, editors, MAS, `/Applications`, services | Homebrew only | Cross-platform packages & tools |
| **Execution** | 5-lane parallel DAG | Sequential upgrades | Sequential steps |
| **Background mode** | Opt-in `launchd` Autopilot + TCC-free macOS guards | None built-in (external cron/`launchd`) | None built-in (external cron/`launchd`) |
| **Rollback** | Offline 7d Cellar kegs + APFS CoW `.app` backups + health gates | Manual reinstall | None |
| **Running GUI apps** | Defers open casks; applies after quit | Can interrupt open apps | Delegates to `brew` |
| **UI & scripting** | 7-tab Bubble Tea TUI + `--json` / `--md` / `--plain` | Plain stdout | Plain stdout |

## What It Updates

Optional ecosystems activate automatically only when installed on your Mac — see the [full provider list](https://hmarzban.github.io/macup/docs/#ecosystems).

| Group | Auto-Detected Tools |
|---|---|
| **Apps & Homebrew** | Homebrew / Workbrew formulae & casks, Mac App Store (`mas`, skips Xcode by default), macOS Software Update (report-only; opt-in CLT), unmanaged `/Applications` & `~/Applications` audit (Brew catalog, Sparkle, Electron) |
| **Languages & Toolchains** | `nvm` (Node/npm), `rustup` (+ `cargo-update`), `uv`, `pipx`, `bun`, Go (`$GOBIN`), plus auto-detected `pnpm`, `yarn`, `gh` extensions, `composer`, `asdf`, `mise`, `deno`, `flutter`, `gcloud`, Claude Code, Supabase CLI |
| **Editors & Shell** | VS Code, VS Code Insiders, Cursor, Windsurf, VSCodium, `lazy.nvim`, `tmux` (TPM), `oh-my-zsh`, `antidote`, `sheldon`, `fisher` |
| **Containers & Cleanup** | OrbStack, Docker Desktop, Colima, Rancher Desktop, Podman, Raycast, cache housekeeping, `Brewfile` snapshots, custom `[[custom_steps]]` |

## Everyday Workflows

```zsh
# Pick specific lanes or run only selected steps
macup -i
macup --only brew,rust,go-tools

# Configure silent Autopilot and inspect why packages are applied or held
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

Browse all 22 commands, flags, and TUI shortcuts in the [CLI Reference](https://hmarzban.github.io/macup/docs/#cli) and [TUI Guide](https://hmarzban.github.io/macup/docs/#tui).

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
      <img src="docs/preview-autopilot.png" alt="macup Autopilot Control Plane with live 2x3 macOS environment guards and staged queue" width="100%" />
      <br /><sub><b>Autopilot Control Plane (<code>macup autopilot</code> / <code>P</code>)</b> — Mode toggle, live macOS guards &amp; staged queue</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/preview-settings.png" alt="macup Preferences and Theme Studio with 6 adaptive themes and live preview" width="100%" />
      <br /><sub><b>Preferences &amp; Theme Studio (<code>macup settings</code> / <code>S</code>)</b> — 6 adaptive themes, icons &amp; live preview</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src="docs/preview-dag.png" alt="macup Live DAG execution with split-pane Step Log Inspector" width="100%" />
      <br /><sub><b>Live DAG Execution</b> — Split-pane Step Log Inspector &amp; live fetch progress</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/preview-picker.png" alt="macup interactive 5-lane Step Picker" width="100%" />
      <br /><sub><b>Interactive Step Picker (<code>macup -i</code>)</b> — 5-lane selection, presets, sudo badges &amp; ETA</sub>
    </td>
  </tr>
</table>

</details>

## Documentation

Full guides, searchable CLI tables, and `config.toml` examples live at **[hmarzban.github.io/macup/docs/](https://hmarzban.github.io/macup/docs/)**:

- **[Quickstart & Installation](https://hmarzban.github.io/macup/docs/#quickstart)** — Homebrew, Go 1.26+, source builds, completions, and Touch ID `sudo`
- **[Autopilot & Background Guards](https://hmarzban.github.io/macup/docs/#autopilot)** — `prefetch` vs `smart-apply`, quiet hours, and macOS guard thresholds
- **[Offline Rollback & Quarantine](https://hmarzban.github.io/macup/docs/#rollback)** — Cellar kegs, APFS CoW `.app` restores, and health/signing gates
- **[Prompts, Menu Bar & Webhooks](https://hmarzban.github.io/macup/docs/#integrations)** — Starship, Zsh, [SwiftBar / SketchyBar / Raycast](docs/integrations/), and Slack/Discord/ntfy/Pushover
- **[CLI Flags](https://hmarzban.github.io/macup/docs/#cli) & [`config.toml`](https://hmarzban.github.io/macup/docs/#config)** — Interactive command filter, starter config, and `[[custom_steps]]`
- **[Work Macs & 13 Doctor Checks](https://hmarzban.github.io/macup/docs/#corporate)** — Workbrew, MDM protection, corporate proxies, and `$PATH` diagnostics

## Safety, Verification & Uninstall

- **macOS universal binary (`arm64` & `x86_64`):** Opt-in Touch ID `sudo` (`macup touchid --enable`) requires **macOS 14 Sonoma+** on local non-SSH sessions and keeps password fallback.
- **Zero hidden daemons:** Installing `macup` creates no background agent. `~/Library/LaunchAgents/dev.macup.agent.plist` is created only when you opt into Autopilot, and the default `prefetch` mode is read-only (never installs software or prompts for `sudo`).
- **Explicit rollback & auto-apply scope:** Rollback covers **Homebrew formulae and eligible pure-`.app` casks** — it does not roll back `.pkg`/sudo installers, Mac App Store apps, macOS updates, or toolchain managers (`rustup`, `nvm`, `uv`, etc.). Autonomous `smart-apply` skips open GUI apps, `.pkg`/sudo casks, MDM/root-owned apps, major/critical-runtime bumps, and `[[custom_steps]]`.
- **Privacy & verifiable security controls:** Zero CLI telemetry and zero stored credentials; SIP-pinned Apple binary paths, `--` option terminators, `0700`/`0600` + `O_NOFOLLOW` local state, `codesign` `TeamIdentifier` + `CFBundleIdentifier` continuity checks, DNS-validated public-HTTPS update feeds (`check_sparkle_updates = false` to disable), automatic secret redaction in logs/webhooks, and CI verification via `govulncheck`, CodeQL, OpenSSF Scorecard, Dependabot, and SHA-pinned workflows. See [SECURITY.md](SECURITY.md) for the full threat model and outbound endpoints.
- **macOS Gatekeeper transparency:** Because `macup` is a free MIT project without a paid Apple Developer ID certificate yet, the Homebrew cask removes `com.apple.quarantine` during install. If you prefer zero pre-built binaries, build directly from source via `go install github.com/HMarzban/macup/cmd/macup@latest`.

<details>
<summary><strong>Verify release binaries &amp; clean uninstall</strong></summary>

### Verify Release Binaries

Tagged releases are built in GitHub Actions with `CGO_ENABLED=0 -trimpath -buildid=` and publish SHA-256 `checksums.txt` (plus SLSA Build Provenance attestations starting with releases after `v6.1.0`):

```zsh
# Verify tarball SHA-256 against checksums.txt
shasum -a 256 -c checksums.txt --ignore-missing

# Verify SLSA Build Provenance attestation (releases after v6.1.0)
gh attestation verify macup-vX.Y.Z-darwin-all.tar.gz --repo HMarzban/macup

# Inspect every compiled-in Go module directly from the installed binary
go version -m "$(command -v macup)"
```

### Clean Uninstall (Zero Residue)

```zsh
# 1. Remove optional Autopilot LaunchAgent (safe no-op if never enabled)
macup schedule uninstall

# 2. If you enabled Touch ID sudo via `macup touchid --enable`, remove or edit /etc/pam.d/sudo_local:
#    sudo rm /etc/pam.d/sudo_local   (only if macup created it; otherwise comment out pam_tid.so)

# 3. Uninstall the cask, optional tap, and local config/state/logs
brew uninstall --cask macup
brew untap HMarzban/tap
rm -rf ~/.config/macup ~/.local/share/macup ~/Library/Logs/macup
```

</details>

## Contributing & License

- **Contributing & Development:** See [CONTRIBUTING.md](CONTRIBUTING.md) for `make` targets, tests, and local Apple Silicon install instructions (`make install`), plus [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) and [AGENTS.md](AGENTS.md).
- **License:** [MIT](LICENSE) © 2026 HMarzban
