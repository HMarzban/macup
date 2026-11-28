# Security Policy

Because `macup` orchestrates system package upgrades, optional `sudo` authentication, and an optional macOS `launchd` background agent, security and transparency are first-class priorities.

## Security Model

- **Zero credential storage:** `macup` never reads, stores, or transmits passwords or API keys. Admin elevation delegates exclusively to macOS `sudo`.
- **Touch ID (`sudo_local`):** Enabling Touch ID (`macup touchid --enable`) is strictly opt-in, requires macOS 14 Sonoma+, and writes only `pam_tid.so` to `/etc/pam.d/sudo_local` (preserving password fallback and surviving macOS upgrades).
- **Opt-in background agent (`launchd`):** `~/Library/LaunchAgents/dev.macup.agent.plist` is created only when you explicitly enable Autopilot (`macup autopilot` or `macup schedule install`). The default `prefetch` mode performs read-only checks and `brew fetch` pre-warming without installing software or prompting for `sudo`.
- **TCC-free macOS environment guards:** Background runs probe battery, Low Power Mode (including Apple Silicon `powermode 1`), thermal load (`pmset -g sysload`), selective call/camera/screen-share assertions, metered/Hotspot links (`ipconfig getsummary`), VPN-safe network reachability (`scutil --nwi`), wake grace (`kern.waketime`), load average, free disk (`syscall.Statfs`), and HID idle (`ioreg`) with **zero** macOS TCC / Full Disk Access / Calendar / Screen Recording prompts.
- **Fail-closed step autonomy:** Every step defaults to `InteractiveOnly`; autonomous background runs execute only steps explicitly marked `Safe` or `IdleOnly`, preventing background passes from launching GUI apps, container engines, or destructive cleanups.
- **Running-app protection & safe rollback:** `defer_running_apps = true` (default) prevents upgrading GUI Homebrew casks while their `.app` bundle is open. Opportunistic `smart-apply` updates only verified pure-`.app`, non-sudo, user-writable casks 5 minutes after app quit using instant APFS Copy-on-Write (`cp -cRp`) backups, preserves prior Cellar kegs (`HOMEBREW_NO_INSTALL_CLEANUP=1`), validates post-apply binaries via Mach-O dylib / 3s smoke / `codesign` health gates, auto-rolls back failures with 3-strike quarantine, and passes app names strictly via `osascript` `argv` (never interpolated) with a 5s timeout.
- **Automatic log redaction:** Before writing run logs to `~/Library/Logs/macup/` or displaying them in the TUI, `macup` automatically redacts common `Authorization` headers, URL basic-auth credentials, GitHub tokens, npm auth tokens, and API/AWS keys.
- **Network endpoints contacted:**
  - `https://formulae.brew.sh` (`HEAD` reachability probe honoring proxy env vars during background guard checks)
  - `https://nodejs.org/dist/index.json` (only when `nvm` is installed)
  - `https://registry.npmjs.org/npm/latest` (only when `npm` is installed)
  - `https://proxy.golang.org/<mod>/@latest` (only for public `$GOBIN` Go tools, honoring `GOPRIVATE`)
  - Sparkle `SUFeedURL` appcast URLs and Electron `app-update.yml` release feeds declared by installed unmanaged `/Applications/*.app` bundles (disable via `check_sparkle_updates = false`)
  - Optional user-configured `hooks.webhook_url` in `~/.config/macup/config.toml`
  - Standard package manager registries invoked directly by `brew`, `rustup`, `uv`, `pipx`, `bun`, `mas`, etc.

## Supported Versions

Security fixes are released on the latest minor version of `macup`:

| Version | Supported |
|---|---|
| `6.0.x` | Yes |
| `< 6.0` | Upgrade to latest |

## Reporting a Vulnerability

Please **do not** open a public GitHub issue for security vulnerabilities.

Instead, report vulnerabilities privately via **GitHub Security Advisories** on `HMarzban/macup` (**Security → Advisories → Report a vulnerability**). Include:
1. Affected `macup --version` and macOS version.
2. Clear reproduction steps or proof of concept.
3. Potential impact and any suggested remediation.

We aim to acknowledge reports within 48 hours and release a fix promptly.
