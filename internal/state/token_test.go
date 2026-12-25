package state

import "testing"

func TestIsValidBrewToken(t *testing.T) {
	valid := []string{
		"ada-url",
		"python@3.13",
		"hmarzban/tap/macup",
		"supabase/tap/supabase",
		"node",
		"gcc+1",
		"pkg_name.2",
		"  ada-url  ",
	}
	for _, tok := range valid {
		if !IsValidBrewToken(tok) {
			t.Errorf("IsValidBrewToken(%q) = false, want true", tok)
		}
	}

	invalid := []string{
		"",
		"   ",
		"-flag",
		"--no-quarantine",
		"foo;rm",
		"../etc",
		"a/..b",
		"foo bar",
		"pkg\tname",
		".hidden",
		"/abs",
		"pkg$(id)",
		"pkg`id`",
		"foo\nbar",
	}
	for _, tok := range invalid {
		if IsValidBrewToken(tok) {
			t.Errorf("IsValidBrewToken(%q) = true, want false", tok)
		}
	}
}

func TestNormalizeISODate(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"2026-12-21T00:00:00Z", "2026-12-21"},
		{"2026-11-10T14:30:00-08:00", "2026-11-10"},
		{"2026-12-21T00:00:00.123456Z", "2026-12-21"},
		{"2026-12-21T00:00:00", "2026-12-21"},
		{"2026-12-08", "2026-12-08"},
		{"  2026-12-08  ", "2026-12-08"},
		{"", ""},
		{"   ", ""},
		{"not-a-date", "not-a-date"},
	}
	for _, tc := range cases {
		if got := NormalizeISODate(tc.in); got != tc.want {
			t.Errorf("NormalizeISODate(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
