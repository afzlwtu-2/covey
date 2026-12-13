// Tests ring request checks: modes, the speak mode's longer message limit and its required text.
package ring

import (
	"strings"
	"testing"
)

func TestNormalizeSpeak(t *testing.T) {
	long := strings.Repeat("word ", 300)
	r, err := Request{Mode: "Speak", Message: long}.Normalize()
	if err != nil || r.Mode != ModeSpeak {
		t.Fatalf("%+v %v", r, err)
	}
	if len(r.Message) > MaxSpeak+len("…") || len(r.Message) <= MaxMessage {
		t.Fatalf("speak message is %d bytes", len(r.Message))
	}
	if _, err := (Request{Mode: ModeSpeak}).Normalize(); err == nil {
		t.Fatal("speak without text accepted")
	}
	n, _ := Request{Mode: ModeNotify, Message: long}.Normalize()
	if len(n.Message) > MaxMessage+len("…") {
		t.Fatalf("notify message is %d bytes", len(n.Message))
	}
	if _, err := (Request{Mode: "sing"}).Normalize(); err == nil {
		t.Fatal("unknown mode accepted")
	}
}
