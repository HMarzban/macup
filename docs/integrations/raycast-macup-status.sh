#!/usr/bin/env bash
# Required parameters:
# @raycast.schemaVersion 1
# @raycast.title macup Status
# @raycast.mode inline
# @raycast.refreshTime 15m
# Optional parameters:
# @raycast.packageName macup
# @raycast.description Show the latest cached macup status

set -euo pipefail
data_home="${XDG_DATA_HOME:-$HOME/.local/share}"
export PATH="/opt/workbrew/bin:/opt/homebrew/bin:/usr/local/bin:$HOME/.local/bin:$HOME/go/bin:${AQUA_ROOT_DIR:-$data_home/aquaproj-aqua}/bin:${MISE_DATA_DIR:-$data_home/mise}/shims${PATH:+:$PATH}"
# Set MACUP_BIN to the full path when macup is installed somewhere else.

MACUP_BIN="${MACUP_BIN:-$(command -v macup 2>/dev/null || true)}"
if [ -z "$MACUP_BIN" ]; then
  echo "macup not found in PATH"
  exit 1
fi

if ! json="$("$MACUP_BIN" status --json 2>/dev/null)" || [ -z "$json" ]; then
  echo "macup status unavailable"
  exit 0
fi

if command -v jq >/dev/null 2>&1; then
  parsed="$(printf '%s' "$json" | jq -sr '
    def clean: (if type == "string" then . else "" end)
      | gsub("[\\r\\n\\t]"; " ")
      | gsub("[\\x00-\\x1f\\x7f\u0080-\u009f\u061c\u200e\u200f\u2028-\u202e\u2066-\u2069]"; "")
      | sub("^ +"; "") | sub(" +$"; "");
    if length == 1 and (.[0] | type) == "object" and .[0].schema_version == 2
      and (.[0].prompt_badge | type) == "string" and (.[0].headline | clean) != ""
      and (.[0].severity | IN("ok", "info", "warn", "critical")) then
      .[0]
      | (.prompt_badge | clean) as $b
      | (.headline | clean) as $h
      | if $b == "" then $h else "\($b)  \($h)" end
    else
      "macup status unavailable"
    end
  ' 2>/dev/null || true)"
else
  parsed="$(printf '%s' "$json" | /usr/bin/osascript -l JavaScript -e '
    ObjC.import("Foundation");
    function clean(v) {
      if (typeof v !== "string") return "";
      return v.replace(/[\r\n\t]/g, " ").replace(/[\x00-\x1f\x7f-\x9f\u061c\u200e\u200f\u2028-\u202e\u2066-\u2069]/g, "").replace(/^ +| +$/g, "");
    }
    var out = "macup status unavailable";
    try {
      var data = $.NSFileHandle.fileHandleWithStandardInput.readDataToEndOfFile;
      var ns = $.NSString.alloc.initWithDataEncoding(data, $.NSUTF8StringEncoding);
      var raw = ns && !ns.isNil() ? ObjC.unwrap(ns) : "";
      var p = JSON.parse(raw);
      if (p && p.schema_version === 2 && typeof p.prompt_badge === "string" && clean(p.headline)
          && ["ok", "info", "warn", "critical"].indexOf(p.severity) !== -1) {
        var b = clean(p.prompt_badge);
        var h = clean(p.headline);
        out = b ? (b + "  " + h) : h;
      }
    } catch (e) {}
    out;
  ' 2>/dev/null || true)"
fi

printf '%s\n' "${parsed:-macup status unavailable}"
