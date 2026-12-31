package main

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

// configWarnings lists every setting that will have no effect, including
// disable_steps entries that name no step.
func configWarnings(cfg *config.Config) []config.Warning {
	all := slices.Clone(cfg.Warnings)
	all = append(all, providers.CustomStepWarnings(cfg)...)
	all = append(all, cfg.DisabledStepWarnings(providers.KnownStepIDs(cfg))...)
	for i, w := range all {
		all[i] = config.Warning{Setting: ui.SanitizeText(w.Setting, true), Problem: ui.SanitizeText(w.Problem, true), Env: w.Env}
	}
	return all
}

func printConfigWarnings(w io.Writer, cfg *config.Config) {
	for _, warning := range configWarnings(cfg) {
		source := "config.toml: "
		if warning.Env {
			source = ""
		}
		fmt.Fprintf(w, "macup: %s%s\n", source, warning)
	}
}

// configNotice is shown when a report opens, because the warnings printed
// before the full-screen view are hidden by it.
func configNotice(cfg *config.Config) string {
	if cfg == nil {
		return ""
	}
	n := len(configWarnings(cfg))
	if n == 0 {
		return ""
	}
	verb := "has"
	if n > 1 {
		verb = "have"
	}
	return fmt.Sprintf("config.toml: %s %s no effect. Press D for details.", settingsCount(n), verb)
}

// configDoctorCheck reports whether config.toml parses and takes effect.
func configDoctorCheck(cfg *config.Config) ui.DoctorCheck {
	check := ui.DoctorCheck{Name: "Config (config.toml)", Status: state.StatusOK}
	_, statErr := os.Stat(cfg.ConfigPath)
	missing := os.IsNotExist(statErr)
	if missing && len(configWarnings(cfg)) == 0 {
		check.Detail = fmt.Sprintf("Built-in defaults (no file at %s)", state.ShortPath(cfg.ConfigPath))
		check.Fix = "macup config init"
		return check
	}
	if _, err := config.Load(); err != nil {
		check.Status = state.StatusFail
		check.Detail = fmt.Sprintf("Invalid config: %v", err)
		check.Fix = "macup config edit"
		return check
	}
	if warnings := configWarnings(cfg); len(warnings) > 0 {
		check.Status = state.StatusWarn
		lines := make([]string, len(warnings))
		for i, warning := range warnings {
			lines[i] = warning.String()
		}
		check.Detail = settingsCount(len(warnings)) + " with no effect: " + strings.Join(lines, "; ")
		check.Fix = "macup config edit"
		return check
	}
	check.Detail = fmt.Sprintf("Valid TOML · fetch_jobs=%d · max_parallel=%d · nvm_prune=%v · touchid=%v",
		cfg.FetchJobs, cfg.MaxParallelSteps, cfg.NvmPruneOld, cfg.PreferTouchID)
	return check
}

func settingsCount(n int) string {
	if n == 1 {
		return "1 setting"
	}
	return fmt.Sprintf("%d settings", n)
}
