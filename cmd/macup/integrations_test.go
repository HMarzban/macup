package main

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// Exercise each standalone integration with the real parsers. Shell functions
// intercept both executables so no installed package manager or UI is touched.
func TestStatusIntegrations(t *testing.T) {
	const harness = `
macup() {
  [ "$*" = "status --json" ] || exit 2
  printf '%s' "$fixture"
  return "$status"
}
sketchybar() { printf '%s\n' "$*"; }
command() {
  if [ "$*" = "-v jq" ] && [ "$parser" = jxa ]; then return 1; fi
  builtin command "$@"
}
source "$1"
`
	type testCase struct {
		name, json, status string
		swift, sketch, ray string
	}
	for _, parser := range []string{"jq", "jxa"} {
		if parser == "jxa" && runtime.GOOS != "darwin" {
			continue
		}
		if _, err := exec.LookPath("jq"); parser == "jq" && err != nil {
			continue
		}
		for _, tc := range []testCase{
			{"healthy", `{"schema_version":2,"prompt_badge":"","severity":"ok","headline":"Up to date"}`, "0", "checkmark.circle", "drawing=off", "Up to date"},
			{"partial", `{"schema_version":2,"prompt_badge":"","severity":"warn","headline":"Partial results"}`, "0", "? | color=", "label=?", "Partial results"},
			{"critical", `{"schema_version":2,"prompt_badge":"↑2!","severity":"critical","headline":"2 updates"}`, "0", "↑2! | color=#ef4444", "label=↑2! label.color=0xffef4444", "↑2!  2 updates"},
			{"missing", "{}", "0", "status unavailable", "label=!", "status unavailable"},
			{"failure", "", "1", "status unavailable", "label=!", "status unavailable"},
		} {
			for script, want := range map[string]string{
				"macup.15m.sh": tc.swift, "sketchybar_macup.sh": tc.sketch, "raycast-macup-status.sh": tc.ray,
			} {
				t.Run(parser+"/"+tc.name+"/"+script, func(t *testing.T) {
					cmd := exec.CommandContext(t.Context(), "/bin/bash", "-c", harness, "integration-test", "../../docs/integrations/"+script)
					cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=/usr/bin:/bin", "parser=" + parser, "fixture=" + tc.json, "status=" + tc.status}
					out, err := cmd.CombinedOutput()
					if err != nil || !strings.Contains(string(out), want) {
						t.Fatalf("want %q, got %q (%v)", want, out, err)
					}
				})
			}
		}
	}
}
