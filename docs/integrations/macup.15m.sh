#!/usr/bin/env bash
# <xbar.title>macup Status</xbar.title>
# <xbar.version>v6.1</xbar.version>
# <xbar.desc>Zero-RAM menu bar badge powered by macup status --json (<1ms)</xbar.desc>
# <swiftbar.hideRunInTerminal>false</swiftbar.hideRunInTerminal>

set -euo pipefail
export PATH="/opt/homebrew/bin:/usr/local/bin:$HOME/.local/bin:$PATH"

MACUP_BIN="$(command -v macup 2>/dev/null || true)"
if [ -z "$MACUP_BIN" ]; then
  echo "macup ? | color=red"
  exit 0
fi

json="$("$MACUP_BIN" status --json 2>/dev/null || echo '{}')"
parsed="$(printf '%s' "$json" | /usr/bin/python3 -c '
import json, sys
try:
    d = json.load(sys.stdin)
except Exception:
    d = {}
def clean(v):
    return str(v or "").replace("|", "/").replace("\n", " ").replace("\r", " ").strip()
print(clean(d.get("prompt_badge", "")))
print(clean(d.get("severity", "ok")))
print(clean(d.get("headline", "Up to date")))
')"
{
  IFS= read -r badge || true
  IFS= read -r sev || true
  IFS= read -r headline || true
} <<< "$parsed"
headline="${headline:-Up to date}"

if [ -z "$badge" ]; then
  echo " | sfimage=checkmark.circle"
else
  color="#f59e0b"
  [ "$sev" = "critical" ] && color="#ef4444"
  echo "$badge | color=$color"
fi

echo "---"
echo "$headline"
echo "---"
echo "Run macup | shell=$MACUP_BIN terminal=true refresh=true"
echo "Open Report | shell=$MACUP_BIN param1=report terminal=true"
echo "Autopilot Control Plane | shell=$MACUP_BIN param1=autopilot terminal=true"
echo "Refresh Check | shell=$MACUP_BIN param1=check terminal=false refresh=true"
