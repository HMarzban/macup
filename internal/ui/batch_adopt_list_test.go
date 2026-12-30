package ui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestBatchAdoptNamesEveryApp(t *testing.T) {
	var targets []AdoptTarget
	for i := 1; i <= 12; i++ {
		targets = append(targets, AdoptTarget{AppName: fmt.Sprintf("Sample %02d", i), Cask: fmt.Sprintf("sample-%02d", i)})
	}
	targets[11].Open, targets[11].Outdated = true, true
	box, _ := RenderPromptModal(confirmState{kind: confirmBatchAdopt, targets: targets}, NewTheme(ModeASCII), 80)
	out := ansi.Strip(box)
	for _, a := range targets {
		if !strings.Contains(out, a.AppName) {
			t.Errorf("dialog does not name %s", a.AppName)
		}
	}
	if !strings.Contains(out, "Sample 12 [outdated] (open)") {
		t.Errorf("open and outdated marks are lost:\n%s", out)
	}
	if strings.Contains(out, "more") {
		t.Errorf("dialog still hides some apps:\n%s", out)
	}
	if n := strings.Count(out, "\n"); n > 20 {
		t.Errorf("dialog is %d lines, too tall for a 24-row terminal", n)
	}
}
