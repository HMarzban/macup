// Package plist parses Apple binary ("bplist00") and XML property lists
// in pure Go with zero external dependencies and strict bounds checks.
package plist

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"encoding/xml"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

const (
	maxDecodeDepth = 32
	maxObjectCount = 1_000_000
	maxCollection  = 100_000
	maxFileBytes   = 8 * 1024 * 1024
)

// KeyFilter decides whether a dictionary entry at nesting depth (0 = root dict)
// with the given key should be decoded. Returning false skips decoding its value.
type KeyFilter func(depth int, key string) bool

// IsKnownFormat reports whether data begins with a binary ("bplist00") or XML plist header.
func IsKnownFormat(data []byte) bool {
	if len(data) >= 8 && bytes.HasPrefix(data, []byte("bplist00")) {
		return true
	}
	trim := trimBOMAndSpace(data)
	return bytes.HasPrefix(trim, []byte("<?xml")) || bytes.HasPrefix(trim, []byte("<plist"))
}

// Parse parses an Apple binary ("bplist00") or XML plist into native Go values
// (map[string]any, []any, string, bool, int64, float64, nil).
func Parse(data []byte) (any, bool) {
	return ParseFiltered(data, nil)
}

// ParseFiltered parses a binary or XML plist while skipping dictionary subtrees
// rejected by allow. A nil allow decodes all keys.
func ParseFiltered(data []byte, allow KeyFilter) (any, bool) {
	if len(data) >= 40 && bytes.HasPrefix(data, []byte("bplist00")) {
		return parseBinaryPlist(data, allow)
	}
	trim := trimBOMAndSpace(data)
	if bytes.HasPrefix(trim, []byte("<?xml")) || bytes.HasPrefix(trim, []byte("<plist")) {
		return parseXMLPlist(trim, allow)
	}
	return nil, false
}

// ParseDict parses a plist whose root object is a dictionary.
// When topKeys are provided, only those depth-0 keys are decoded.
func ParseDict(data []byte, topKeys ...string) (map[string]any, bool) {
	var filter KeyFilter
	if len(topKeys) > 0 {
		wanted := make(map[string]struct{}, len(topKeys))
		for _, k := range topKeys {
			wanted[k] = struct{}{}
		}
		filter = func(depth int, key string) bool {
			if depth != 0 {
				return true
			}
			_, ok := wanted[key]
			return ok
		}
	}
	root, ok := ParseFiltered(data, filter)
	if !ok {
		return nil, false
	}
	m, isMap := root.(map[string]any)
	if !isMap {
		return nil, false
	}
	return m, true
}

// ParseFile reads a plist file (capped at 8 MiB) and parses its root dictionary.
// When topKeys are provided, only those depth-0 keys are decoded.
func ParseFile(path string, topKeys ...string) (map[string]any, bool) {
	data, err := readFileCapped(path, maxFileBytes)
	if err != nil || len(data) == 0 {
		return nil, false
	}
	return ParseDict(data, topKeys...)
}

// ParseFileWithFallback parses binary ("bplist00") and XML plists in pure Go
// with zero subprocesses. Only when the file is not in a known binary/XML
// format (e.g., legacy OpenStep ASCII plist) does it fall back to a single
// `plutil -convert json -o - <path>` invocation.
func ParseFileWithFallback(ctx context.Context, path string, topKeys ...string) (map[string]any, bool) {
	data, err := readFileCapped(path, maxFileBytes)
	if err != nil || len(data) == 0 {
		return nil, false
	}
	if IsKnownFormat(data) {
		return ParseDict(data, topKeys...)
	}
	return parseViaPlutil(ctx, data, topKeys...)
}

func parseViaPlutil(ctx context.Context, data []byte, topKeys ...string) (map[string]any, bool) {
	if len(data) == 0 {
		return nil, false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tctx, "/usr/bin/plutil", "-convert", "json", "-o", "-", "--", "-")
	cmd.Stdin = bytes.NewReader(data)
	var outBuf bytes.Buffer
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false
	}
	if err := cmd.Start(); err != nil {
		return nil, false
	}
	const maxPlutilOut = 16 * 1024 * 1024
	_, _ = io.Copy(&outBuf, io.LimitReader(stdout, maxPlutilOut+1))
	if err := cmd.Wait(); err != nil || outBuf.Len() == 0 || outBuf.Len() > maxPlutilOut {
		return nil, false
	}
	var raw map[string]any
	if err := json.Unmarshal(outBuf.Bytes(), &raw); err != nil {
		return nil, false
	}
	if len(topKeys) == 0 {
		return raw, true
	}
	filtered := make(map[string]any, len(topKeys))
	for _, k := range topKeys {
		if v, exists := raw[k]; exists {
			filtered[k] = v
		}
	}
	return filtered, true
}

// String returns the trimmed string value for key, or "".
func String(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

// Bool returns the bool value for key.
func Bool(m map[string]any, key string) (bool, bool) {
	if m == nil {
		return false, false
	}
	v, ok := m[key].(bool)
	return v, ok
}

// Int64 returns the integer value for key.
func Int64(m map[string]any, key string) (int64, bool) {
	if m == nil {
		return 0, false
	}
	switch v := m[key].(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case float64:
		return int64(v), true
	default:
		return 0, false
	}
}

// Float64 returns the floating-point value for key.
func Float64(m map[string]any, key string) (float64, bool) {
	if m == nil {
		return 0, false
	}
	switch v := m[key].(type) {
	case float64:
		return v, true
	case int64:
		return float64(v), true
	default:
		return 0, false
	}
}

func trimBOMAndSpace(data []byte) []byte {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	return bytes.TrimSpace(data)
}

func readFileCapped(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, io.ErrUnexpectedEOF
	}
	if st.Size() > maxBytes {
		return nil, io.ErrShortBuffer
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, io.ErrShortBuffer
	}
	return data, nil
}

func parseBinaryPlist(data []byte, allow KeyFilter) (any, bool) {
	n := uint64(len(data))
	if n < 40 {
		return nil, false
	}
	trailer := data[n-32:]
	offsetIntSize := int(trailer[6])
	objectRefSize := int(trailer[7])
	numObjects := binary.BigEndian.Uint64(trailer[8:16])
	topObject := binary.BigEndian.Uint64(trailer[16:24])
	offsetTableOff := binary.BigEndian.Uint64(trailer[24:32])

	if offsetIntSize < 1 || offsetIntSize > 8 || objectRefSize < 1 || objectRefSize > 8 {
		return nil, false
	}
	if numObjects == 0 || numObjects > maxObjectCount || topObject >= numObjects {
		return nil, false
	}
	if offsetTableOff < 8 || offsetTableOff >= n-32 {
		return nil, false
	}
	availTable := (n - 32) - offsetTableOff
	if numObjects > availTable/uint64(offsetIntSize) {
		return nil, false
	}

	readUint := func(pos uint64, sz int) (uint64, bool) {
		if sz < 1 || sz > 8 || pos > n || uint64(sz) > n-pos {
			return 0, false
		}
		var v uint64
		for i := 0; i < sz; i++ {
			v = (v << 8) | uint64(data[pos+uint64(i)])
		}
		return v, true
	}

	objOffset := func(idx uint64) (uint64, bool) {
		if idx >= numObjects {
			return 0, false
		}
		return readUint(offsetTableOff+idx*uint64(offsetIntSize), offsetIntSize)
	}

	readLength := func(marker byte, pos uint64) (uint64, uint64, bool) {
		low := uint64(marker & 0x0F)
		if low != 0x0F {
			return low, pos, true
		}
		if pos >= offsetTableOff {
			return 0, pos, false
		}
		intMarker := data[pos]
		if intMarker&0xF0 != 0x10 {
			return 0, pos, false
		}
		exp := intMarker & 0x0F
		if exp > 3 { // > 8 bytes
			return 0, pos, false
		}
		byteCount := 1 << exp
		v, ok := readUint(pos+1, byteCount)
		return v, pos + 1 + uint64(byteCount), ok
	}

	refSize := uint64(objectRefSize)
	const maxDecodedNodes = 100_000
	const maxDecodedBytes = 16 * 1024 * 1024
	decodedNodes := 0
	var decodedBytes uint64
	active := make(map[uint64]bool)

	var decode func(idx uint64, depth int) (any, bool)
	decode = func(idx uint64, depth int) (any, bool) {
		if depth > maxDecodeDepth || active[idx] {
			return nil, false
		}
		decodedNodes++
		if decodedNodes > maxDecodedNodes {
			return nil, false
		}
		off, ok := objOffset(idx)
		if !ok || off < 8 || off >= offsetTableOff {
			return nil, false
		}
		active[idx] = true
		defer delete(active, idx)
		marker := data[off]
		objType := marker & 0xF0
		pos := off + 1

		switch objType {
		case 0x00:
			switch marker {
			case 0x08:
				return false, true
			case 0x09:
				return true, true
			default:
				return nil, true
			}
		case 0x10: // Integer
			exp := marker & 0x0F
			if exp > 3 { // 16-byte int (0x14): skip gracefully
				return nil, true
			}
			sz := 1 << exp
			v, ok := readUint(pos, sz)
			return int64(v), ok
		case 0x20: // Real
			exp := marker & 0x0F
			if exp == 2 { // 4 bytes
				v, ok := readUint(pos, 4)
				return float64(math.Float32frombits(uint32(v))), ok
			}
			if exp == 3 { // 8 bytes
				v, ok := readUint(pos, 8)
				return math.Float64frombits(v), ok
			}
			return nil, true
		case 0x50, 0x70: // ASCII (0x50) or UTF-8 (0x70) string
			cnt, start, ok := readLength(marker, pos)
			if !ok || start > offsetTableOff || cnt > offsetTableOff-start || cnt > maxDecodedBytes-decodedBytes {
				return "", false
			}
			decodedBytes += cnt
			return string(data[start : start+cnt]), true
		case 0x60: // UTF-16BE string
			cnt, start, ok := readLength(marker, pos)
			if !ok || start > offsetTableOff || cnt > (offsetTableOff-start)/2 || cnt*2 > maxDecodedBytes-decodedBytes {
				return "", false
			}
			decodedBytes += cnt * 2
			u16 := make([]uint16, cnt)
			for i := uint64(0); i < cnt; i++ {
				u16[i] = binary.BigEndian.Uint16(data[start+i*2 : start+i*2+2])
			}
			return string(utf16.Decode(u16)), true
		case 0xA0, 0xC0: // Array (0xA0) / Set (0xC0)
			cnt, start, ok := readLength(marker, pos)
			if !ok || cnt > maxCollection || start > offsetTableOff || cnt > (offsetTableOff-start)/refSize {
				return nil, false
			}
			arr := make([]any, 0, min(cnt, 64))
			for i := uint64(0); i < cnt; i++ {
				ref, ok := readUint(start+i*refSize, objectRefSize)
				if !ok {
					return nil, false
				}
				val, ok := decode(ref, depth+1)
				if !ok {
					return nil, false
				}
				arr = append(arr, val)
			}
			return arr, true
		case 0xD0: // Dict
			cnt, start, ok := readLength(marker, pos)
			if !ok || cnt > maxCollection || start > offsetTableOff || cnt > (offsetTableOff-start)/(2*refSize) {
				return nil, false
			}
			m := make(map[string]any, min(cnt, 64))
			valStart := start + cnt*refSize
			for i := uint64(0); i < cnt; i++ {
				kRef, ok1 := readUint(start+i*refSize, objectRefSize)
				vRef, ok2 := readUint(valStart+i*refSize, objectRefSize)
				if !ok1 || !ok2 {
					return nil, false
				}
				kVal, okK := decode(kRef, depth+1)
				if !okK {
					return nil, false
				}
				ks, isStr := kVal.(string)
				if !isStr {
					continue
				}
				if allow != nil && !allow(depth, ks) {
					continue
				}
				vVal, okV := decode(vRef, depth+1)
				if !okV {
					return nil, false
				}
				m[ks] = vVal
			}
			return m, true
		default:
			// Date (0x30), Data (0x40), UID (0x80) -> skip payload without copying large blobs.
			return nil, true
		}
	}

	return decode(topObject, 0)
}

func parseXMLPlist(data []byte, allow KeyFilter) (any, bool) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	const maxXMLNodes = 100_000
	nodes := 0
	seenPlist := false
	var parseElem func(start xml.StartElement, depth int) (any, bool)
	parseElem = func(start xml.StartElement, depth int) (any, bool) {
		if depth > maxDecodeDepth {
			return nil, false
		}
		nodes++
		if nodes > maxXMLNodes {
			return nil, false
		}
		switch start.Name.Local {
		case "plist":
			if seenPlist || depth != 0 {
				return nil, false
			}
			seenPlist = true
			for {
				tok, err := dec.Token()
				if err != nil {
					return nil, false
				}
				if se, ok := tok.(xml.StartElement); ok {
					return parseElem(se, depth)
				}
			}
		case "true":
			if err := dec.Skip(); err != nil {
				return nil, false
			}
			return true, true
		case "false":
			if err := dec.Skip(); err != nil {
				return nil, false
			}
			return false, true
		case "string":
			var s string
			if err := dec.DecodeElement(&s, &start); err != nil {
				return "", false
			}
			return s, true
		case "integer":
			var s string
			if err := dec.DecodeElement(&s, &start); err != nil {
				return int64(0), false
			}
			v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
			if err != nil {
				return int64(0), false
			}
			return v, true
		case "real":
			var s string
			if err := dec.DecodeElement(&s, &start); err != nil {
				return 0.0, false
			}
			v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
			if err != nil {
				return 0.0, false
			}
			return v, true
		case "array":
			var arr []any
			for {
				tok, err := dec.Token()
				if err != nil {
					return nil, false
				}
				switch t := tok.(type) {
				case xml.StartElement:
					if len(arr) >= maxCollection {
						return nil, false
					}
					v, ok := parseElem(t, depth+1)
					if !ok {
						return nil, false
					}
					arr = append(arr, v)
				case xml.EndElement:
					if t.Name.Local == "array" {
						return arr, true
					}
				}
			}
		case "dict":
			m := make(map[string]any)
			curKey := ""
			hasKey := false
			entries := 0
			for {
				tok, err := dec.Token()
				if err != nil {
					return nil, false
				}
				switch t := tok.(type) {
				case xml.StartElement:
					if t.Name.Local == "key" {
						var k string
						if err := dec.DecodeElement(&k, &t); err != nil {
							return nil, false
						}
						curKey = strings.TrimSpace(k)
						hasKey = true
					} else {
						entries++
						if entries > maxCollection {
							return nil, false
						}
						if hasKey && allow != nil && !allow(depth, curKey) {
							if err := dec.Skip(); err != nil {
								return nil, false
							}
							curKey = ""
							hasKey = false
							continue
						}
						v, ok := parseElem(t, depth+1)
						if !ok {
							return nil, false
						}
						if hasKey && curKey != "" {
							m[curKey] = v
						}
						curKey = ""
						hasKey = false
					}
				case xml.EndElement:
					if t.Name.Local == "dict" {
						return m, true
					}
				}
			}
		default:
			if err := dec.Skip(); err != nil {
				return nil, false
			}
			return nil, true
		}
	}

	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, false
		}
		if se, ok := tok.(xml.StartElement); ok {
			return parseElem(se, 0)
		}
	}
}
