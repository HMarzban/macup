//go:build darwin

package main

import (
	"bytes"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

const plainHelperEnv = "MACUP_PLAIN_TTY_HELPER"

// openPTY returns the two ends of a new pseudo-terminal.
func openPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	var name [128]byte
	for _, req := range []struct {
		op  uintptr
		arg uintptr
	}{
		{syscall.TIOCPTYGRANT, 0},
		{syscall.TIOCPTYUNLK, 0},
		{syscall.TIOCPTYGNAME, uintptr(unsafe.Pointer(&name[0]))},
	} {
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), req.op, req.arg); errno != 0 {
			t.Skipf("pseudo-terminal ioctl: %v", errno)
		}
	}
	path, _, _ := bytes.Cut(name[:], []byte{0})
	slave, err = os.OpenFile(string(path), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("open %s: %v", path, err)
	}
	return master, slave
}

// Plain output on a real terminal carries no escape codes, not even the ones a
// library writes before main runs to ask about the background colour.
func TestPlainModeSendsNoEscapeCodesToATerminal(t *testing.T) {
	if os.Getenv(plainHelperEnv) == "1" {
		os.Stdout.WriteString("plain helper TERM=" + os.Getenv("TERM") + "\n")
		os.Exit(0)
	}
	master, slave := openPTY(t)
	defer master.Close()
	// "--" ends the test binary's own flags; macup's start-up code still sees --plain.
	cmd := exec.Command(os.Args[0], "-test.run=^TestPlainModeSendsNoEscapeCodesToATerminal$", "--", "--plain")
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "CI=") || strings.HasPrefix(kv, "TERM=")
	}), "TERM=xterm-256color", plainHelperEnv+"=1")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	slave.Close()

	read := make(chan []byte)
	go func() {
		var out []byte
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			out = append(out, buf[:n]...)
			if err != nil {
				read <- out
				return
			}
		}
	}()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("helper did not finish")
	}
	out := <-read
	if bytes.IndexByte(out, 0x1b) >= 0 {
		t.Fatalf("escape codes on a terminal: %q", out)
	}
	// The setting that silences the query must not leak into what macup runs.
	if !bytes.Contains(out, []byte("plain helper TERM=xterm-256color")) {
		t.Fatalf("output = %q", out)
	}
}
