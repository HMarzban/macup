package main

import "github.com/HMarzban/macup/internal/config"

// Every imported package has initialised by now; see config.RestoreTerm.
func init() { config.RestoreTerm() }
