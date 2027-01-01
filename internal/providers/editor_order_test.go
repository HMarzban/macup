package providers

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
)

// Updating extensions starts the editor's own CLI from inside its app bundle,
// which makes the app look open to a cask upgrade running at the same time.
func TestEditorExtensionsWaitForCaskUpgrades(t *testing.T) {
	var mu sync.Mutex
	var order []string
	record := func(id string) {
		mu.Lock()
		defer mu.Unlock()
		order = append(order, id)
	}
	editors := *editorExtensionsStep()
	editors.Run = func(context.Context, *engine.StepContext) { record("editor-extensions") }
	steps := []*engine.Step{
		{ID: "brew-update", Run: func(_ context.Context, sc *engine.StepContext) {
			sc.Shared.SetOutdated(nil, []string{"visual-studio-code"})
		}},
		{ID: "brew-upgrade", DependsOn: []string{"brew-update"}, Run: func(context.Context, *engine.StepContext) {
			time.Sleep(50 * time.Millisecond)
			record("brew-upgrade")
		}},
		&editors,
	}
	engine.Execute(t.Context(), engine.Options{Steps: steps, Parallel: true, MaxWorkers: 4, Config: testIsolatedConfig(t), Runner: emptyRunner()})
	if !slices.Equal(order, []string{"brew-upgrade", "editor-extensions"}) {
		t.Errorf("order = %v", order)
	}
}
