package providers

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
)

var reUntrustedPackage = regexp.MustCompile(`Refusing to load (?:formula|cask) (\S+) from untrusted tap`)

// maxUntrustedNamed bounds how many packages are looked up one refusal at a time.
const maxUntrustedNamed = 20

// warnUntrustedTaps marks the check incomplete when Homebrew ignores installed
// packages: `brew outdated` leaves them out without saying so.
func warnUntrustedTaps(ctx context.Context, sc *engine.StepContext, brew *BrewEnv) {
	var names, fixes []string
	formulae, casks := UntrustedInstalled(ctx, sc.Runner, brew)
	for _, group := range []struct {
		flag   string
		hidden []string
	}{{"--formula", formulae}, {"--cask", casks}} {
		if len(group.hidden) > 0 {
			names = append(names, group.hidden...)
			fixes = append(fixes, "brew trust "+group.flag+" "+strings.Join(group.hidden, " "))
		}
	}
	if len(names) == 0 {
		return
	}
	sc.MarkIncomplete()
	sc.Warn("Homebrew ignores packages from untrusted taps, so their updates are not listed or installed: " + strings.Join(names, ", "))
	for _, fix := range fixes {
		sc.AddFix(fix)
	}
}

// UntrustedInstalled returns the installed tap formulae and casks Homebrew
// ignores because their tap is not trusted.
func UntrustedInstalled(ctx context.Context, r runner.Runner, brew *BrewEnv) (formulae, casks []string) {
	if r == nil || brew == nil || brew.Bin == "" {
		return nil, nil
	}
	return untrustedInstalled(ctx, r, brew, "--formula"), untrustedInstalled(ctx, r, brew, "--cask")
}

// untrustedInstalled returns the installed tap packages Homebrew refuses to load.
// Asking about them does not run their code.
func untrustedInstalled(ctx context.Context, r runner.Runner, brew *BrewEnv, kind string) (hidden []string) {
	run := func(args ...string) runner.Result {
		return r.Run(ctx, runner.CmdSpec{
			Name:            brew.Bin,
			Args:            args,
			Env:             []string{"SUDO_ASKPASS=/usr/bin/false", "HOMEBREW_NO_COLOR=1"},
			Timeout:         30 * time.Second,
			SeparateStreams: args[0] == "list",
		})
	}
	list := run("list", kind, "--full-name")
	if list.ExitCode != 0 {
		return nil
	}
	out := list.Stdout
	if out == "" {
		out = list.Output
	}
	// Only tap packages have a slash in their full name.
	var names []string
	for _, name := range strings.Fields(out) {
		if strings.Count(name, "/") == 2 && IsValidBrewToken(name) {
			names = append(names, name)
		}
	}
	for len(names) > 0 && len(hidden) < maxUntrustedNamed {
		res := run(append([]string{"info", "--json=v2", kind, "--"}, names...)...)
		m := reUntrustedPackage.FindStringSubmatch(res.Output)
		if res.ExitCode == 0 || m == nil {
			break
		}
		i := slices.Index(names, m[1])
		if i < 0 {
			break
		}
		names = slices.Delete(names, i, i+1)
		hidden = append(hidden, m[1])
	}
	return hidden
}
