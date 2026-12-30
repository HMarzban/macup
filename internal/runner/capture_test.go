package runner

import (
	"context"
	"strings"
	"testing"
)

// The reason a long command failed is at the end of its output, so the cap must
// keep both ends, and cut only between lines so redaction never sees half one.
func TestExecRunnerOutputCapKeepsHeadAndTail(t *testing.T) {
	const line = "password=hunter2hunter2hunter2"
	script := `echo FIRST; yes "$1" | head -n 300000; echo "Error: the real reason"; exit 1`
	for name, separate := range map[string]bool{"combined": false, "separate": true} {
		t.Run(name, func(t *testing.T) {
			res := NewExecRunner(nil).Run(context.Background(), CmdSpec{
				Name: "/bin/sh", Args: []string{"-c", script, "sh", line},
				DisableStall: true, SeparateStreams: separate,
			})
			captured := []string{res.Output}
			if separate {
				captured = append(captured, res.Stdout)
			}
			for _, out := range captured {
				if len(out) > 4*1024*1024 {
					t.Fatalf("output not capped: %d bytes", len(out))
				}
				lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
				if lines[0] != "FIRST" || lines[len(lines)-1] != "Error: the real reason" {
					t.Fatalf("lost an end: first %q, last %q", lines[0], lines[len(lines)-1])
				}
				markers := 0
				for _, l := range lines[1 : len(lines)-1] {
					switch l {
					case line:
					case "[... output truncated ...]":
						markers++
					default:
						t.Fatalf("partial line kept: %q", l)
					}
				}
				if markers != 1 {
					t.Fatalf("truncation markers = %d, want 1", markers)
				}
			}
		})
	}
}
