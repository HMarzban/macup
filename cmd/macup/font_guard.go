package main

import (
	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/ui"
)

// The ui package cannot import automate, which owns the privacy-folder rules.
func init() { ui.ProtectedFontPath = automate.IsProtectedUserPath }
