package plist

import "testing"

func FuzzParsePlist(f *testing.F) {
	f.Add([]byte(`<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>com.example.app</string></dict></plist>`))
	f.Add([]byte("bplist00\x00\x00\x00\x00\x00\x00\x01\x01\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x08"))
	f.Add([]byte("bplist00"))
	f.Add([]byte("<plist><array><integer>42</integer><true/><false/></array></plist>"))
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = Parse(data)
		_, _ = ParseDict(data, "CFBundleIdentifier", "CFBundleShortVersionString", "SUFeedURL")
	})
}
