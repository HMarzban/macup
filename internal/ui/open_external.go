package ui

import (
	"os/exec"

	tea "github.com/charmbracelet/bubbletea"
)

// runOpen waits for /usr/bin/open, so a success is only reported when it was
// one. Tests replace it.
var runOpen = func(args ...string) error { return exec.Command("/usr/bin/open", args...).Run() }

const openFailedText = "Could not open, press y to copy"

// openFailedMsg carries the address or path that did not open.
type openFailedMsg struct{ target string }

// openCmd opens the last argument and reports what happened.
func openCmd(done string, args ...string) tea.Cmd {
	return func() tea.Msg {
		if runOpen(args...) != nil {
			return openFailedMsg{target: args[len(args)-1]}
		}
		return toastMsg{text: done}
	}
}
