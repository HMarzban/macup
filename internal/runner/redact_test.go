package runner

import (
	"strings"
	"testing"
)

func TestRedactSecrets(t *testing.T) {
	cases := []struct {
		name   string
		input  string
		secret string
		want   string
	}{
		{
			name:   "Bearer header",
			input:  "Authorization: Bearer super_secret_jwt_token_12345",
			secret: "super_secret_jwt_token_12345",
			want:   "Authorization: Bearer [REDACTED]",
		},
		{
			name:   "GitHub classic token",
			input:  "Using token ghp_1234567890abcdefghij1234567890 for API",
			secret: "ghp_1234567890abcdefghij1234567890",
			want:   "Using token [REDACTED_GH_TOKEN] for API",
		},
		{
			name:   "npm authToken",
			input:  "//registry.npmjs.org/:_authToken=npm_AbCdEfGhIjKlMnOpQrStUvWxYz1234",
			secret: "npm_AbCdEfGhIjKlMnOpQrStUvWxYz1234",
			want:   "//registry.npmjs.org/:_authToken=[REDACTED]",
		},
		{
			name:   "URL basic auth",
			input:  "fetching https://alice:mysecretpass@private.registry.internal/pkg.tgz",
			secret: "mysecretpass",
			want:   "fetching https://alice:[REDACTED]@private.registry.internal/pkg.tgz",
		},
		{
			name:   "API key",
			input:  "ANTHROPIC_API_KEY=sk-ant-api03-abcdefghijklmnopqrstuvwxyz1234",
			secret: "sk-ant-api03-abcdefghijklmnopqrstuvwxyz1234",
			want:   "ANTHROPIC_API_KEY=[REDACTED_API_KEY]",
		},
		{
			name:   "AWS access key",
			input:  "aws key AKIAIOSFODNN7EXAMPLE used",
			secret: "AKIAIOSFODNN7EXAMPLE",
			want:   "aws key [REDACTED_AWS_KEY] used",
		},
	}

	for _, tc := range cases {
		got := RedactSecrets(tc.input)
		if strings.Contains(got, tc.secret) {
			t.Errorf("%s: secret leaked in %q", tc.name, got)
		}
		if got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}

	// Normal Homebrew / Go / npm log lines must remain untouched!
	normal := "==> Pouring gh--2.106.0.arm64_sequoia.bottle.tar.gz from https://ghcr.io/v2/homebrew/core"
	if got := RedactSecrets(normal); got != normal {
		t.Errorf("normal log modified: got %q, want %q", got, normal)
	}
}

func TestMacOSMajorVersion(t *testing.T) {
	cases := []struct {
		ver  string
		want int
	}{
		{"14.6.1", 14},
		{"13.7", 13},
		{"15.3.2", 15},
		{"27.2.1", 27},
		{"", 0},
		{"invalid", 0},
	}
	for _, tc := range cases {
		if got := MacOSMajorVersion(tc.ver); got != tc.want {
			t.Errorf("MacOSMajorVersion(%q) = %d, want %d", tc.ver, got, tc.want)
		}
	}
}
