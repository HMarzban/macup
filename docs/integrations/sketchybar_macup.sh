#!/usr/bin/env bash
# SketchyBar item script for macup (0 MB idle RAM, <1ms local cache read).
# Add to sketchybarrc:
#   sketchybar --add item macup right \
#              --set macup update_freq=300 script="$HOME/.config/sketchybar/plugins/sketchybar_macup.sh" \
#                          click_script="open -a Terminal && osascript -e 'tell app \"Terminal\" to do script \"macup\"'"

set -euo pipefail
export PATH="/opt/homebrew/bin:/usr/local/bin:$HOME/.local/bin:$PATH"

MACUP_BIN="$(command -v macup 2>/dev/null || true)"
[ -n "$MACUP_BIN" ] || exit 0

json="$("$MACUP_BIN" status --json 2>/dev/null || echo '{}')"
parsed="$(printf '%s' "$json" | /usr/bin/python3 -c '
import json, sys
try:
    d = json.load(sys.stdin)
except Exception:
    d = {}
print(str(d.get("prompt_badge", "") or "").replace("\n", " ").strip())
print(str(d.get("severity", "ok") or "ok").replace("\n", " ").strip())
')"
{
  IFS= read -r badge || true
  IFS= read -r sev || true
} <<< "$parsed"

if [ -z "$badge" ]; then
  sketchybar --set "${NAME:-macup}" drawing=off
else
  color="0xfff59e0b"
  [ "$sev" = "critical" ] && color="0xffef4444"
  sketchybar --set "${NAME:-macup}" drawing=on label="$badge" label.color="$color"
fi
