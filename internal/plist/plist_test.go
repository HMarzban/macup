package plist

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"unicode/utf16"
)

func TestParseXMLPlistAllTypesAndFilter(t *testing.T) {
	xmlData := append([]byte{0xEF, 0xBB, 0xBF}, []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleIdentifier</key>
	<string>com.example.demo</string>
	<key>CFBundleShortVersionString</key>
	<string>2.4.1</string>
	<key>ThrottleInterval</key>
	<integer>120</integer>
	<key>NegativeInt</key>
	<integer>-42</integer>
	<key>Opacity</key>
	<real>0.75</real>
	<key>LowPriorityIO</key>
	<true/>
	<key>RunAtLoad</key>
	<false/>
	<key>ProgramArguments</key>
	<array>
		<string>/opt/homebrew/bin/macup</string>
		<string>daemon</string>
	</array>
	<key>IgnoredBlob</key>
	<data>AQIDBA==</data>
	<key>Nested</key>
	<dict>
		<key>Keep</key>
		<string>yes</string>
		<key>Drop</key>
		<string>no</string>
	</dict>
</dict>
</plist>`)...)

	if !IsKnownFormat(xmlData) {
		t.Fatalf("expected IsKnownFormat=true for BOM XML plist")
	}

	root, ok := Parse(xmlData)
	if !ok {
		t.Fatalf("Parse(xml) failed")
	}
	m, ok := root.(map[string]any)
	if !ok {
		t.Fatalf("expected root map, got %T", root)
	}
	if got := String(m, "CFBundleIdentifier"); got != "com.example.demo" {
		t.Errorf("CFBundleIdentifier = %q", got)
	}
	if v, ok := Int64(m, "ThrottleInterval"); !ok || v != 120 {
		t.Errorf("ThrottleInterval = (%d, %v), want (120, true)", v, ok)
	}
	if v, ok := Int64(m, "NegativeInt"); !ok || v != -42 {
		t.Errorf("NegativeInt = (%d, %v), want (-42, true)", v, ok)
	}
	if v, ok := Float64(m, "Opacity"); !ok || math.Abs(v-0.75) > 1e-9 {
		t.Errorf("Opacity = (%v, %v), want (0.75, true)", v, ok)
	}
	if v, ok := Bool(m, "LowPriorityIO"); !ok || !v {
		t.Errorf("LowPriorityIO = (%v, %v), want (true, true)", v, ok)
	}
	if v, ok := Bool(m, "RunAtLoad"); !ok || v {
		t.Errorf("RunAtLoad = (%v, %v), want (false, true)", v, ok)
	}
	args, ok := m["ProgramArguments"].([]any)
	if !ok || len(args) != 2 || args[0] != "/opt/homebrew/bin/macup" || args[1] != "daemon" {
		t.Errorf("ProgramArguments = %#v", m["ProgramArguments"])
	}

	// ParseDict with top-key filtering.
	subset, ok := ParseDict(xmlData, "CFBundleIdentifier", "ThrottleInterval")
	if !ok {
		t.Fatalf("ParseDict failed")
	}
	if len(subset) != 2 {
		t.Fatalf("expected exactly 2 keys, got %d: %#v", len(subset), subset)
	}
	if String(subset, "CFBundleIdentifier") != "com.example.demo" {
		t.Errorf("unexpected subset identifier: %#v", subset)
	}

	// ParseFiltered with depth-aware filter.
	filteredAny, ok := ParseFiltered(xmlData, func(depth int, key string) bool {
		if depth == 0 {
			return key == "Nested"
		}
		if depth == 1 {
			return key == "Keep"
		}
		return false
	})
	if !ok {
		t.Fatalf("ParseFiltered failed")
	}
	fm := filteredAny.(map[string]any)
	if len(fm) != 1 {
		t.Fatalf("expected 1 top key, got %#v", fm)
	}
	nested := fm["Nested"].(map[string]any)
	if len(nested) != 1 || nested["Keep"] != "yes" {
		t.Fatalf("unexpected filtered nested dict: %#v", nested)
	}
}

// buildSyntheticBPlist builds a valid bplist00 containing ASCII, UTF-16BE,
// UTF-8 (0x70), int, float64, bool, array, and nested dict objects.
func buildSyntheticBPlist() []byte {
	var objs [][]byte
	add := func(b []byte) byte {
		idx := byte(len(objs))
		objs = append(objs, b)
		return idx
	}
	ascii := func(s string) []byte {
		if len(s) < 15 {
			return append([]byte{0x50 | byte(len(s))}, []byte(s)...)
		}
		b := []byte{0x5F, 0x10, byte(len(s))}
		return append(b, []byte(s)...)
	}
	utf8Str := func(s string) []byte {
		if len(s) < 15 {
			return append([]byte{0x70 | byte(len(s))}, []byte(s)...)
		}
		b := []byte{0x7F, 0x10, byte(len(s))}
		return append(b, []byte(s)...)
	}
	utf16Str := func(s string) []byte {
		u := utf16.Encode([]rune(s))
		b := []byte{0x60 | byte(len(u))}
		for _, c := range u {
			b = append(b, byte(c>>8), byte(c))
		}
		return b
	}

	// Reserve index 0 for root dict (filled at end).
	objs = append(objs, nil)

	kBundle := add(ascii("CFBundleIdentifier"))
	vBundle := add(ascii("com.test.bplist"))

	kUTF8 := add(ascii("UTF8Name"))
	vUTF8 := add(utf8Str("café-🚀"))

	kUTF16 := add(ascii("UTF16Name"))
	vUTF16 := add(utf16Str("日本語"))

	kInt := add(ascii("Count"))
	vInt := add([]byte{0x11, 0x01, 0xF4}) // 500

	kFloat := add(ascii("Red Component"))
	var fb [9]byte
	fb[0] = 0x23
	binary.BigEndian.PutUint64(fb[1:], math.Float64bits(0.25))
	vFloat := add(fb[:])

	kBool := add(ascii("Enabled"))
	vBool := add([]byte{0x09})

	kArr := add(ascii("Items"))
	vArrItem := add(ascii("alpha"))
	vArr := add([]byte{0xA1, vArrItem})

	// Root dict with 7 entries.
	root := []byte{
		0xD7,
		kBundle, kUTF8, kUTF16, kInt, kFloat, kBool, kArr,
		vBundle, vUTF8, vUTF16, vInt, vFloat, vBool, vArr,
	}
	objs[0] = root

	var buf bytes.Buffer
	buf.WriteString("bplist00")
	offsets := make([]uint16, len(objs))
	for i, o := range objs {
		offsets[i] = uint16(buf.Len())
		buf.Write(o)
	}
	offTableStart := uint64(buf.Len())
	for _, off := range offsets {
		_ = binary.Write(&buf, binary.BigEndian, off)
	}
	var trailer [32]byte
	trailer[6] = 2 // offsetIntSize = 2 bytes
	trailer[7] = 1 // objectRefSize = 1 byte
	binary.BigEndian.PutUint64(trailer[8:16], uint64(len(objs)))
	binary.BigEndian.PutUint64(trailer[16:24], 0) // topObject = 0
	binary.BigEndian.PutUint64(trailer[24:32], offTableStart)
	buf.Write(trailer[:])
	return buf.Bytes()
}

func TestParseBinaryPlistSyntheticAndUTF8(t *testing.T) {
	data := buildSyntheticBPlist()
	if !IsKnownFormat(data) {
		t.Fatalf("expected IsKnownFormat=true for bplist00")
	}

	m, ok := ParseDict(data)
	if !ok {
		t.Fatalf("ParseDict(bplist00) failed")
	}
	if String(m, "CFBundleIdentifier") != "com.test.bplist" {
		t.Errorf("CFBundleIdentifier = %q", String(m, "CFBundleIdentifier"))
	}
	if String(m, "UTF8Name") != "café-🚀" {
		t.Errorf("UTF8Name = %q, want café-🚀", String(m, "UTF8Name"))
	}
	if String(m, "UTF16Name") != "日本語" {
		t.Errorf("UTF16Name = %q, want 日本語", String(m, "UTF16Name"))
	}
	if v, ok := Int64(m, "Count"); !ok || v != 500 {
		t.Errorf("Count = (%d, %v), want (500, true)", v, ok)
	}
	if v, ok := Float64(m, "Red Component"); !ok || math.Abs(v-0.25) > 1e-9 {
		t.Errorf("Red Component = (%v, %v), want (0.25, true)", v, ok)
	}
	if v, ok := Bool(m, "Enabled"); !ok || !v {
		t.Errorf("Enabled = (%v, %v), want (true, true)", v, ok)
	}
	items, ok := m["Items"].([]any)
	if !ok || len(items) != 1 || items[0] != "alpha" {
		t.Errorf("Items = %#v", m["Items"])
	}

	// Top-key filter skips unselected keys cleanly.
	sub, ok := ParseDict(data, "CFBundleIdentifier", "UTF8Name")
	if !ok || len(sub) != 2 || String(sub, "UTF8Name") != "café-🚀" {
		t.Fatalf("ParseDict filtered = %#v ok=%v", sub, ok)
	}
}

func TestParseRealAppleBinaryPlistViaPlutil(t *testing.T) {
	plutilPath, err := exec.LookPath("plutil")
	if err != nil {
		t.Skip("plutil not available")
	}
	dir := t.TempDir()
	xmlPath := filepath.Join(dir, "Info.plist")
	binPath := filepath.Join(dir, "Info.bin.plist")
	xmlSrc := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleIdentifier</key>
	<string>com.example.realbin</string>
	<key>CFBundleShortVersionString</key>
	<string>3.14.2</string>
	<key>CFBundleVersion</key>
	<string>3142</string>
	<key>SUFeedURL</key>
	<string>https://example.com/appcast.xml</string>
	<key>LSMinimumSystemVersion</key>
	<string>14.0</string>
	<key>CFBundleExecutable</key>
	<string>RealBinApp</string>
	<key>BuildNumber</key>
	<integer>9001</integer>
	<key>Background Color</key>
	<dict>
		<key>Red Component</key>
		<real>0.1490196</real>
		<key>Green Component</key>
		<real>0.1647059</real>
		<key>Blue Component</key>
		<real>0.2</real>
	</dict>
</dict>
</plist>`
	if err := os.WriteFile(xmlPath, []byte(xmlSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(plutilPath, "-convert", "binary1", "-o", binPath, xmlPath).CombinedOutput(); err != nil {
		t.Fatalf("plutil failed: %v (%s)", err, out)
	}

	m, ok := ParseFile(binPath,
		"CFBundleIdentifier",
		"CFBundleShortVersionString",
		"CFBundleVersion",
		"SUFeedURL",
		"LSMinimumSystemVersion",
		"CFBundleExecutable",
		"BuildNumber",
	)
	if !ok {
		t.Fatalf("ParseFile on real Apple binary1 plist failed")
	}
	if String(m, "CFBundleIdentifier") != "com.example.realbin" ||
		String(m, "CFBundleShortVersionString") != "3.14.2" ||
		String(m, "SUFeedURL") != "https://example.com/appcast.xml" ||
		String(m, "LSMinimumSystemVersion") != "14.0" ||
		String(m, "CFBundleExecutable") != "RealBinApp" {
		t.Fatalf("unexpected parsed binary1 dict: %#v", m)
	}
	if v, ok := Int64(m, "BuildNumber"); !ok || v != 9001 {
		t.Errorf("BuildNumber = (%d, %v), want (9001, true)", v, ok)
	}
	if _, leaked := m["Background Color"]; leaked {
		t.Errorf("expected filtered-out key Background Color to be absent")
	}

	// Full unfiltered parse reads nested Background Color floats too.
	full, ok := ParseFile(binPath)
	if !ok {
		t.Fatalf("full ParseFile failed")
	}
	bg, ok := full["Background Color"].(map[string]any)
	if !ok {
		t.Fatalf("missing Background Color dict: %#v", full)
	}
	if r, ok := Float64(bg, "Red Component"); !ok || math.Abs(r-0.1490196) > 1e-5 {
		t.Errorf("Red Component = (%v, %v)", r, ok)
	}
}

func TestParseMalformedPlistsNeverPanic(t *testing.T) {
	cases := [][]byte{
		nil,
		{},
		[]byte("not a plist"),
		[]byte("bplist00"),
		append([]byte("bplist00"), make([]byte, 32)...), // zero objects
		[]byte("<?xml version=\"1.0\"?><plist><dict><key>A</key><string>unclosed"),
		[]byte("{ OpenStepKey = \"value\"; }"),
	}
	for i, tc := range cases {
		if v, ok := Parse(tc); ok {
			t.Errorf("case %d unexpectedly succeeded: %#v", i, v)
		}
	}

	// Cyclic bplist00 (object 0 is an array referencing object 0) must terminate safely.
	var cyc bytes.Buffer
	cyc.WriteString("bplist00")
	cyc.Write([]byte{0xA1, 0x00}) // obj 0: array[1] -> obj 0
	offStart := uint64(cyc.Len())
	cyc.WriteByte(8) // offset of obj 0
	var tr [32]byte
	tr[6] = 1
	tr[7] = 1
	binary.BigEndian.PutUint64(tr[8:16], 1)
	binary.BigEndian.PutUint64(tr[16:24], 0)
	binary.BigEndian.PutUint64(tr[24:32], offStart)
	cyc.Write(tr[:])
	if _, ok := Parse(cyc.Bytes()); ok {
		t.Fatalf("expected cyclic bplist00 to fail depth guard")
	}
}

func TestParseFileWithFallbackOpenStep(t *testing.T) {
	if _, err := exec.LookPath("plutil"); err != nil {
		t.Skip("plutil not available")
	}
	p := filepath.Join(t.TempDir(), "openstep.plist")
	content := `{ CFBundleIdentifier = "com.example.openstep"; CFBundleShortVersionString = "1.2.3"; Extra = "drop"; }`
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := ParseFile(p); ok {
		t.Fatalf("pure-Go ParseFile should reject OpenStep ASCII format")
	}
	m, ok := ParseFileWithFallback(context.Background(), p, "CFBundleIdentifier", "CFBundleShortVersionString")
	if !ok {
		t.Fatalf("ParseFileWithFallback failed on valid OpenStep plist")
	}
	if len(m) != 2 || String(m, "CFBundleIdentifier") != "com.example.openstep" || String(m, "CFBundleShortVersionString") != "1.2.3" {
		t.Fatalf("unexpected OpenStep fallback result: %#v", m)
	}
}

