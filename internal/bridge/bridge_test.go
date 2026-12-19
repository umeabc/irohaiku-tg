package bridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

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
		{Text: "abc", Image: &core.Image{Name: "a.jpg", Data: []byte{1, 2, 3}}}, // image + text
		{Text: "01234567890123456789"},                                          // exceeds remaining
		{Text: "x", Image: &core.Image{Name: "b.jpg", Data: []byte{1}}},         // image limit reached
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

func invokeFixture(ctx context.Context, h core.Handler) (*Server, *http.Request) {
	s := newTestServer()
	s.cfg.BridgeToken = "test"
	s.cfg.BridgeUserID = 123
	s.cfg.BridgeTimeout = 85 * time.Second
	s.cfg.BridgeMaxCommandChars = 100
	s.disp = core.NewDispatcher()
	s.disp.Register("cos", h)
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(`{"command":"/cos","request_id":"test"}`))
	r.Header.Set("Authorization", "Bearer test")
	for range cap(s.sem) {
		s.sem <- struct{}{}
	}
	return s, r
}

func TestInvokeUsesOneDeadline(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		wait, run, wantWait, wantRun int
		status                       int
	}{
		{"success", 12, 5, 12, 5, http.StatusOK},
		{"queue timeout", 90, 1, 85, 0, http.StatusGatewayTimeout},
		{"combined timeout", 46, 48, 46, 39, http.StatusGatewayTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := time.Now()
				called := false
				s, r := invokeFixture(t.Context(), func(ctx context.Context, in core.Input) (core.Result, error) {
					called = true
					select {
					case <-ctx.Done():
						return core.Result{}, ctx.Err()
					case <-time.After(time.Duration(tc.run) * time.Second):
						return core.TextResult("ok"), nil
					}
				})
				time.AfterFunc(time.Duration(tc.wait)*time.Second, func() { <-s.sem })
				w := httptest.NewRecorder()
				s.handleInvoke(w, r)
				synctest.Wait()
				var reply struct {
					Elapsed int    `json:"elapsed_ms"`
					Queue   int    `json:"queue_ms"`
					Run     int    `json:"execution_ms"`
					Error   string `json:"error"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
					t.Fatal(err)
				}
				want := (tc.wantWait + tc.wantRun) * 1000
				if w.Code != tc.status || reply.Elapsed != want || reply.Queue != tc.wantWait*1000 || reply.Run != tc.wantRun*1000 || time.Since(started).Milliseconds() != int64(want) || called != (tc.wantRun > 0) {
					t.Fatalf("status=%d reply=%+v called=%v elapsed=%v", w.Code, reply, called, time.Since(started))
				}
				if w.Code == http.StatusGatewayTimeout && reply.Error != "timeout" {
					t.Fatalf("error=%q", reply.Error)
				}
			})
		})
	}
}

func TestInvokeClientCancellation(t *testing.T) {
	for _, queued := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s, r := invokeFixture(ctx, func(ctx context.Context, in core.Input) (core.Result, error) {
				<-ctx.Done()
				return core.Result{}, ctx.Err()
			})
			if !queued {
				<-s.sem
			}
			slots := len(s.sem)
			time.AfterFunc(time.Second, cancel)
			w := httptest.NewRecorder()
			s.handleInvoke(w, r)
			if w.Body.Len() != 0 || len(s.sem) != slots {
				t.Errorf("queued=%t: body=%q slots=%d", queued, w.Body.String(), len(s.sem))
			}
		})
	}
}
