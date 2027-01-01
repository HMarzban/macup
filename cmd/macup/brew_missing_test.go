package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/state"
)

func TestRunNamesAMistypedBrewBin(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	cfg := "brew_bin = \"/nonexistent/bin/brwe\"\nnotify = false\nauto_discover_ecosystems = false\n"
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestRunMainHelperProcess$")
	cmd.Env = []string{
		"HOME=" + dir, "MACUP_CONFIG=" + cfgPath, "PATH=/usr/bin:/bin:/usr/sbin:/sbin",
		"MACUP_STATE_DIR=" + filepath.Join(dir, "state"), "MACUP_LOG_DIR=" + filepath.Join(dir, "logs"),
		helperArgsEnv + "=check --plain --only housekeeping",
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	_, _ = cmd.Output()
	want := `brew_bin "/nonexistent/bin/brwe" is not an executable file; Homebrew steps are skipped`
	if n := strings.Count(stderr.String(), want); n != 1 {
		t.Fatalf("stderr has %d copies of %q:\n%s", n, want, stderr.String())
	}
}

func TestDoctorBrewCheckDoesNotPassABadHomebrew(t *testing.T) {
	cfg := &config.Config{BrewBin: "/nonexistent/bin/brwe"}
	got := doctorBrewCheck(context.Background(), cfg, nil, nil)
	if got.Status != state.StatusFail || !strings.Contains(got.Detail, "brew_bin") {
		t.Errorf("mistyped brew_bin: %v %q", got.Status, got.Detail)
	}
	for name, body := range map[string]string{"fails": "exit 1", "is not brew": "exit 0"} {
		bin, _ := writeFakeBrew(t, body)
		got := doctorBrewCheck(context.Background(), &config.Config{BrewBin: bin},
			&providers.BrewEnv{Bin: bin, Prefix: filepath.Dir(bin)}, nil)
		if got.Status == state.StatusOK {
			t.Errorf("brew --version %s but doctor says OK: %q", name, got.Detail)
		}
	}
}
