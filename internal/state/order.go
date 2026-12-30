package state

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// sortNewestFirst orders record files by the time written inside them. File
// names carry local time, which goes backwards after flying west or when the
// clocks fall back. A file without a readable time keeps its name order, last.
func sortNewestFirst(files []string, field string) {
	at := make(map[string]time.Time, len(files))
	for _, path := range files {
		data, err := ReadSafeFile(filepath.Dir(path), filepath.Base(path), 64<<20)
		if err != nil {
			continue
		}
		var fields map[string]json.RawMessage
		var recorded time.Time
		if json.Unmarshal(data, &fields) == nil && json.Unmarshal(fields[field], &recorded) == nil {
			at[path] = recorded
		}
	}
	slices.SortFunc(files, func(a, b string) int {
		if c := at[b].Compare(at[a]); c != 0 {
			return c
		}
		return strings.Compare(b, a)
	})
}
