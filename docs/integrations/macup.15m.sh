#!/usr/bin/env bash
# <xbar.title>macup Status</xbar.title>
# <xbar.version>v6.2</xbar.version>
# <xbar.desc>Zero-RAM menu bar badge powered by macup status --json (<10ms)</xbar.desc>
# <swiftbar.hideRunInTerminal>false</swiftbar.hideRunInTerminal>

set -euo pipefail
export PATH="/opt/workbrew/bin:/opt/homebrew/bin:/usr/local/bin:$HOME/.local/bin:$HOME/go/bin${PATH:+:$PATH}"

MACUP_BIN="$(command -v macup 2>/dev/null || true)"
if [ -z "$MACUP_BIN" ]; then
  echo "macup ? | color=red"
  exit 0
fi

emit_unavailable() {
  echo "macup ! | color=red"
  echo "---"
  echo "macup status unavailable"
  exit 0
}

if ! json="$("$MACUP_BIN" status --json 2>/dev/null)" || [ -z "$json" ]; then
  emit_unavailable
fi

if command -v jq >/dev/null 2>&1; then
  parsed="$(printf '%s' "$json" | jq -sr '
    def clean: (if type == "string" then . else "" end)
      | gsub("\\|"; "/")
      | gsub("[\\r\\n\\t]"; " ")
      | gsub("[\\x00-\\x1f\\x7f\u0080-\u009f]"; "")
      | sub("^ +"; "") | sub(" +$"; "");
    if length == 1 and (.[0] | type) == "object" then
      .[0]
      | (.prompt_badge | clean),
        (.severity | clean | if . == "" then "ok" else . end),
        (.headline | clean | if . == "" then "Up to date" else . end)
    else
      empty
    end
  ' 2>/dev/null || true)"
else
  parsed="$(printf '%s' "$json" | /usr/bin/osascript -l JavaScript -e '
    ObjC.import("Foundation");
    function clean(v) {
      if (typeof v !== "string") return "";
      return v.replace(/\|/g, "/").replace(/[\r\n\t]/g, " ").replace(/[\x00-\x1f\x7f-\x9f]/g, "").replace(/^ +| +$/g, "");
    }
    var out = "";
    try {
      var data = $.NSFileHandle.fileHandleWithStandardInput.readDataToEndOfFile;
      var ns = $.NSString.alloc.initWithDataEncoding(data, $.NSUTF8StringEncoding);
      var raw = ns && !ns.isNil() ? ObjC.unwrap(ns) : "";
      var p = JSON.parse(raw);
      if (p && typeof p === "object" && !Array.isArray(p)) {
        out = [clean(p.prompt_badge), clean(p.severity) || "ok", clean(p.headline) || "Up to date"].join("\n");
      }
    } catch (e) {}
    out;
  ' 2>/dev/null || true)"
fi

if [ -z "$parsed" ]; then
  emit_unavailable
fi

{
  IFS= read -r badge || true
  IFS= read -r sev || true
  IFS= read -r headline || true
} <<< "$parsed"
sev="${sev:-ok}"
headline="${headline:-Up to date}"

if [ -z "$badge" ]; then
  echo " | sfimage=checkmark.circle"
else
  color="#f59e0b"
  [ "$sev" = "critical" ] && color="#ef4444"
  printf '%s | color=%s\n' "$badge" "$color"
fi

echo "---"
printf '%s\n' "$headline"
echo "---"
printf 'Run macup | shell="%s" terminal=true refresh=true\n' "$MACUP_BIN"
printf 'Open Report | shell="%s" param1=report terminal=true\n' "$MACUP_BIN"
printf 'Autopilot Control Plane | shell="%s" param1=autopilot terminal=true\n' "$MACUP_BIN"
printf 'Refresh Check | shell="%s" param1=check terminal=false refresh=true\n' "$MACUP_BIN"
