package main

import (
	"testing"

	"github.com/HMarzban/macup/internal/config"
)

func TestConfigNotice(t *testing.T) {
	cfg := &config.Config{}
	if got := configNotice(cfg); got != "" {
		t.Fatalf("notice for a clean config: %q", got)
	}
	cfg.Warnings = []config.Warning{{Setting: "general.colour", Problem: "unknown key"}}
	want := "config.toml: 1 setting has no effect. Press D for details."
	if got := configNotice(cfg); got != want {
		t.Fatalf("notice = %q, want %q", got, want)
	}
}
