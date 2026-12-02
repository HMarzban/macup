package automate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

func TestSendRichNotificationPassesOptionTerminator(t *testing.T) {
	mr := &mockRunner{}
	usedApp, err := SendRichNotification(context.Background(), mr, Notification{
		Title: "-eproperty p : 1",
		Body:  "body",
	}, NotifierConfig{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if usedApp {
		t.Fatalf("expected osascript fallback (usedApp=false) with empty NotifierConfig")
	}
	calls := mr.recordedCalls()
	if len(calls) != 1 || !strings.Contains(calls[0], "-- -eproperty p : 1  body") {
		t.Fatalf("SendRichNotification missing '--' before argv: %v", calls)
	}
}

func TestVerifyFormulaRejectsTraversalAndLeadingDash(t *testing.T) {
	tmp := t.TempDir()
	for _, pair := range [][2]string{{"../etc", "1.0"}, {"gh", "../../bin"}, {"--all", "1.0"}} {
		vr := VerifyFormula(context.Background(), nil, tmp, "/opt/homebrew/bin/brew", pair[0], pair[1])
		if vr.Passed || !vr.HardFailure {
			t.Errorf("VerifyFormula(%q, %q) must fail closed, got %+v", pair[0], pair[1], vr)
		}
	}
}

func TestApplyStagedCaskRejectsTraversalAndDashToken(t *testing.T) {
	tmp := t.TempDir()
	store := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	ds := state.NewDaemonState()
	mr := &mockRunner{}

	bad := []state.StagedCask{
		{Token: "--no-quarantine", AppName: "Foo.app", OldVer: "1.0", NewVer: "1.1", SafeAuto: true},
		{Token: "foo", AppName: "../Evil.app", OldVer: "1.0", NewVer: "1.1", SafeAuto: true},
		{Token: "foo", AppName: "NotAnApp", OldVer: "1.0", NewVer: "1.1", SafeAuto: true},
	}
	for _, sc := range bad {
		if _, _, err := ApplyStagedCask(context.Background(), mr, store, tmp, "/opt/homebrew/bin/brew", tmp, sc, 7, ds, time.Now()); err == nil {
			t.Errorf("expected ApplyStagedCask(%+v) to reject unsafe token/app", sc)
		}
	}
	if len(mr.recordedCalls()) != 0 {
		t.Fatalf("expected 0 runner calls for invalid staged casks, got %v", mr.recordedCalls())
	}
}

func TestRotateDaemonLogRejectsSymlinkAndUses0600(t *testing.T) {
	tmp := t.TempDir()
	victim := filepath.Join(tmp, "victim.log")
	payload := strings.Repeat("A", 4096)
	if err := os.WriteFile(victim, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(tmp, "daemon.log")
	if err := os.Symlink(victim, linkPath); err != nil {
		t.Fatal(err)
	}
	if rotated, err := RotateDaemonLog(linkPath, 1024); err == nil || rotated {
		t.Fatalf("RotateDaemonLog must refuse symlink, got rotated=%v err=%v", rotated, err)
	}
	// Regular file rotates cleanly with 0600 permissions.
	realLog := filepath.Join(tmp, "real-daemon.log")
	if err := os.WriteFile(realLog, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	rotated, err := RotateDaemonLog(realLog, 1024)
	if err != nil || !rotated {
		t.Fatalf("RotateDaemonLog regular file failed: rotated=%v err=%v", rotated, err)
	}
	st, err := os.Stat(realLog + ".1")
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("expected rotated log perm 0600, got %v (err=%v)", st.Mode().Perm(), err)
	}
}

func TestIsPathInsideDirRejectsSymlinkEscape(t *testing.T) {
	tmp := t.TempDir()
	base := filepath.Join(tmp, "rollbacks")
	outside := filepath.Join(tmp, "outside")
	_ = os.MkdirAll(base, 0o700)
	_ = os.MkdirAll(outside, 0o700)
	link := filepath.Join(base, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if isPathInsideDir(link, base) {
		t.Fatalf("isPathInsideDir must reject symlink escaping base")
	}
}
