#!/usr/bin/env bash
# <xbar.title>macup Status</xbar.title>
# <xbar.version>v6.5.0</xbar.version>
# <xbar.desc>Show cached macup status in the menu bar</xbar.desc>
# <swiftbar.hideRunInTerminal>false</swiftbar.hideRunInTerminal>

set -euo pipefail
data_home="${XDG_DATA_HOME:-$HOME/.local/share}"
export PATH="/opt/workbrew/bin:/opt/homebrew/bin:/usr/local/bin:$HOME/.local/bin:$HOME/go/bin:${AQUA_ROOT_DIR:-$data_home/aquaproj-aqua}/bin:${MISE_DATA_DIR:-$data_home/mise}/shims${PATH:+:$PATH}"
# Set MACUP_BIN to the full path when macup is installed somewhere else.

MACUP_BIN="${MACUP_BIN:-$(command -v macup 2>/dev/null || true)}"
if [ -z "$MACUP_BIN" ]; then
  echo "macup ? | color=red"
  echo "---"
  echo "macup not found. Set MACUP_BIN to its full path in this script."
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
      | gsub("[\\x00-\\x1f\\x7f\u0080-\u009f\u061c\u200e\u200f\u2028-\u202e\u2066-\u2069]"; "")
      | sub("^ +"; "") | sub(" +$"; "");
    if length == 1 and (.[0] | type) == "object" and .[0].schema_version == 2
      and (.[0].prompt_badge | type) == "string" and (.[0].headline | clean) != ""
      and (.[0].severity | IN("ok", "info", "warn", "critical")) then
      .[0]
      | (.prompt_badge | clean),
        .severity, (.headline | clean)
    else
      empty
    end
  ' 2>/dev/null || true)"
else
  parsed="$(printf '%s' "$json" | /usr/bin/osascript -l JavaScript -e '
    ObjC.import("Foundation");
    function clean(v) {
      if (typeof v !== "string") return "";
      return v.replace(/\|/g, "/").replace(/[\r\n\t]/g, " ").replace(/[\x00-\x1f\x7f-\x9f\u061c\u200e\u200f\u2028-\u202e\u2066-\u2069]/g, "").replace(/^ +| +$/g, "");
    }
    var out = "";
    try {
      var data = $.NSFileHandle.fileHandleWithStandardInput.readDataToEndOfFile;
      var ns = $.NSString.alloc.initWithDataEncoding(data, $.NSUTF8StringEncoding);
      var raw = ns && !ns.isNil() ? ObjC.unwrap(ns) : "";
      var p = JSON.parse(raw);
      if (p && p.schema_version === 2 && typeof p.prompt_badge === "string" && clean(p.headline)
          && ["ok", "info", "warn", "critical"].indexOf(p.severity) !== -1) {
        out = [clean(p.prompt_badge), p.severity, clean(p.headline)].join("\n");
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
if [ -z "$badge" ]; then
  case "$sev" in
    warn) badge="?" ;;
    critical) badge="!" ;;
  esac
fi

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
printf 'Open Plan | shell="%s" param1=plan terminal=true\n' "$MACUP_BIN"
printf 'Open Report | shell="%s" param1=report terminal=true\n' "$MACUP_BIN"
printf 'Autopilot Control Plane | shell="%s" param1=autopilot terminal=true\n' "$MACUP_BIN"
printf 'Refresh Check | shell="%s" param1=check terminal=false refresh=true\n' "$MACUP_BIN"
