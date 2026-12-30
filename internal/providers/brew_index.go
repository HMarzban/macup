package providers

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// brewIndexAge reports how long ago Homebrew last refreshed its package index:
// the API catalog it downloads, or its own git fetch.
func brewIndexAge(prefix string, now time.Time) (time.Duration, bool) {
	var newest time.Time
	paths := []string{
		filepath.Join(prefix, ".git", "FETCH_HEAD"),
		filepath.Join(prefix, "Homebrew", ".git", "FETCH_HEAD"),
	}
	if catalog, _ := brewAPICatalogPath(); catalog != "" {
		paths = append(paths, catalog)
	}
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil && st.ModTime().After(newest) {
			newest = st.ModTime()
		}
	}
	return now.Sub(newest), !newest.IsZero()
}

// staleIndexNote qualifies "up to date" when this run didn't refresh the index.
func staleIndexNote(prefix string) (sentence, headline string) {
	age, ok := brewIndexAge(prefix, time.Now())
	if !ok {
		return " as of the last brew update (this run didn't refresh)", " (index not refreshed)"
	}
	old := fmt.Sprintf("%dm", max(0, int(age.Minutes())))
	switch {
	case age >= 48*time.Hour:
		old = fmt.Sprintf("%dd", int(age.Hours()/24))
	case age >= time.Hour:
		old = fmt.Sprintf("%dh", int(age.Hours()))
	}
	return fmt.Sprintf(" as of the last brew update, %s ago (this run didn't refresh)", old), fmt.Sprintf(" (index %s old)", old)
}
