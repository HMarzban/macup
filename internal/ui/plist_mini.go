package ui

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
)

// parseMiniPlist parses Apple binary plists ("bplist00") and XML plists into
// native Go values (map[string]any, []any, string, bool, int64) with zero
// external dependencies and strict bounds checks so malformed files never panic.
func parseMiniPlist(data []byte) (any, bool) {
	if len(data) >= 40 && bytes.HasPrefix(data, []byte("bplist00")) {
		return parseBinaryPlist(data)
	}
	trim := bytes.TrimSpace(data)
	if bytes.HasPrefix(trim, []byte("<?xml")) || bytes.HasPrefix(trim, []byte("<plist")) {
		return parseXMLPlist(trim)
	}
	return nil, false
}

func parseBinaryPlist(data []byte) (any, bool) {
	n := len(data)
	trailer := data[n-32:]
	offsetIntSize := int(trailer[6])
	objectRefSize := int(trailer[7])
	numObjects := binary.BigEndian.Uint64(trailer[8:16])
	topObject := binary.BigEndian.Uint64(trailer[16:24])
	offsetTableOff := binary.BigEndian.Uint64(trailer[24:32])

	if offsetIntSize < 1 || offsetIntSize > 8 || objectRefSize < 1 || objectRefSize > 8 {
		return nil, false
	}
	if numObjects == 0 || numObjects > 1_000_000 || topObject >= numObjects {
		return nil, false
	}
	tableBytes := numObjects * uint64(offsetIntSize)
	if offsetTableOff >= uint64(n-32) || tableBytes > uint64(n-32)-offsetTableOff {
		return nil, false
	}

	readUint := func(pos uint64, sz int) (uint64, bool) {
		if pos+uint64(sz) > uint64(n) {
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
		if pos >= uint64(n) {
			return 0, pos, false
		}
		intMarker := data[pos]
		if intMarker&0xF0 != 0x10 {
			return 0, pos, false
		}
		byteCount := 1 << (intMarker & 0x0F)
		if byteCount > 8 {
			return 0, pos, false
		}
		v, ok := readUint(pos+1, byteCount)
		return v, pos + 1 + uint64(byteCount), ok
	}

	var decode func(idx uint64, depth int) (any, bool)
	decode = func(idx uint64, depth int) (any, bool) {
		if depth > 16 {
			return nil, false
		}
		off, ok := objOffset(idx)
		if !ok || off >= offsetTableOff {
			return nil, false
		}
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
		case 0x10:
			sz := 1 << (marker & 0x0F)
			if sz > 8 {
				return nil, true
			}
			v, ok := readUint(pos, sz)
			return int64(v), ok
		case 0x20:
			sz := 1 << (marker & 0x0F)
			if sz == 4 {
				v, ok := readUint(pos, 4)
				return float64(math.Float32frombits(uint32(v))), ok
			}
			if sz == 8 {
				v, ok := readUint(pos, 8)
				return math.Float64frombits(v), ok
			}
			return nil, true
		case 0x50: // ASCII string
			cnt, start, ok := readLength(marker, pos)
			if !ok || start+cnt > uint64(n) {
				return "", false
			}
			return string(data[start : start+cnt]), true
		case 0x60: // UTF-16BE string
			cnt, start, ok := readLength(marker, pos)
			byteLen := cnt * 2
			if !ok || start+byteLen > uint64(n) {
				return "", false
			}
			u16 := make([]uint16, cnt)
			for i := uint64(0); i < cnt; i++ {
				u16[i] = binary.BigEndian.Uint16(data[start+i*2 : start+i*2+2])
			}
			return string(utf16.Decode(u16)), true
		case 0xA0: // Array
			cnt, start, ok := readLength(marker, pos)
			if !ok || cnt > 10000 || start+cnt*uint64(objectRefSize) > uint64(n) {
				return nil, false
			}
			arr := make([]any, 0, cnt)
			for i := uint64(0); i < cnt; i++ {
				ref, ok := readUint(start+i*uint64(objectRefSize), objectRefSize)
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
			if !ok || cnt > 10000 || start+cnt*2*uint64(objectRefSize) > uint64(n) {
				return nil, false
			}
			m := make(map[string]any, cnt)
			valStart := start + cnt*uint64(objectRefSize)
			for i := uint64(0); i < cnt; i++ {
				kRef, ok1 := readUint(start+i*uint64(objectRefSize), objectRefSize)
				vRef, ok2 := readUint(valStart+i*uint64(objectRefSize), objectRefSize)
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
				// Only recursively decode keys relevant to iTerm2 font & background color inspection to stay sub-ms!
				if depth == 0 && ks != "Default Bookmark Guid" && ks != "New Bookmarks" {
					continue
				}
				if depth == 2 && ks != "Name" && ks != "Guid" && ks != "Normal Font" && ks != "Non Ascii Font" && ks != "Use Non-ASCII Font" && ks != "Background Color" {
					continue
				}
				if depth == 3 && ks != "Red Component" && ks != "Green Component" && ks != "Blue Component" {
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
			return nil, true
		}
	}

	return decode(topObject, 0)
}

func parseXMLPlist(data []byte) (any, bool) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var parseElem func(start xml.StartElement) (any, bool)
	parseElem = func(start xml.StartElement) (any, bool) {
		switch start.Name.Local {
		case "plist":
			for {
				tok, err := dec.Token()
				if err != nil {
					return nil, false
				}
				if se, ok := tok.(xml.StartElement); ok {
					return parseElem(se)
				}
			}
		case "true":
			_ = dec.Skip()
			return true, true
		case "false":
			_ = dec.Skip()
			return false, true
		case "string":
			var s string
			if err := dec.DecodeElement(&s, &start); err != nil {
				return "", false
			}
			return s, true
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
				if err == io.EOF {
					return arr, true
				}
				if err != nil {
					return nil, false
				}
				switch t := tok.(type) {
				case xml.StartElement:
					v, ok := parseElem(t)
					if ok {
						arr = append(arr, v)
					}
				case xml.EndElement:
					if t.Name.Local == "array" {
						return arr, true
					}
				}
			}
		case "dict":
			m := make(map[string]any)
			curKey := ""
			for {
				tok, err := dec.Token()
				if err == io.EOF {
					return m, true
				}
				if err != nil {
					return nil, false
				}
				switch t := tok.(type) {
				case xml.StartElement:
					if t.Name.Local == "key" {
						var k string
						if err := dec.DecodeElement(&k, &t); err == nil {
							curKey = strings.TrimSpace(k)
						}
					} else {
						v, ok := parseElem(t)
						if ok && curKey != "" {
							m[curKey] = v
						}
						curKey = ""
					}
				case xml.EndElement:
					if t.Name.Local == "dict" {
						return m, true
					}
				}
			}
		default:
			_ = dec.Skip()
			return nil, true
		}
	}

	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, false
		}
		if se, ok := tok.(xml.StartElement); ok {
			return parseElem(se)
		}
	}
}
