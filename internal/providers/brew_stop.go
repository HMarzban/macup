package providers

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
)

// brewStartLine is what brew prints when it begins installing a package.
var brewStartLine = regexp.MustCompile(`^==> (?:Upgrading|Installing|Reinstalling|Pouring) ([^ ]+)`)

// formulaWatch follows brew's output so a stopped run can tell the formula
// that was being installed from the ones that were done or never begun.
type formulaWatch struct {
	names    map[string]string // short token -> formula
	current  string
	finished map[string]bool
}

func newFormulaWatch(targets []automate.FormulaTarget) *formulaWatch {
	w := &formulaWatch{names: map[string]string{}, finished: map[string]bool{}}
	for _, t := range targets {
		w.names[automate.BrewShortToken(t.Name)] = t.Name
	}
	return w
}

func (w *formulaWatch) line(l string) {
	if m := brewSummaryLine.FindStringSubmatch(l); m != nil {
		if name, ok := w.names[m[1]]; ok {
			w.finished[name] = true
			if w.current == name {
				w.current = ""
			}
		}
		return
	}
	if m := brewStartLine.FindStringSubmatch(l); m != nil {
		token, _, _ := strings.Cut(m[1], "--")
		if name, ok := w.names[automate.BrewShortToken(token)]; ok && !w.finished[name] {
			w.current = name
		}
	}
}

// recordStoppedFormulae sorts the formulae the transaction could not report on
// into upgraded, unknown and not started. It reads the installed versions even
// though the run is cancelled: that is the moment the user needs them.
func recordStoppedFormulae(ctx context.Context, sc *engine.StepContext, brew *BrewEnv, targets []automate.FormulaTarget,
	res automate.FormulaUpgradeResult, w *formulaWatch, done func(name string)) {
	handled := map[string]bool{}
	for _, o := range res.Outcomes {
		if o.Upgraded || o.RolledBack || o.RollbackNote != "" {
			handled[o.Name] = true
		}
	}
	for _, d := range res.Dropped {
		handled[d.Name] = true
	}

	installed, known := installedFormulaVersions(context.WithoutCancel(ctx), sc, brew, targets)
	var unknown, notStarted []string
	for _, t := range targets {
		switch {
		case handled[t.Name]:
		case w.finished[t.Name] || (w.current != t.Name && slices.Contains(installed[automate.BrewShortToken(t.Name)], t.NewVer)):
			done(t.Name)
		case w.current == t.Name || !known:
			unknown = append(unknown, t.Name)
		default:
			notStarted = append(notStarted, t.Name)
		}
	}
	sc.RecordStopped(unknown, notStarted)
}

func installedFormulaVersions(ctx context.Context, sc *engine.StepContext, brew *BrewEnv, targets []automate.FormulaTarget) (map[string][]string, bool) {
	args := []string{"list", "--formula", "--versions", "--"}
	for _, t := range targets {
		args = append(args, t.Name)
	}
	r := sc.Runner.Run(ctx, runner.CmdSpec{Name: brew.Bin, Args: args, Timeout: 20 * time.Second})
	out := map[string][]string{}
	for _, line := range strings.Split(r.Output, "\n") {
		if f := strings.Fields(line); len(f) > 1 {
			out[f[0]] = f[1:]
		}
	}
	return out, len(out) > 0
}

func brewNames(pkgs ...[]brewPkg) []string {
	var names []string
	for _, group := range pkgs {
		for _, p := range group {
			names = append(names, p.Name)
		}
	}
	return names
}
