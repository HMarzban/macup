package engine

import "github.com/HMarzban/macup/internal/state"

// SetScan records whether this step's listing completed, when the step status
// alone does not say (for example, the list worked but an upgrade did not).
func (sc *StepContext) SetScan(s state.SourceStatus) {
	sanitizeFields(&s.Reason)
	sc.mu.Lock()
	sc.rec.Scan = &s
	sc.mu.Unlock()
}

// CheckedEmpty marks a skip that still answers the question: the tool is turned
// off or gone, so nothing is pending and older findings can be dropped.
func (sc *StepContext) CheckedEmpty() { sc.SetScan(state.SourceStatus{State: state.SourceOK}) }

// SetAdvisory records whether this step's security lookup completed.
func (sc *StepContext) SetAdvisory(s state.SourceStatus) {
	sanitizeFields(&s.Reason)
	sc.mu.Lock()
	sc.rec.Advisory = &s
	sc.mu.Unlock()
}

// RecordStopped names what a cancelled run was changing (unknown) and what it
// never reached (notStarted).
func (sc *StepContext) RecordStopped(unknown, notStarted []string) {
	for _, list := range [][]string{unknown, notStarted} {
		for i := range list {
			sanitizeFields(&list[i])
		}
	}
	sc.mu.Lock()
	sc.rec.Unknown = append(sc.rec.Unknown, unknown...)
	sc.rec.NotStarted = append(sc.rec.NotStarted, notStarted...)
	sc.mu.Unlock()
}

// AddFailedPackage records a package or command that was attempted and did not
// work. A live run counts each one as a failure. An empty Kind marks a command
// that is not listed as a pending package.
func (sc *StepContext) AddFailedPackage(f state.FailedPackage) {
	sanitizeFields(&f.Kind, &f.Name, &f.OldVer, &f.NewVer, &f.Reason)
	sc.mu.Lock()
	sc.rec.FailedPackages = append(sc.rec.FailedPackages, f)
	sc.mu.Unlock()
}
