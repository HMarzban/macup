package state

import "testing"

func TestClassifyTransientErrorTaxonomy(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		output   string
		timedOut bool
		want     TransientKind
		cause    string
	}{
		{
			name:   "hard_deny_beats_network_keywords",
			output: "HTTP/2 403 forbidden: connection reset while downloading",
			want:   TransientNone,
		},
		{
			name:   "sha256_mismatch_hard_denied",
			output: "Error: SHA256 mismatch timed out",
			want:   TransientNone,
		},
		{
			name:   "enospc_hard_denied",
			output: "No space left on device (ENOSPC) after connection reset",
			want:   TransientNone,
		},
		{
			name:   "team_id_hard_denied",
			output: "team-id! signing identity mismatch",
			want:   TransientNone,
		},
		{
			name:   "brew_lock_contention",
			output: "Error: Another active Homebrew process is already in progress.",
			want:   TransientLock,
			cause:  "brew lock",
		},
		{
			name:   "local_loopback_refused_not_network",
			output: "dial tcp 127.0.0.1:8080: connect: connection refused",
			want:   TransientNone,
		},
		{
			name:   "local_unix_socket_refused_multiline_not_network",
			output: "Cannot connect to Docker daemon at unix:///var/run/docker.sock\nconnection refused",
			want:   TransientNone,
		},
		{
			name:   "remote_connection_refused_is_network",
			output: "curl: (7) Failed to connect to ghcr.io port 443: Connection refused",
			want:   TransientNetwork,
			cause:  "connection refused",
		},
		{
			name:   "dns_lookup_failure",
			output: "curl: (6) Could not resolve host: formulae.brew.sh",
			want:   TransientNetwork,
			cause:  "DNS lookup",
		},
		{
			name:   "http_503_transient",
			output: "HTTP/2 503 Service Unavailable",
			want:   TransientNetwork,
			cause:  "HTTP 503",
		},
		{
			name:     "timeout_flag",
			output:   "",
			timedOut: true,
			want:     TransientNetwork,
			cause:    "timed out",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyTransientError(tc.output, tc.timedOut)
			if got != tc.want {
				t.Errorf("ClassifyTransientError(%q, %v) = %v, want %v", tc.output, tc.timedOut, got, tc.want)
			}
			if tc.cause != "" {
				if gotCause := ConciseNetCause(tc.output, tc.timedOut, false); gotCause != tc.cause {
					t.Errorf("ConciseNetCause = %q, want %q", gotCause, tc.cause)
				}
			}
		})
	}
}
