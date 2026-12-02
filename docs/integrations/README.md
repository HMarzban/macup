# `macup` Menu Bar & Launcher Integrations

`macup status --json` and `macup status --prompt` read `~/.local/share/macup/pending.json` directly in `<10 ms` with **zero network calls, zero subprocesses, and no resident daemon**.

Use these lightweight scripts to add `macup` to your macOS menu bar or launcher without running an always-on Electron/Swift daemon. All scripts resolve Homebrew, Workbrew, and Go `PATH` locations automatically, prefer `jq` when installed, and fall back to built-in macOS JXA (`/usr/bin/osascript -l JavaScript`) so they never trigger an Xcode Command Line Tools popup.

## Available Recipes

| Integration | File | Notes |
| :--- | :--- | :--- |
| **SwiftBar** | [`macup.15m.sh`](macup.15m.sh) | Copy into your SwiftBar plugins folder (`chmod +x`) |
| **SketchyBar** | [`sketchybar_macup.sh`](sketchybar_macup.sh) | Wire to a SketchyBar item with `update_freq=300` |
| **Raycast** | [`raycast-macup-status.sh`](raycast-macup-status.sh) | Add to Raycast Script Commands (`chmod +x`) |

## Frozen `macup status --json` Schema (`schema_version: 2`)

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
    "deprecated": 0,
    "snoozed": 1,
    "prefetched": 2,
    "staged": 1,
    "auto_applied": 4
  },
  "items": []
}
```
