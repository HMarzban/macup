#!/usr/bin/env bash
# SketchyBar item for cached macup status.
# Add to sketchybarrc:
#   sketchybar --add item macup right \
#              --set macup update_freq=300 updates=on script="$HOME/.config/sketchybar/plugins/sketchybar_macup.sh" \
#                          click_script="open -a Terminal && osascript -e 'tell app \"Terminal\" to do script \"macup\"'"

set -euo pipefail
data_home="${XDG_DATA_HOME:-$HOME/.local/share}"
export PATH="/opt/workbrew/bin:/opt/homebrew/bin:/usr/local/bin:$HOME/.local/bin:$HOME/go/bin:${AQUA_ROOT_DIR:-$data_home/aquaproj-aqua}/bin:${MISE_DATA_DIR:-$data_home/mise}/shims${PATH:+:$PATH}"
# Set MACUP_BIN to the full path when macup is installed somewhere else.

emit_unavailable() {
  sketchybar --set "${NAME:-macup}" drawing=on "label=!" "label.color=0xffef4444"
  exit 0
}

MACUP_BIN="${MACUP_BIN:-$(command -v macup 2>/dev/null || true)}"
if [ -z "$MACUP_BIN" ] || ! json="$("$MACUP_BIN" status --json 2>/dev/null)" || [ -z "$json" ]; then
  emit_unavailable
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
      .[0] | (.prompt_badge | clean), .severity
    else
      empty
    end
  ' 2>/dev/null || true)"
else
  parsed="$(printf '%s' "$json" | /usr/bin/osascript -l JavaScript -e '
    ObjC.import("Foundation");
    function clean(v) {
      if (typeof v !== "string") return "";
      return v.replace(/[\r\n\t]/g, " ").replace(/[\x00-\x1f\x7f-\x9f\u061c\u200e\u200f\u2028-\u202e\u2066-\u2069]/g, "").replace(/^ +| +$/g, "");
    }
    var out = "";
    try {
      var data = $.NSFileHandle.fileHandleWithStandardInput.readDataToEndOfFile;
      var ns = $.NSString.alloc.initWithDataEncoding(data, $.NSUTF8StringEncoding);
      var raw = ns && !ns.isNil() ? ObjC.unwrap(ns) : "";
      var p = JSON.parse(raw);
      if (p && p.schema_version === 2 && typeof p.prompt_badge === "string" && clean(p.headline)
          && ["ok", "info", "warn", "critical"].indexOf(p.severity) !== -1) {
        out = [clean(p.prompt_badge), p.severity].join("\n");
      }
    } catch (e) {}
    out;
  ' 2>/dev/null || true)"
fi

[ -n "$parsed" ] || emit_unavailable
{
  IFS= read -r badge || true
  IFS= read -r sev || true
} <<< "$parsed"
if [ -z "$badge" ]; then
  case "$sev" in
    warn) badge="?" ;;
    critical) badge="!" ;;
  esac
fi

if [ -z "$badge" ]; then
  sketchybar --set "${NAME:-macup}" drawing=off updates=on
else
  color="0xfff59e0b"
  [ "$sev" = "critical" ] && color="0xffef4444"
  sketchybar --set "${NAME:-macup}" drawing=on "label=$badge" "label.color=$color"
fi
