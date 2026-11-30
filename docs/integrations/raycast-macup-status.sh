#!/usr/bin/env bash
# Required parameters:
# @raycast.schemaVersion 1
# @raycast.title macup Status
# @raycast.mode inline
# @raycast.refreshTime 15m
# Optional parameters:
# @raycast.packageName macup
# @raycast.description Instant <1ms macOS package update status from macup Autopilot cache

set -euo pipefail
export PATH="/opt/homebrew/bin:/usr/local/bin:$HOME/.local/bin:$PATH"

if ! command -v macup >/dev/null 2>&1; then
  echo "macup not found in PATH"
  exit 1
fi

macup status --json | /usr/bin/python3 -c '
import json, sys
d = json.load(sys.stdin)
badge = d.get("prompt_badge", "")
headline = d.get("headline", "Up to date")
print(f"{badge}  {headline}".strip())
'
