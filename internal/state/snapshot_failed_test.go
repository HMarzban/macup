package state

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// fakeSnapshotBrew fails the commands named in BREW_FAIL.
func fakeSnapshotBrew(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "brew")
	script := `#!/bin/sh
case " $BREW_FAIL " in *" $1 "*) echo "Error: untrusted tap" >&2; exit 1 ;; esac
case "$1" in
  list) [ "$2" = "--formula" ] && echo "jq 1.7" ; [ "$2" = "--cask" ] && echo "lab 1.0" ;;
  tap) echo "me/tap" ;;
  bundle) for a; do case "$a" in --file=*) echo 'brew "jq"' > "${a#--file=}" ;; esac; done ;;
esac
exit 0
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestSnapshotSaysWhichSectionsCouldNotBeRead(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/bin:/usr/bin")
	t.Setenv("GOBIN", "")
	store := NewStore(filepath.Join(home, "state"), filepath.Join(home, "logs"), 5, 5)
	brew := fakeSnapshotBrew(t)
	capture := func() *MachineSnapshot {
		t.Helper()
		snap, err := CaptureSnapshot(t.Context(), store, brew, filepath.Join(home, "nvm"), "h", "15", nil,
			SnapshotOptions{BrewPrefix: filepath.Join(home, "prefix")})
		if err != nil {
			t.Fatal(err)
		}
		return snap
	}

	good := capture()
	if len(good.Failed) != 0 || len(good.BrewFormulae) != 1 {
		t.Fatalf("healthy snapshot: %+v", good)
	}
	t.Setenv("BREW_FAIL", "list tap bundle")
	bad := capture()
	want := []string{"Brewfile", "Homebrew casks", "Homebrew formulae", "Homebrew taps"}
	if !slices.Equal(bad.Failed, want) {
		t.Fatalf("failed sections = %v, want %v", bad.Failed, want)
	}
	if data, err := os.ReadFile(store.BrewfilePath()); err != nil || len(data) == 0 {
		t.Fatalf("the previous Brewfile must be kept: %q %v", data, err)
	}

	for _, pair := range [][2]*MachineSnapshot{{good, bad}, {bad, good}} {
		diff := ComputeSnapshotDiff(pair[0], pair[1])
		if diff.TotalAdded+diff.TotalRemoved+diff.TotalChanged != 0 {
			t.Fatalf("an unreadable section shows as a change: %+v", diff)
		}
		if !slices.Equal(diff.Skipped, []string{"Homebrew formulae", "Homebrew casks", "Homebrew taps"}) {
			t.Fatalf("skipped = %v", diff.Skipped)
		}
	}
}
