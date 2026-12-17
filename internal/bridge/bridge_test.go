package bridge

import (
	"strings"
	"testing"

	"github.com/umeabc/irohaiku-tg/internal/config"
	"github.com/umeabc/irohaiku-tg/internal/core"
)

func newTestServer() *Server {
	return &Server{
		cfg: &config.Config{
			BridgeAllowed:          []string{"danbooru", "cos"},
			BridgeMaxResponseChars: 20,
			BridgeMaxImages:        1,
			BridgeMaxImageBytes:    3,
			BridgeCaptureImages:    true,
		},
		sem: make(chan struct{}, 4),
	}
}

func TestSplitCommand(t *testing.T) {
	cases := []struct {
		in, head, args string
	}{
		{"/danbooru", "danbooru", ""},
		{"/danbooru 3 cat_ears", "danbooru", "3 cat_ears"},
		{"  /ip   1.1.1.1 ", "ip", "1.1.1.1"},
		{"saoji", "saoji", ""},
	}
	for _, c := range cases {
		h, a := splitCommand(c.in)
		if h != c.head || a != c.args {
			t.Errorf("splitCommand(%q) = %q, %q; want %q, %q", c.in, h, a, c.head, c.args)
		}
	}
}

func TestAllowed(t *testing.T) {
	s := newTestServer()
	if !s.allowed("/danbooru 3") {
		t.Error("danbooru should be allowed")
	}
	if !s.allowed("/cos") {
		t.Error("cos should be allowed")
	}
	if s.allowed("/saoji") {
		t.Error("saoji should not be allowed")
	}
	s.cfg.BridgeAllowed = nil
	if !s.allowed("/saoji") {
		t.Error("empty whitelist should allow all")
	}
}

func TestBuildMessagesLimits(t *testing.T) {
	s := newTestServer()
	res := core.Result{Items: []core.Item{
		{Text: "abc", Image: &core.Image{Name: "a.jpg", Data: []byte{1, 2, 3}}},  // image + text
		{Text: "01234567890123456789"},                                            // exceeds remaining
		{Text: "x", Image: &core.Image{Name: "b.jpg", Data: []byte{1}}},           // image limit reached
	}}
	items := s.buildMessages(res)
	// image + "abc" (remaining 17) + "01234567890123456" (17) + notice
	if len(items) != 4 {
		t.Fatalf("expected 4 items, got %d: %v", len(items), items)
	}
	if items[0]["type"] != "image" || items[1]["text"] != "abc" {
		t.Errorf("unexpected image/text items: %v", items[:2])
	}
	if items[2]["text"] != "01234567890123456" {
		t.Errorf("unexpected truncated text: %q", items[2]["text"])
	}
	if !strings.Contains(items[3]["text"].(string), "截断") {
		t.Errorf("missing truncation notice: %v", items[3])
	}
}

func TestBuildMessagesPlaceholder(t *testing.T) {
	s := newTestServer()
	s.cfg.BridgeMaxImages = 0
	res := core.Result{Items: []core.Item{{Text: "cap", Image: &core.Image{Name: "a.jpg", Data: []byte{1}}}}}
	items := s.buildMessages(res)
	if len(items) != 1 || items[0]["type"] != "text" || items[0]["text"] != "cap\n[图片]" {
		t.Errorf("unexpected placeholder result: %v", items)
	}
}

func TestConfigProblem(t *testing.T) {
	s := newTestServer()
	s.cfg.BridgeToken = "tok"
	s.cfg.BridgeUserID = 123
	s.cfg.BridgeChatType = "private"
	if p := s.configProblem(); p != "" {
		t.Errorf("expected no problem, got %q", p)
	}
	s.cfg.BridgeChatID = 456
	if p := s.configProblem(); p == "" {
		t.Error("expected private chat id mismatch to be rejected")
	}
}
