package main

import (
	"fmt"
	"strings"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/ui"
)

// startHelp is the first help screen: a heading, then command and purpose.
var startHelp = []struct {
	heading string
	rows    [][2]string
}{
	{"Start here", [][2]string{
		{"macup check", "See what is outdated. Changes nothing."},
		{"macup plan", "Risk and undo options for each update."},
		{"macup", "Update everything now."},
		{"macup -i", "Choose what to update."},
	}},
	{"After an update", [][2]string{
		{"macup report", "What happened."},
		{"macup rollback", "Undo a Homebrew formula or app update."},
		{"macup status", "Last known state, without checking again."},
	}},
	{"In the background", [][2]string{
		{"macup autopilot", "Turn background checks or updates on and off."},
	}},
	{"Set up and fix", [][2]string{
		{"macup init", "Guided setup."},
		{"macup settings", "Preferences."},
		{"macup doctor", "Find problems."},
	}},
}

// printUsage is `macup --help`; `macup help all` prints everything.
func printUsage(mode ui.RenderMode, theme ui.Theme) {
	plain := mode == ui.ModeASCII
	heading := func(s string) string {
		if plain {
			return s
		}
		return theme.LaneHdr.Render(s)
	}
	command := func(s string) string {
		s += strings.Repeat(" ", max(0, 19-len(s)))
		if plain {
			return s
		}
		return theme.Cyan.Render(s)
	}
	fmt.Printf("macup %s - keep your Mac's tools and apps up to date\n", config.Version)
	for _, group := range startHelp {
		fmt.Println()
		fmt.Println(heading(group.heading))
		for _, row := range group.rows {
			fmt.Println("  " + command(row[0]) + row[1])
		}
	}
	fmt.Println()
	fmt.Println("All commands and options: macup help all")
}
