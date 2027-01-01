package providers

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
)

// Line formats are those of check_updates in rustup 1.28.2 and 1.29.0.
func TestRustCheckAcrossRustupVersions(t *testing.T) {
	const (
		old128 = "stable-aarch64-apple-darwin - Update available : 1.91.0 (f8297e351 2025-10-28) -> 1.92.0 (ded5c06cf 2025-12-08)\nrustup - Up to date : 1.28.2\n"
		cur128 = "stable-aarch64-apple-darwin - Up to date : 1.92.0 (ded5c06cf 2025-12-08)\nrustup - Up to date : 1.28.2\n"
		old129 = "stable-aarch64-apple-darwin - update available: 1.91.0 (f8297e351 2025-10-28) -> 1.92.0 (ded5c06cf 2025-12-08)\nrustup - up to date: 1.29.0\n"
		cur129 = "stable-aarch64-apple-darwin - up to date: 1.92.0 (ded5c06cf 2025-12-08)\nrustup - up to date: 1.29.0\n"
		broken = "stable-aarch64-apple-darwin - cannot identify installed or update versionserror: download failed\n"
	)
	tests := map[string]struct {
		res     runner.Result
		pending int
		unknown bool
	}{
		"1.28 outdated":     {runner.Result{Output: old128}, 1, false},
		"1.28 current":      {runner.Result{Output: cur128}, 0, false},
		"1.29 outdated":     {runner.Result{Output: old129, ExitCode: 100}, 1, false},
		"1.29 current":      {runner.Result{Output: cur129}, 0, false},
		"command failed":    {runner.Result{Output: "error: could not create temp file", ExitCode: 1}, 0, true},
		"timed out":         {runner.Result{TimedOut: true, ExitCode: 124}, 0, true},
		"unreadable status": {runner.Result{Output: broken}, 0, true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			isolateEcosystemEnv(t)
			cfg := testIsolatedConfig(t)
			cfg.UpdateRust = true
			r := fnRunner("rustup", "/fake/rustup", func(spec runner.CmdSpec) runner.Result {
				if strings.Join(spec.Args, " ") == "check" {
					return tc.res
				}
				return runner.Result{Output: "rustc 1.91.0 (f8297e351 2025-10-28)\n"}
			})
			sr := execStepWithNeutralDir(t, rustStep(), cfg, r, true, t.TempDir())
			if sr.PendingUpdates != tc.pending || sr.Incomplete != tc.unknown {
				t.Errorf("pending=%d incomplete=%v, want %d %v (%q)", sr.PendingUpdates, sr.Incomplete, tc.pending, tc.unknown, sr.Summary)
			}
			if tc.unknown && strings.Contains(recordText(sr), "up to date") {
				t.Errorf("a failed check must not read as current: %q", recordText(sr))
			}
		})
	}
}
