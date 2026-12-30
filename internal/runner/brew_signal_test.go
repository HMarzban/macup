package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// brew's helpers run in their own process groups; only an interrupt makes brew
// stop them before macup restores a snapshot.
func TestCancelInterruptsBrewBeforeTerminatingIt(t *testing.T) {
	for _, tc := range []struct{ name, want string }{{"brew", "int"}, {"other", "term"}} {
		for _, separate := range []bool{false, true} {
			dir := t.TempDir()
			bin, marker := filepath.Join(dir, tc.name), filepath.Join(dir, "signal")
			script := "#!/bin/sh\ntrap 'echo int >\"$1\"; exit 130' INT\ntrap 'echo term >\"$1\"; exit 143' TERM\n: >\"$1.ready\"\nwhile :; do /bin/sleep 0.05; done\n"
			if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() {
				defer close(done)
				NewExecRunner([]string{"PATH=/usr/bin:/bin"}).Run(ctx, CmdSpec{Name: bin, Args: []string{marker}, SeparateStreams: separate})
			}()
			waitForFile(t, marker+".ready")
			cancel()
			<-done
			got, _ := os.ReadFile(marker)
			if strings.TrimSpace(string(got)) != tc.want {
				t.Fatalf("%s (separate=%v) received %q, want %q", tc.name, separate, got, tc.want)
			}
		}
	}
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	for range 500 {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s never appeared", path)
}
