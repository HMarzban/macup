package automate

import (
	"encoding/xml"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
)

func TestBuildLaunchdPlistInterval(t *testing.T) {
	sc := config.ScheduleConfig{Mode: "prefetch", IntervalHours: 6, Hour: -1}
	plist := BuildLaunchdPlist("/Users/test/.local/bin/macup", sc, "/Users/test/Library/Logs/macup")
	var parsed interface{}
	if err := xml.Unmarshal([]byte(plist), &parsed); err != nil {
		t.Fatalf("generated plist is not valid XML: %v\n%s", err, plist)
	}
	for _, want := range []string{
		"<string>dev.macup.agent</string>",
		"<string>prefetch</string>",
		"<key>StartInterval</key>",
		"<integer>21600</integer>",
		"<key>LowPriorityIO</key>",
		"<string>Background</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("plist missing %q", want)
		}
	}
}

func TestBuildLaunchdPlistCalendar(t *testing.T) {
	sc := config.ScheduleConfig{Mode: "safe-apply", Hour: 8, Minute: 30}
	plist := BuildLaunchdPlist("/Users/test/.local/bin/macup", sc, "/Users/test/Library/Logs/macup")
	var parsed interface{}
	if err := xml.Unmarshal([]byte(plist), &parsed); err != nil {
		t.Fatalf("generated calendar plist is not valid XML: %v", err)
	}
	for _, want := range []string{
		"<string>safe-apply</string>",
		"<key>StartCalendarInterval</key>",
		"<integer>8</integer>",
		"<integer>30</integer>",
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("calendar plist missing %q", want)
		}
	}
}

func TestParsePmsetBatteryAndLowPower(t *testing.T) {
	acOut := "Now drawing from 'AC Power'\n -InternalBattery-0 (id=123)\t88%; charging; 0:30 remaining\n"
	if ac, pct := ParsePmsetBattery(acOut); !ac || pct != 88 {
		t.Errorf("AC parse = (%v, %d), want (true, 88)", ac, pct)
	}
	battOut := "Now drawing from 'Battery Power'\n -InternalBattery-0 (id=123)\t32%; discharging; 2:10 remaining\n"
	if ac, pct := ParsePmsetBattery(battOut); ac || pct != 32 {
		t.Errorf("Battery parse = (%v, %d), want (false, 32)", ac, pct)
	}
	deskOut := "Now drawing from 'AC Power'\n"
	if ac, pct := ParsePmsetBattery(deskOut); !ac || pct != -1 {
		t.Errorf("Desktop parse = (%v, %d), want (true, -1)", ac, pct)
	}
	if !ParseLowPowerMode("System-wide power settings:\n lowpowermode         1\n") {
		t.Errorf("expected Low Power Mode true")
	}
	if ParseLowPowerMode("System-wide power settings:\n lowpowermode         0\n") {
		t.Errorf("expected Low Power Mode false")
	}
}

func TestParseExpensiveInterface(t *testing.T) {
	if !ParseExpensiveInterface("IsExpensive : TRUE\n", "") {
		t.Errorf("expected expensive true")
	}
	if !ParseExpensiveInterface("", "Current Wi-Fi Network: Harvey's iPhone") {
		t.Errorf("expected iPhone hotspot true")
	}
	if ParseExpensiveInterface("IsExpensive : FALSE\n", "Current Wi-Fi Network: HomeFiber5G") {
		t.Errorf("expected normal Wi-Fi false")
	}
}

func TestDetectActiveCall(t *testing.T) {
	if got := DetectActiveCall("/Applications/zoom.us.app/Contents/Frameworks/CptHost\n"); got != "Zoom meeting" {
		t.Errorf("expected Zoom meeting, got %q", got)
	}
	if got := DetectActiveCall("/System/Applications/FaceTime.app/Contents/MacOS/FaceTime\n"); got != "FaceTime" {
		t.Errorf("expected FaceTime, got %q", got)
	}
	if got := DetectActiveCall("/Applications/Slack.app/Contents/MacOS/Slack\n/Applications/Cursor.app/Contents/MacOS/Cursor\n"); got != "" {
		t.Errorf("expected no active call for idle apps, got %q", got)
	}
}
