package main

import (
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
)

var caffeinatePath = "/usr/bin/caffeinate"

// keepAwake stops idle sleep from suspending an update. caffeinate watches
// macup's own PID, so it cannot outlive a crashed run. It is best effort: the
// returned func ends it and is safe to call when it never started.
func keepAwake() (stop func()) {
	cmd := exec.Command(caffeinatePath, "-i", "-w", strconv.Itoa(os.Getpid()))
	// Its own group: Ctrl+C must not end it while macup is still cleaning up.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return func() {}
	}
	return sync.OnceFunc(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
}
