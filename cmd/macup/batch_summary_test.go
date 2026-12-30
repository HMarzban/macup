package main

import "testing"

func TestPartialBatchNamesWhatFailed(t *testing.T) {
	for _, c := range []struct {
		failed []string
		want   string
	}{
		{[]string{"toyecho"}, "Applied 2, 1 failed: toyecho"},
		{[]string{"a", "b", "c", "d", "e"}, "Applied 2, 5 failed: a, b, c, +2 more (see the log)"},
	} {
		if got := partialSummary("Applied", 2, c.failed); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}
