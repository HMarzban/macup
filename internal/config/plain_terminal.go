package config

import (
	"os"
	"slices"
)

// Bubble Tea asks the terminal for its background colour when its package
// initialises, before main, which puts escape codes into --plain output. Go
// initialises ready packages in import path order, so this one runs first, and
// the question is not asked of a "dumb" terminal. The command must call
// RestoreTerm before anything else reads TERM.
var (
	termSet   bool
	termValue string
	termHeld  bool
)

func init() {
	if !slices.Contains(os.Args[1:], "--plain") {
		return
	}
	termValue, termSet = os.LookupEnv("TERM")
	termHeld = os.Setenv("TERM", "dumb") == nil
}

// RestoreTerm gives TERM back its real value.
func RestoreTerm() {
	if !termHeld {
		return
	}
	termHeld = false
	if termSet {
		_ = os.Setenv("TERM", termValue)
	} else {
		_ = os.Unsetenv("TERM")
	}
}
