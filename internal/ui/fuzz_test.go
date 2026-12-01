package ui

import (
	"strings"
	"testing"
)

func FuzzSanitizeText(f *testing.F) {
	f.Add("normal package name 1.2.3")
	f.Add("\x1b[31mred\x1b[0m text")
	f.Add("\x1b]8;;https://evil.example\x07click\x1b]8;;\x07")
	f.Add("arrow → bullet • smart “quotes” \uE0B0")
	f.Add("\x00\x07\x1b\x7f\u009b31mCSI")

	f.Fuzz(func(t *testing.T, s string) {
		out := SanitizeText(s, false)
		if strings.IndexByte(out, 0x1b) >= 0 {
			t.Fatalf("SanitizeText(ascii=false) retained ESC byte in %q", out)
		}

		plain := SanitizeText(s, true)
		for i := 0; i < len(plain); i++ {
			b := plain[i]
			if b < 0x20 || b > 0x7e {
				t.Fatalf("SanitizeText(ascii=true) emitted non-7-bit-printable byte 0x%02x in %q", b, plain)
			}
		}
	})
}
