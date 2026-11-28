# Security Policy

Because `macup` orchestrates system package upgrades, optional `sudo` authentication, and an optional macOS `launchd` background agent, security and transparency are first-class priorities.

## Security Model

- **Zero credential storage:** `macup` never reads, stores, or transmits passwords or API keys. Admin elevation delegates exclusively to macOS `sudo`.
- **Touch ID (`sudo_local`):** Enabling Touch ID (`macup touchid --enable`) is strictly opt-in, requires macOS 14 Sonoma+, and writes only `pam_tid.so` to `/etc/pam.d/sudo_local` (preserving password fallback and surviving macOS upgrades).
- **Opt-in background agent (`launchd`):** `~/Library/LaunchAgents/dev.macup.agent.plist` is created only when you explicitly run `macup schedule install`. The default `prefetch` mode performs read-only checks and `brew fetch` pre-warming without installing software or prompting for `sudo`.
- **Running-app protection:** `defer_running_apps = true` (default) prevents upgrading GUI Homebrew casks while their `.app` bundle is open.
- **Automatic log redaction:** Before writing run logs to `~/Library/Logs/macup/` or displaying them in the TUI, `macup` automatically redacts common `Authorization` headers, URL basic-auth credentials, GitHub tokens, npm auth tokens, and API/AWS keys.
- **Network endpoints contacted:**
  - `https://nodejs.org/dist/index.json` (only when `nvm` is installed)
  - `https://registry.npmjs.org/npm/latest` (only when `npm` is installed)
  - `https://proxy.golang.org/<mod>/@latest` (only for public `$GOBIN` Go tools, honoring `GOPRIVATE`)
  - Sparkle `SUFeedURL` appcast URLs declared by installed unmanaged `/Applications/*.app` bundles (disable via `check_sparkle_updates = false`)
  - Optional user-configured `hooks.webhook_url` in `~/.config/macup/config.toml`
  - Standard package manager registries invoked directly by `brew`, `rustup`, `uv`, `pipx`, `bun`, `mas`, etc.

## Supported Versions

Security fixes are released on the latest minor version of `macup`:

| Version | Supported |
|---|---|
| `5.1.x` | Yes |
| `< 5.1` | Upgrade to latest |

## Reporting a Vulnerability

Please **do not** open a public GitHub issue for security vulnerabilities.

Instead, report vulnerabilities privately via **GitHub Security Advisories** on `HMarzban/macup` (**Security → Advisories → Report a vulnerability**). Include:
1. Affected `macup --version` and macOS version.
2. Clear reproduction steps or proof of concept.
3. Potential impact and any suggested remediation.

We aim to acknowledge reports within 48 hours and release a fix promptly.
