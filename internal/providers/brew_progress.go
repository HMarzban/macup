package providers

import (
	"regexp"

	"github.com/HMarzban/macup/internal/automate"
)

// brewSummaryLine is what brew prints when it has finished installing a formula.
var brewSummaryLine = regexp.MustCompile(`/Cellar/([^/]+)/[^/:]+: [0-9,]+ files?, `)

// countFinishedFormulae watches a batched upgrade's output and calls finished
// once for each requested formula that brew completes.
func countFinishedFormulae(names []string, finished func(done int, name string)) func(line string) {
	waiting := make(map[string]string, len(names))
	for _, name := range names {
		waiting[automate.BrewShortToken(name)] = name
	}
	done := 0
	return func(line string) {
		m := brewSummaryLine.FindStringSubmatch(line)
		if m == nil {
			return
		}
		if name, ok := waiting[m[1]]; ok {
			delete(waiting, m[1])
			done++
			finished(done, name)
		}
	}
}
