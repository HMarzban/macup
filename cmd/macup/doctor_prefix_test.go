package main

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestDoctorNamesTheOwnerOfAHomebrewThisAccountCannotWrite(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	prefix := t.TempDir()
	bin := untrustedTapBrew(t, t.TempDir())
	if err := os.MkdirAll(filepath.Join(prefix, "Cellar"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(prefix, "Cellar"), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(prefix, "Cellar"), 0o755) })

	cfg := config.Default()
	got := doctorBrewCheck(t.Context(), cfg, &providers.BrewEnv{Bin: bin, Prefix: prefix}, &runner.ExecRunner{})

	if got.Status != state.StatusWarn || !strings.Contains(got.Detail, me.Username) ||
		!strings.Contains(got.Detail, "cannot be upgraded from this account") {
		t.Fatalf("check = %+v", got)
	}
}
