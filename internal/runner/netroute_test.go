package runner

import (
	"context"
	"strings"
	"testing"
)

type stubNetRunner struct {
	calls   []string
	handler func(ctx context.Context, spec CmdSpec) Result
}

func (s *stubNetRunner) Run(ctx context.Context, spec CmdSpec) Result {
	s.calls = append(s.calls, spec.Name+" "+strings.Join(spec.Args, " "))
	if s.handler != nil {
		return s.handler(ctx, spec)
	}
	return Result{}
}

func (s *stubNetRunner) LookPath(file string) (string, error) { return "/usr/sbin/" + file, nil }
func (s *stubNetRunner) BaseEnv() []string                    { return nil }

func TestParseScutilNWI(t *testing.T) {
	cases := []struct {
		name, out string
		want      bool
	}{
		{
			name: "wifi ipv4 reachable with dns",
			out: `Network information

IPv4 network interface information
     en0 : flags      : 0x5 (IPv4,DNS)
           address    : 192.168.1.206
           reach      : 0x00000002 (Reachable)

   REACH : flags 0x00000002 (Reachable)

IPv6 network interface information
   No IPv6 states found
   REACH : flags 0x00000000 (Not Reachable)
`,
			want: true,
		},
		{
			name: "ipv6-only reachable with dns",
			out: `Network information

IPv4 network interface information
   No IPv4 states found
   REACH : flags 0x00000000 (Not Reachable)

IPv6 network interface information
     en0 : flags      : 0x6 (IPv6,DNS)
           address    : 2001:db8::42
           reach      : 0x00000002 (Reachable)

   REACH : flags 0x00000002 (Reachable)
`,
			want: true,
		},
		{
			name: "personal hotspot transient connection",
			out: `IPv4 network interface information
     en0 : flags      : 0x5 (IPv4,DNS)
           address    : 172.20.10.4
           reach      : 0x00000003 (Reachable,Transient Connection)

   REACH : flags 0x00000003 (Reachable,Transient Connection)
`,
			want: true,
		},
		{
			name: "vpn utun directly reachable address",
			out: `IPv4 network interface information
   utun4 : flags      : 0x5 (IPv4,DNS)
           address    : 10.8.0.2
           reach      : 0x00020002 (Reachable,Directly Reachable Address)

   REACH : flags 0x00020002 (Reachable,Directly Reachable Address)
`,
			want: true,
		},
		{
			name: "dns-only flag prefix",
			out:  "en0 : flags : 0x4 (DNS)\n reach : 0x2 (Reachable)\n",
			want: true,
		},
		{
			name: "intervention required captive portal",
			out: `IPv4 network interface information
     en0 : flags      : 0x5 (IPv4,DNS)
           address    : 10.0.0.15
           reach      : 0x00000012 (Reachable,Intervention Required)

   REACH : flags 0x00000012 (Reachable,Intervention Required)
`,
			want: false,
		},
		{
			name: "no dns mid-join",
			out: `IPv4 network interface information
     en0 : flags      : 0x1 (IPv4)
           address    : 169.254.12.34
           reach      : 0x00000002 (Reachable)

   REACH : flags 0x00000002 (Reachable)
`,
			want: false,
		},
		{"no network configuration", "No network configuration\n", false},
		{"not reachable", "IPv4 network interface information\n   No IPv4 states found\n   REACH : flags 0x00000000 (Not Reachable)\n", false},
		{"empty output", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ParseScutilNWI(tc.out); got != tc.want {
				t.Errorf("ParseScutilNWI() = %v, want %v\noutput:\n%s", got, tc.want, tc.out)
			}
		})
	}
}

func TestCheckNetworkRoute(t *testing.T) {
	t.Run("nil runner fails open", func(t *testing.T) {
		if on, detail := CheckNetworkRoute(context.Background(), nil); !on || detail != "online" {
			t.Fatalf("got (%v, %q), want (true, \"online\")", on, detail)
		}
	})

	t.Run("cancelled context returns cancelled without running scutil", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		sr := &stubNetRunner{}
		if on, detail := CheckNetworkRoute(ctx, sr); on || detail != "cancelled" || len(sr.calls) != 0 {
			t.Fatalf("got (%v, %q, calls=%v), want (false, \"cancelled\", 0)", on, detail, sr.calls)
		}
	})

	t.Run("context cancelled during nwi probe returns cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		sr := &stubNetRunner{handler: func(context.Context, CmdSpec) Result { cancel(); return Result{ExitCode: 1} }}
		if on, detail := CheckNetworkRoute(ctx, sr); on || detail != "cancelled" || len(sr.calls) != 1 {
			t.Fatalf("got (%v, %q, calls=%v), want (false, \"cancelled\", 1)", on, detail, sr.calls)
		}
	})

	for _, tc := range []struct {
		name       string
		nwiOut     string
		reachOut   string
		wantOnline bool
		wantDetail string
		wantCalls  int
	}{
		{
			name:       "hotspot route online via scutil --nwi",
			nwiOut:     "en0 : flags : 0x5 (IPv4,DNS)\n reach : 0x3 (Reachable,Transient Connection)\n",
			wantOnline: true, wantDetail: "online", wantCalls: 1,
		},
		{
			name:       "offline route via scutil --nwi",
			nwiOut:     "No network configuration\n",
			wantOnline: false, wantDetail: "no active network route", wantCalls: 1,
		},
		{
			name:       "legacy scutil -r 1.1.1.1 Not Reachable fallback",
			reachOut:   "Not Reachable\n",
			wantOnline: false, wantDetail: "network unreachable", wantCalls: 2,
		},
		{
			name:       "empty stub runner fails open",
			wantOnline: true, wantDetail: "online", wantCalls: 2,
		},
		{
			name:       "unrelated mock output fails open",
			nwiOut:     "rack (3.1.7 < 3.1.8)\n",
			reachOut:   "rack (3.1.7 < 3.1.8)\n",
			wantOnline: true, wantDetail: "online", wantCalls: 2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sr := &stubNetRunner{handler: func(_ context.Context, spec CmdSpec) Result {
				if len(spec.Args) == 1 && spec.Args[0] == "--nwi" {
					return Result{Output: tc.nwiOut}
				}
				return Result{Output: tc.reachOut}
			}}
			on, detail := CheckNetworkRoute(context.Background(), sr)
			if on != tc.wantOnline || detail != tc.wantDetail || len(sr.calls) != tc.wantCalls {
				t.Fatalf("got (%v, %q, calls=%d), want (%v, %q, %d)", on, detail, len(sr.calls), tc.wantOnline, tc.wantDetail, tc.wantCalls)
			}
		})
	}
}
