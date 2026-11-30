package tools

import (
	"strings"
	"testing"

	"github.com/alexedtionweb/niro-stream"
)

func TestTruncateChars(t *testing.T) {
	s := strings.Repeat("a", 100)
	got := truncateChars(s, 50)
	if len(got) > 50 {
		t.Fatalf("len=%d", len(got))
	}
	if !strings.Contains(got, "truncated") {
		t.Fatalf("got %q", got)
	}
}

func TestContextInputCharsReservesCompletion(t *testing.T) {
	n := ContextInputChars(4096, 400, 256)
	if n <= 0 || n >= 4096*3 {
		t.Fatalf("budget=%d", n)
	}
	if n > (4096-400-256-64)*3 {
		t.Fatalf("not conservative enough: %d", n)
	}
}

func TestFitMessagesDropsOldToolResults(t *testing.T) {
	msgs := []niro.Message{
		niro.UserText("hi"),
		{Role: niro.RoleTool, Parts: []niro.Part{{
			Kind:   niro.KindToolResult,
			Result: &niro.ToolResult{CallID: "1", Content: strings.Repeat("X", 5000)},
		}}},
		niro.UserText("now answer"),
	}
	out := fitMessages(msgs, 2000, 0)
	if estimateMessageChars(out) > 2000 {
		t.Fatalf("still too big: %d", estimateMessageChars(out))
	}
	if len(out) == 0 {
		t.Fatal("empty")
	}
}
