# `macup` Menu Bar & Launcher Integrations

`macup status --json` and `macup status --prompt` use cached results. Neither command scans for updates or needs a background process. If you prefer a built-in option without installing a bar plugin, run `macup menubar` in a macOS desktop session to read cached status every minute without adding a login item.

Use these lightweight scripts to add `macup` to your macOS menu bar or launcher without running an always-on Electron/Swift daemon. All scripts look in the Homebrew, Workbrew, Go, aqua, and mise locations (set `MACUP_BIN` to a full path for anything else), prefer `jq` when installed, and fall back to built-in macOS JXA (`/usr/bin/osascript -l JavaScript`) so they never trigger an Xcode Command Line Tools popup.

## Available Recipes

| Integration | File | Notes |
| :--- | :--- | :--- |
| **SwiftBar** | [`macup.15m.sh`](macup.15m.sh) | Copy into your SwiftBar plugins folder (`chmod +x`). **Run macup** starts an update |
| **SketchyBar** | [`sketchybar_macup.sh`](sketchybar_macup.sh) | Wire to a SketchyBar item with `update_freq=300` (`chmod +x`). The example `click_script` starts an update |
| **Raycast** | [`raycast-macup-status.sh`](raycast-macup-status.sh) | Add to Raycast Script Commands (`chmod +x`) |

## Reading `macup status --json` (schema version 2)

SwiftBar and SketchyBar display `?` for a warning without a count and `!` when status is unavailable. Raycast shows the headline or an error. The following example shows selected fields.

```json
{
  "schema_version": 2,
  "pending_count": 3,
  "critical_count": 0,
  "snoozed_count": 1,
  "severity": "warn",
  "prompt_badge": "↑3",
  "headline": "3 updates available (2 cached)",
  "mode": "smart-apply",
  "last_checked": "2026-11-30T09:00:00Z",
  "next_run": "2026-11-30T15:00:00Z",
  "rollback_note": "",
  "counts": {
    "formulae": 2,
    "casks": 1,
    "apps": 0,
    "macos": 0,
    "clt": 0,
    "mas": 0,
    "deprecated": 0,
    "snoozed": 1,
    "prefetched": 2,
    "staged": 1,
    "auto_applied": 4,
    "security_high": 0,
    "macos_kev": 0,
    "macos_cves": 0
  }
}
```

Version 6.3 adds security counts, an optional `security` summary, `age_warning`, and `recommendations`. Scripts can ignore unfamiliar fields. Version 6.5 makes `prompt_badge` `?` when nothing is waiting and the last check is missing, partial, or stale. Run `macup check` to refresh the cache.
