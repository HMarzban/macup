package providers

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
)

func TestElectronGitHubTagWithPrefixYieldsItsVersion(t *testing.T) {
	for tag, want := range map[string]string{
		"v2.1.0":                  "2.1.0",
		"app-v2.1.0":              "2.1.0",
		"desktop-v2.1.0":          "2.1.0",
		"release-2.1.0":           "2.1.0",
		"myapp-desktop-v2.1.0":    "2.1.0",
		"desktop%2Fv2.1.0":        "2.1.0",
		"%40acme%2Fmyapp%402.1.0": "2.1.0",
		"server-v9.0.0":           "", // another component's release
		"stable":                  "",
		"v2.1.0-beta.1":           "",
	} {
		t.Run(tag, func(t *testing.T) {
			noFollow := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			client := &http.Client{CheckRedirect: noFollow, Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				h := http.Header{}
				h.Set("Location", "https://github.com/acme/myapp/releases/tag/"+tag)
				return &http.Response{StatusCode: http.StatusFound, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
			})}
			eu := electronUpdateConfig{Provider: "github", Owner: "acme", Repo: "myapp"}
			latest, _, ok, _ := fetchElectronLatest(t.Context(), runner.NewFeedClient(runner.FeedClientOptions{ReadOnly: true}), client, LoadFeedCache(""), eu, false)
			if latest != want || ok != (want != "") {
				t.Errorf("latest = %q ok=%v, want %q", latest, ok, want)
			}
		})
	}
}
