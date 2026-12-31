# Domain Glossary (`CONTEXT.md`)

Canonical business terms for `macup`. Every design, CLI message, report, and code boundary uses these definitions consistently.

1. **Managed Package** *(Avoid: item, software)* — A formula, desktop application cask, toolchain, or Mac App Store entry owned and upgraded by a package manager that `macup` orchestrates.
   - *Boundary:* Upgraded through its owning manager and eligible for package transactions, smart rules, and rollback protection.
2. **Unmanaged Application** *(Avoid: untracked app)* — A desktop application installed directly in an applications folder outside any managed catalog, tracked only for discovery, update feeds, and optional adoption.
   - *Boundary:* Never mutated autonomously until explicitly adopted into management.
3. **Adoption & Migration** — **Adoption** converts an unmanaged application into a managed cask in place while verifying vendor identity and install directory. **Migration** replaces a deprecated or renamed managed cask with its successor using a snapshot-backed swap.
   - *Boundary:* Both refuse when the application is running or when catalog identity conflicts with the installed bundle.
4. **Run, Step & Lane** — A **Run** is a single orchestrated execution pass (interactive, check, or daemon) made of dependency-ordered **Steps** grouped into **Lanes** (parallel core, sequential ecosystem, or finalizing housekeeping).
   - *Boundary:* Each step declares a single autonomy tier and records structured outcomes into the run record.
5. **Update Eligibility & Deferral** — The policy verdict classifying every outdated managed package as immediately upgradeable, deferred for user review, or blocked by platform, enterprise management, or vendor-identity conflicts.
   - *Boundary:* Blocked packages are never offered for upgrade, staging, or migration.
6. **Prefetch Plan & Staged Update** — A **Prefetch Plan** records pre-downloaded installers and outdated inventory discovered during a background scan. A **Staged Update** is a pre-fetched, single-bundle application awaiting a verified closed-application hysteresis window before silent application.
   - *Boundary:* Staged updates apply only after pre-flight safety, snapshot, and live process checks pass; failed items evict immediately from fast retry loops.
7. **Package Transaction & Rollback Snapshot** — A **Package Transaction** wraps pre-checks, snapshot capture, upgrade execution, post-upgrade health verification, and automatic recovery into one atomic workflow. A **Rollback Snapshot** preserves the prior application bundle or package keg plus its signing identity for recovery.
   - *Boundary:* An active restore never aborts on user cancellation and preserves retryable snapshots when recovery encounters transient errors.
8. **Quarantine & Strike** — A **Strike** records a non-transient apply failure for a specific package version. **Quarantine** is the circuit breaker triggered after three strikes (or immediately on a post-upgrade health rollback) that blocks autonomous retries until a newer version ships or the user clears it. Interactive runs also skip a formula version that failed its health check, and retry other quarantined versions with a note.
   - *Boundary:* Transient network errors, user cancellations, and structural snapshot ineligibility never burn strikes; a clean verified apply clears prior strikes.
9. **Smart Rule (Snooze, Policy, Pin)** — A persistent user preference scoped to a canonical package identity: **Snooze** hides an update until a chosen time or next version, **Policy** sets always-auto or always-ask autonomy, and **Pin** excludes a package permanently from upgrades.
   - *Boundary:* Only valid package kinds can be pinned; advisory-only system alerts cannot alter package ignore lists.
10. **Security Advisory (Formula CVE Fix & macOS KEV Alert)** — A high-impact security signal surfaced alongside normal updates: either an actionable formula fix for a known vulnerability or an Apple Known Exploited Vulnerability alert for the installed macOS release. An advisory whose fix cannot be confirmed is **Fix Unverified**: listed, but not counted as a pending fix.
    - *Boundary:* Advisories escalate visibility and badges unless snoozed, while non-installable advisories (pinned formulae or enterprise-hidden OS alerts) do not trigger installable-update exit codes.
11. **Actionable Triage Item & Run Verdict** — An **Actionable Triage Item** is a single deduplicated, unsnoozed finding projected from a run or pending snapshot across one of four dispositions (Actionable, Snoozed, Blocked, Diagnostic). The **Run Verdict** is the unified summary count, severity, and badge derived from that projection across reports, status outputs, and notifications.
    - *Boundary:* Every user-facing surface renders from the same projection so counts and badges never diverge.
12. **Autopilot Tick, System Guard & Idle Window** — An **Autopilot Tick** is one scheduled background daemon invocation. **System Guards** evaluate battery, network, presentation, and disk readiness before work starts, and an **Idle Window** verifies an application has stayed closed long enough for safe silent replacement.
    - *Boundary:* Guard checks are strictly read-only and never trigger macOS privacy prompts.
13. **Update Plan & Recommendation** — A ranked, read-only view of actionable cached findings (`security`, `review`, `routine`) annotated with upgrade risk, impact, and rollback requirements. A Homebrew package whose risk is unknown is `review`, not `routine`; other sources are never risk-assessed.
    - *Boundary:* Advisory only; reads cached results without mutating packages or authorizing unattended installs.
14. **Team Policy & Offline Fleet Report** — A local `[team]` policy (`prefetch_only`, scan-age limit, security-finding threshold) and sanitized per-device JSON summary aggregated offline via standard input. A security check that is on but did not complete is reported apart from a disabled one.
    - *Boundary:* Omits hostnames, paths, and package names, never uploads automatically, and counts snoozed security findings toward policy thresholds.
15. **In-Place Popover & Foreground Task Modal** — A floating dimmed-backdrop modal rendered directly over the active terminal screen (confirmations, snooze menus, `x` run menu, Settings, Palette, Providers, and the foreground streaming task runner with inline open-pipe Touch ID or zeroed-memory password authentication).
    - *Boundary:* Never drops out of the alternate screen (`ReleaseTerminal` / action `tea.Exec` forbidden), runs rollbacks under an uninterruptible completion guard, and narrows batch retries strictly to unfinished items.
16. **Held Package** *(Avoid: blocked)* — An outdated formula that is not upgraded because the upgrade would also move a formula that is deferred, manual-only, snoozed or quarantined.
    - *Boundary:* Holding follows dependencies in both directions; it is not a user rule and ends when the cause does.
17. **Check Coverage** — Which sources the last check actually covered. A source is **Not Checked** when it is only detected, **Failed** when it could not be read, and **Stale** when the result is older than the allowed age. Updates a tool only counts, without names, are listed as one line with the number.
    - *Boundary:* Missing coverage never reads as up to date: earlier findings are kept and the badge shows `?`.
