package automate

import (
	"errors"
	"os/exec"
	"testing"
	"time"
)

type unavailableNotifier struct{ mockRunner }

func (*unavailableNotifier) LookPath(string) (string, error) { return "", exec.ErrNotFound }

func TestNotificationMissingFallbackIsNotDelivery(t *testing.T) {
	r := &unavailableNotifier{}
	used, err := SendRichNotification(t.Context(), r, Notification{Body: "Update ready"}, NotifierConfig{})
	if used || !errors.Is(err, exec.ErrNotFound) || len(r.calls) != 0 {
		t.Fatalf("missing notification tool: native=%v err=%v commands=%v", used, err, r.calls)
	}
}

func TestCriticalNotificationIgnoresUnrelatedUpdates(t *testing.T) {
	items := []ActionableItem{
		{Kind: "formula", Name: "ordinary", Version: "1.1"},
		{Kind: "formula", Name: "urgent", Version: "2", Critical: true},
	}
	in := NotifyInput{Policy: "critical", ActionableItems: items}
	first := DecideNotification(in)
	if !first.Send || first.Body != "urgent" {
		t.Fatalf("unexpected critical preview: %+v", first)
	}
	in.LastHash = first.Hash
	items[0].Version = "1.2"
	if next := DecideNotification(in); next.Send || next.Hash != first.Hash {
		t.Fatalf("unrelated update repeated a critical alert: %+v", next)
	}
	in.Failures = []string{"check failed"}
	if !DecideNotification(in).Send {
		t.Fatal("a new failure must still notify")
	}
	in.Failures = nil
	items[0].Critical = true
	if !DecideNotification(in).Send {
		t.Fatal("a newly critical item must still notify")
	}
}

func TestCriticalNotificationTracksWhichItemEscalated(t *testing.T) {
	a := ActionableItem{Kind: "formula", Name: "a", Version: "2", Critical: true}
	b := ActionableItem{Kind: "formula", Name: "b", Version: "2"}
	in := NotifyInput{Policy: "critical", ActionableItems: []ActionableItem{a, b}}
	first := DecideNotification(in)
	if !first.Send {
		t.Fatal("expected the first critical notification")
	}
	in.LastHash = first.Hash
	in.ActionableItems = []ActionableItem{b, a}
	if DecideNotification(in).Send {
		t.Fatal("changing item order should not repeat a notification")
	}
	in.ActionableItems[0].Critical, in.ActionableItems[1].Critical = true, false
	if !DecideNotification(in).Send {
		t.Fatal("a different package became critical")
	}
}

func TestNotificationPriorityChange(t *testing.T) {
	const oldHash = "27a517eda9bfc23c22be34973075f6407018ca9c75b1dc0d85ef27841910b2b6"
	item := ActionableItem{Kind: "formula", Name: "demo", Version: "1.0.1", Reason: "outdated formula"}
	input := NotifyInput{Policy: "actionable", Now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC), ActionableItems: []ActionableItem{item}}
	if first := DecideNotification(input); !first.Send || first.Hash != oldHash {
		t.Fatal("ordinary fingerprint changed")
	}
	input.LastHash = oldHash
	if DecideNotification(input).Send {
		t.Fatal("resent unchanged ordinary notification")
	}
	input.ActionableItems[0].Critical = true
	elevated := DecideNotification(input)
	if !elevated.Send || elevated.Hash == oldHash || elevated.DeepLink != "macup://attention" {
		t.Fatal("new critical finding suppressed by ordinary notification")
	}
	input.LastHash = elevated.Hash
	if DecideNotification(input).Send {
		t.Fatal("resent unchanged critical notification")
	}
	input.ActionableItems[0].Critical = false
	if DecideNotification(input).Send {
		t.Fatal("removing priority alone should not send a new notification")
	}
	input.ActionableItems[0].Version = "1.0.2"
	if !DecideNotification(input).Send {
		t.Fatal("new version must notify")
	}
}
