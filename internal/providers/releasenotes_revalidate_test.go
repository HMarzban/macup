package providers

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func atomFeed(versions ...string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><feed xmlns="http://www.w3.org/2005/Atom">`)
	for _, v := range versions {
		b.WriteString(`<entry><id>tag:github.com,2008:Repository/1/v` + v + `</id><title>v` + v + `</title>` +
			`<link rel="alternate" href="https://github.com/acme/tool/releases/tag/v` + v + `"/>` +
			`<content type="html">notes for ` + v + `</content></entry>`)
	}
	b.WriteString(`</feed>`)
	return b.String()
}

func TestCachedAtomFeedIsRevalidatedWhenItLacksTheTargetRelease(t *testing.T) {
	var hits atomic.Int32
	var published atomic.Bool
	client := feedTestClient(t, "https://github.com/acme/tool/releases.atom", func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/atom+xml")
		if published.Load() {
			_, _ = w.Write([]byte(atomFeed("1.6.0", "1.5.0")))
			return
		}
		_, _ = w.Write([]byte(atomFeed("1.5.0")))
	})
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	feeds := runner.NewFeedClient(runner.FeedClientOptions{
		StateDir:   t.TempDir(),
		HTTPClient: client,
		Now:        func() time.Time { return now },
	})
	req := func(newVer string) state.ReleaseNoteRequest {
		return state.ReleaseNoteRequest{Kind: "formula", Name: "tool", OldVersion: "1.4.0", NewVersion: newVer, HomepageURL: "https://github.com/acme/tool"}
	}
	fetchReleaseNotesWithClient(context.Background(), feeds, req("1.5.0"))

	// 1.6.0 is published an hour later, well inside the cache lifetime.
	published.Store(true)
	now = now.Add(time.Hour)
	got := fetchReleaseNotesWithClient(context.Background(), feeds, req("1.6.0"))
	if len(got.Entries) == 0 || got.Entries[0].Tag != "v1.6.0" && got.Entries[0].Title != "v1.6.0" {
		t.Fatalf("release being installed is missing: %+v", got.Entries)
	}

	// Once the cache holds the target, it is served without another request.
	before := hits.Load()
	fetchReleaseNotesWithClient(context.Background(), feeds, req("1.6.0"))
	if hits.Load() != before {
		t.Fatalf("cache hit made a request: %d -> %d", before, hits.Load())
	}
}
