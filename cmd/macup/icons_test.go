package main

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseFlagsIconsAndSubcommand(t *testing.T) {
	fl, err := parseFlags([]string{"icons", "preview", "--icons=nerd"})
	if err != nil {
		t.Fatalf("parseFlags failed: %v", err)
	}
	if fl.subcmd != "icons" || fl.icons != "nerd" || len(fl.subArgs) != 1 || fl.subArgs[0] != "preview" {
		t.Fatalf("unexpected flags: %+v", fl)
	}

	fl, err = parseFlags([]string{"--plain", "--icons", "nerd"})
	if err != nil {
		t.Fatalf("parseFlags failed: %v", err)
	}
	if !fl.plain || fl.icons != "nerd" {
		t.Fatalf("unexpected flags: %+v", fl)
	}

	if _, err := parseFlags([]string{"--icons", "emoji"}); err == nil {
		t.Fatal("expected error for invalid --icons value")
	}
	if _, err := parseFlags([]string{"--icons"}); err == nil {
		t.Fatal("expected error for missing --icons value")
	}
}

func TestVSCodeSettingsJSONCSafety(t *testing.T) {
	dir := t.TempDir()

	// 1. Strict JSON without terminal font -> seeds from editor.fontFamily + creates .macup.bak.
	p1 := filepath.Join(dir, "strict.json")
	if err := os.WriteFile(p1, []byte("{\n  \"editor.fontFamily\": \"JetBrains Mono\"\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	msg, err := addSymbolsFontToVSCodeSettings(p1)
	if err != nil {
		t.Fatalf("strict JSON update failed: %v", err)
	}
	if !strings.Contains(msg, "macup.bak") {
		t.Errorf("expected backup mention, got %q", msg)
	}
	if _, err := os.Stat(p1 + ".macup.bak"); err != nil {
		t.Errorf("expected .macup.bak file to exist: %v", err)
	}
	got1, _ := os.ReadFile(p1)
	if !strings.Contains(string(got1), "JetBrains Mono, 'Symbols Nerd Font Mono'") {
		t.Errorf("expected fallback appended to editor font, got:\n%s", string(got1))
	}

	// Idempotent second call.
	msg2, err := addSymbolsFontToVSCodeSettings(p1)
	if err != nil || !strings.Contains(msg2, "already includes") {
		t.Errorf("expected idempotent no-op, got msg=%q err=%v", msg2, err)
	}

	// 2. JSONC with // comments MUST NEVER be mutated!
	p2 := filepath.Join(dir, "jsonc.json")
	origJSONC := "{\n  // my custom comment\n  \"editor.fontSize\": 14,\n}\n"
	if err := os.WriteFile(p2, []byte(origJSONC), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := addSymbolsFontToVSCodeSettings(p2); err == nil {
		t.Fatal("expected JSONC file to be refused without mutation")
	}
	after, _ := os.ReadFile(p2)
	if string(after) != origJSONC {
		t.Fatalf("JSONC file was mutated!\nwant:\n%s\ngot:\n%s", origJSONC, string(after))
	}
}

func TestFontZipExtractAndTTFMagicValidation(t *testing.T) {
	makeZip := func(name string, payload []byte) []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, _ := zw.Create(name)
		_, _ = w.Write(payload)
		_ = zw.Close()
		return buf.Bytes()
	}

	// Valid TrueType magic bytes (\x00\x01\x00\x00) >= 1024 bytes.
	validTTF := append([]byte{0x00, 0x01, 0x00, 0x00}, bytes.Repeat([]byte{'A'}, 2048)...)
	if data, err := extractSymbolsMonoTTF(makeZip("SymbolsNerdFontMono-Regular.ttf", validTTF)); err != nil || len(data) != len(validTTF) {
		t.Fatalf("expected valid TTF acceptance, got len=%d err=%v", len(data), err)
	}

	// HTML error page disguised as TTF MUST be rejected.
	fakeHTML := append([]byte("<!DOCTYPE html><html>error</html>"), bytes.Repeat([]byte{' '}, 2048)...)
	if _, err := extractSymbolsMonoTTF(makeZip("SymbolsNerdFontMono-Regular.ttf", fakeHTML)); err == nil {
		t.Fatal("expected HTML payload to fail sfnt magic-byte validation")
	}

	// Truncated payload MUST be rejected.
	if _, err := extractSymbolsMonoTTF(makeZip("SymbolsNerdFontMono-Regular.ttf", []byte{0x00, 0x01, 0x00, 0x00})); err == nil {
		t.Fatal("expected tiny payload to fail minimum size validation")
	}

	// Zip-slip path MUST be skipped.
	if _, err := extractSymbolsMonoTTF(makeZip("../SymbolsNerdFontMono-Regular.ttf", validTTF)); err == nil {
		t.Fatal("expected zip-slip path to be rejected")
	}
}
