#!/usr/bin/env bash
# SketchyBar item script for macup (0 MB idle RAM, <10ms local cache read).
# Add to sketchybarrc:
#   sketchybar --add item macup right \
#              --set macup update_freq=300 script="$HOME/.config/sketchybar/plugins/sketchybar_macup.sh" \
#                          click_script="open -a Terminal && osascript -e 'tell app \"Terminal\" to do script \"macup\"'"

set -euo pipefail
export PATH="/opt/workbrew/bin:/opt/homebrew/bin:/usr/local/bin:$HOME/.local/bin:$HOME/go/bin${PATH:+:$PATH}"

MACUP_BIN="$(command -v macup 2>/dev/null || true)"
[ -n "$MACUP_BIN" ] || exit 0

json="$("$MACUP_BIN" status --json 2>/dev/null || echo '{}')"
if command -v jq >/dev/null 2>&1; then
  parsed="$(printf '%s' "$json" | jq -sr '
    def clean: (if type == "string" then . else "" end)
      | gsub("[\\r\\n\\t]"; " ")
      | gsub("[\\x00-\\x1f\\x7f\u0080-\u009f]"; "")
      | sub("^ +"; "") | sub(" +$"; "");
    (if length == 1 and (.[0] | type) == "object" then .[0] else {} end)
    | (.prompt_badge | clean),
      (.severity | clean | if . == "" then "ok" else . end)
  ' 2>/dev/null || true)"
else
  parsed="$(printf '%s' "$json" | /usr/bin/osascript -l JavaScript -e '
    ObjC.import("Foundation");
    function clean(v) {
      if (typeof v !== "string") return "";
      return v.replace(/[\r\n\t]/g, " ").replace(/[\x00-\x1f\x7f-\x9f]/g, "").replace(/^ +| +$/g, "");
    }
    var d = {};
    try {
      var data = $.NSFileHandle.fileHandleWithStandardInput.readDataToEndOfFile;
      var ns = $.NSString.alloc.initWithDataEncoding(data, $.NSUTF8StringEncoding);
      var raw = ns && !ns.isNil() ? ObjC.unwrap(ns) : "";
      var p = JSON.parse(raw);
      if (p && typeof p === "object" && !Array.isArray(p)) d = p;
    } catch (e) {}
    [clean(d.prompt_badge), clean(d.severity) || "ok"].join("\n");
  ' 2>/dev/null || true)"
fi

{
  IFS= read -r badge || true
  IFS= read -r sev || true
} <<< "$parsed"
sev="${sev:-ok}"

if [ -z "$badge" ]; then
  sketchybar --set "${NAME:-macup}" drawing=off
else
  color="0xfff59e0b"
  [ "$sev" = "critical" ] && color="0xffef4444"
  sketchybar --set "${NAME:-macup}" drawing=on "label=$badge" "label.color=$color"
fi
