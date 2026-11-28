package plist

import (
	"encoding/binary"
	"strings"
	"testing"
)

func TestBinaryPlistDAGBombRejected(t *testing.T) {
	// Construct a tiny bplist00 with 12 objects where object i is an array of 10 refs to object i+1
	// (10^11 virtual nodes in ~250 bytes). Must fail fast via maxDecodedNodes budget!
	var buf []byte
	buf = append(buf, []byte("bplist00")...)
	offsets := make([]byte, 0, 12)
	for i := 0; i < 11; i++ {
		offsets = append(offsets, byte(len(buf)))
		buf = append(buf, 0xAA) // array of 10 elements
		for j := 0; j < 10; j++ {
			buf = append(buf, byte(i+1))
		}
	}
	offsets = append(offsets, byte(len(buf)))
	buf = append(buf, 0x51, 'x') // leaf 1-byte ASCII string

	offsetTableOff := uint64(len(buf))
	buf = append(buf, offsets...)

	var trailer [32]byte
	trailer[6] = 1 // offsetIntSize
	trailer[7] = 1 // objectRefSize
	binary.BigEndian.PutUint64(trailer[8:16], uint64(len(offsets)))
	binary.BigEndian.PutUint64(trailer[16:24], 0) // topObject
	binary.BigEndian.PutUint64(trailer[24:32], offsetTableOff)
	buf = append(buf, trailer[:]...)

	if _, ok := Parse(buf); ok {
		t.Fatalf("expected exponential bplist00 DAG bomb to be rejected")
	}
}

func TestBinaryPlistCyclicRefRejected(t *testing.T) {
	var buf []byte
	buf = append(buf, []byte("bplist00")...)
	off0 := byte(len(buf))
	buf = append(buf, 0xA1, 0x00) // array[1] pointing to self (obj 0)
	offsetTableOff := uint64(len(buf))
	buf = append(buf, off0)
	var trailer [32]byte
	trailer[6] = 1
	trailer[7] = 1
	binary.BigEndian.PutUint64(trailer[8:16], 1)
	binary.BigEndian.PutUint64(trailer[16:24], 0)
	binary.BigEndian.PutUint64(trailer[24:32], offsetTableOff)
	buf = append(buf, trailer[:]...)

	if _, ok := Parse(buf); ok {
		t.Fatalf("expected cyclic bplist00 reference to be rejected")
	}
}

func TestXMLPlistNestedPlistBombRejected(t *testing.T) {
	nested := strings.Repeat("<plist>", 100) + "<dict/>" + strings.Repeat("</plist>", 100)
	if _, ok := Parse([]byte(nested)); ok {
		t.Fatalf("expected nested <plist> recursion bomb to be rejected")
	}
}
