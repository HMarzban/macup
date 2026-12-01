# Security Policy

Because `macup` orchestrates system package upgrades, optional `sudo` authentication, and an optional macOS `launchd` background agent, security and transparency are first-class priorities.

## Security Model

- **Zero credential storage:** `macup` never reads, stores, or transmits passwords or API keys. Admin elevation delegates exclusively to SIP-protected `/usr/bin/sudo`.
- **Hardened Touch ID (`sudo_local`):** Enabling Touch ID (`macup touchid --enable`) is strictly opt-in, requires macOS 14 Sonoma+, rejects symlinks, and writes `pam_tid.so` atomically (`0444 root:wheel`) to `/etc/pam.d/sudo_local` (preserving password fallback and surviving macOS upgrades). `macup touchid --disable` cleanly reverts `pam_tid.so` (removing a Touch ID-only `sudo_local` or atomically commenting out `pam_tid.so` while preserving unrelated PAM entries such as `pam_reattach.so`) without ever touching `/etc/pam.d/sudo`.
- **Subprocess, `PATH`, and shell-injection defenses:** System utilities (`/usr/bin/sudo`, `/usr/bin/osascript`, `/bin/launchctl`, `/usr/bin/codesign`, `/usr/bin/pmset`, `/bin/ps`, `/usr/sbin/ioreg`, `/usr/sbin/scutil`, `/usr/sbin/ipconfig`, `/sbin/route`, `/usr/bin/open`, `/usr/bin/sw_vers`, `/bin/bash`) are invoked by pinned absolute SIP paths; `PATH` resolution rejects relative/CWD entries; CLI operands use `--` option terminators + strict package/version/module validators; `bash -c` helpers pass untrusted values strictly as positional arguments (`"$1"`, `"$2"`, `"$3"`); and dynamic shell completions avoid `compgen -W` shell evaluation.
- **Opt-in background agent (`launchd`):** `~/Library/LaunchAgents/dev.macup.agent.plist` is created only when you explicitly enable Autopilot (`macup autopilot` or `macup schedule install`). The default `prefetch` mode performs read-only checks and `brew fetch` pre-warming without installing software or prompting for `sudo`. Custom `check_cmd` hooks are skipped in autonomous daemon mode.
- **TCC-free macOS environment guards:** Background runs probe battery, Low Power Mode (including Apple Silicon `powermode 1`), thermal load (`pmset -g sysload`), selective call/camera/screen-share assertions, metered/Hotspot links (`ipconfig getsummary`), VPN-safe network reachability (`scutil --nwi`), wake grace (`kern.waketime`), load average, free disk (`syscall.Statfs`), and HID idle (`ioreg`) with **zero** macOS TCC / Full Disk Access / Calendar / Screen Recording prompts.
- **Fail-closed step autonomy & policy gates:** Every step defaults to `InteractiveOnly`; autonomous background runs execute only steps explicitly marked `Safe` or `IdleOnly`, enforce quarantine/snooze/manual-only rules, block `RiskHigh` critical-runtime minor bumps and version downgrades, and never auto-launch GUI apps, container engines, or destructive cleanups.
- **Running-app protection, local filesystem hardening & safe rollback:** Local config, state, and log directories use `0700` and files use `0600`, with atomic `fsync` writes, `O_NOFOLLOW` symlink checks, mutex-serialized daemon state updates, and kernel `syscall.Flock` locking. `defer_running_apps = true` (default) prevents upgrading GUI Homebrew casks while open, and MDM/root-owned `.app` bundles are automatically protected from modification. Both interactive and Autopilot runs share rollback hooks: preserving prior Cellar kegs (`HOMEBREW_NO_INSTALL_CLEANUP=1`), snapshotting eligible pure-`.app` casks via instant APFS Copy-on-Write (`/bin/cp -cRp --`) with symlink containment checks, verifying post-upgrade binaries via pure-Go `LC_RPATH` Mach-O dylib resolution, 3s isolated smoke tests, and TCC-free `/usr/bin/codesign -dv` `TeamIdentifier` + `CFBundleIdentifier` continuity checks, auto-rolling back failures with 3-strike quarantine, and passing app names strictly via `/usr/bin/osascript ... -- <argv>` with a 5s timeout.
- **SSRF, parser DoS & terminal/Markdown injection protection:** External Sparkle `SUFeedURL` feeds, Electron `app-update.yml` feeds, `DownloadURL` opens, and user webhooks enforce `https://` with DNS-validated public-IP dialing (`DialContext`, blocking loopback, RFC 1918 private networks, link-local/cloud metadata, CGNAT, and unsafe redirects); Pushover webhooks are host-locked to `api.pushover.net` and `ntfy` headers are sanitized to printable ASCII. Go proxy checks honor `GOPRIVATE`/`GONOPROXY`/`GONOSUMDB` segment matching. Pure-Go `bplist00`/XML plist parsing enforces node, byte, and cycle budgets. Untrusted strings have ANSI/CSI/OSC/DCS/C0/C1 terminal control sequences stripped unconditionally (`SanitizeText`, `OSCLink`), and `--md` exports escape Markdown injection characters.
- **Automatic secret redaction:** Before writing run logs to `~/Library/Logs/macup/`, surfacing DAG messages/errors in the TUI, or posting webhook payloads, `macup` automatically redacts `Authorization` headers, standalone Bearer/Basic tokens, URL credentials & query secrets, GitHub (`ghp_`/`gho_`/`github_pat_`), GitLab, PyPI, npm, Supabase, Slack/Discord/Pushover webhook secrets, API keys (`sk-`), and AWS access/STS tokens.
- **Supply-chain, continuous auditing & reproducible builds:** GitHub Actions workflows enforce top-level `permissions: {}` with minimal job-level scopes, pin every action by immutable 40-char commit SHA with `persist-credentials: false`, isolate tests and completion generation from release tokens, run `govulncheck`, CodeQL Go SAST, OpenSSF Scorecard, Dependabot (`gomod` + `github-actions`), GitHub Secret Scanning + Push Protection, build with `CGO_ENABLED=0 -trimpath -buildid=` on the latest patched Go `1.26.x` compiler, publish SHA-256 `checksums.txt`, and generate SLSA Build Provenance attestations (`gh attestation verify`) on releases (`v6.1.1+`).
- **Network endpoints contacted:**
  - `https://formulae.brew.sh` (`HEAD` reachability probe honoring proxy env vars during background guard checks, and read-only corporate TLS probe in `macup doctor` only when a proxy or TLS inspection agent is present)
  - `https://nodejs.org/dist/index.json` (only when `nvm` is installed)
  - `https://registry.npmjs.org/npm/latest` (only when `npm` is installed)
  - `https://proxy.golang.org/<mod>/@latest` (only for public `$GOBIN` Go tools, honoring `GOPRIVATE`/`GONOPROXY`/`GONOSUMDB`)
  - Public HTTPS Sparkle `SUFeedURL` appcast URLs and Electron `app-update.yml` release feeds declared by installed unmanaged `/Applications` bundles (disable via `check_sparkle_updates = false`)
  - Optional user-configured HTTPS `hooks.webhook_url` (or `https://api.pushover.net/1/messages.json` for Pushover) in `~/.config/macup/config.toml`
  - Standard package manager registries invoked directly by `brew`, `rustup`, `uv`, `pipx`, `bun`, `mas`, etc.

## Supported Versions

Security fixes are released on the latest minor version of `macup`:

| Version | Supported |
|---|---|
| `6.1.x` | Yes |
| `< 6.1` | Upgrade to latest |

## Reporting a Vulnerability

Please **do not** open a public GitHub issue for security vulnerabilities.

Instead, report vulnerabilities privately via **GitHub Security Advisories** on `HMarzban/macup` (**Security → Advisories → Report a vulnerability**). Include:
1. Affected `macup --version` and macOS version.
2. Clear reproduction steps or proof of concept.
3. Potential impact and any suggested remediation.

We aim to acknowledge reports within 48 hours and release a fix promptly.
