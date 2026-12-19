package telegram

import (
	"context"
	"encoding/base64"
	"errors"
	"image/jpeg"
	"strings"
	"testing"

	tele "gopkg.in/telebot.v4"

	"github.com/umeabc/irohaiku-tg/internal/core"
)

func TestParseCommandText(t *testing.T) {
	cases := []struct {
		text, bot  string
		head, args string
		ok         bool
	}{
		{"/start", "irohaiku_bot", "start", "", true},
		{"/danbooru 3 cat_ears", "irohaiku_bot", "danbooru", "3 cat_ears", true},
		{"/imgsearch@irohaiku_bot", "irohaiku_bot", "imgsearch", "", true},
		{"/imgsearch@other_bot", "irohaiku_bot", "", "", false},
		{"/搜图", "irohaiku_bot", "搜图", "", true},
		{"/搜图 参数", "irohaiku_bot", "搜图", "参数", true},
		{"hello", "irohaiku_bot", "", "", false},
		{"/", "irohaiku_bot", "", "", false},
		{"/imgsearch@irohaiku_bot a b", "irohaiku_bot", "imgsearch", "a b", true},
	}
	for _, c := range cases {
		h, a, ok := parseCommandText(c.text, c.bot)
		if ok != c.ok || h != c.head || a != c.args {
			t.Errorf("parseCommandText(%q) = %q,%q,%v; want %q,%q,%v", c.text, h, a, ok, c.head, c.args, c.ok)
		}
	}
}

type sendRecorder struct {
	tele.Context
	sent []any
	opts []tele.SendOptions
	fail int
}

func (c *sendRecorder) Send(v any, opts ...any) error {
	c.sent = append(c.sent, v)
	c.opts = append(c.opts, *opts[0].(*tele.SendOptions))
	if len(c.sent) <= c.fail {
		return errors.New("upload rejected")
	}
	return nil
}

func (c *sendRecorder) SendAlbum(album tele.Album, opts ...any) error {
	return c.Send(album, opts...)
}

func TestSpoilerPhotoRetry(t *testing.T) {
	for _, fail := range []int{1, 2} {
		c := &sendRecorder{fail: fail}
		res := core.PhotoResult("a.jpg", makeTestJPEG(t, 400, 200), "<b>cap</b>", true)
		res.Items[0].HTML = true
		new(Bot).sendResult(t.Context(), c, res, core.Input{ThreadID: 77})
		if len(c.sent) != fail+1 {
			t.Fatalf("got %d sends for %d failures", len(c.sent), fail)
		}
		for i, w := range []int{400, 200} {
			p, ok := c.sent[i].(*tele.Photo)
			if !ok || !p.HasSpoiler || p.Caption != "<b>cap</b>" || c.opts[i].ParseMode != tele.ModeHTML || c.opts[i].ThreadID != 77 {
				t.Fatalf("send %d: %#v %+v", i, c.sent[i], c.opts[i])
			}
			cfg, err := jpeg.DecodeConfig(p.FileReader)
			if err != nil || cfg.Width != w || cfg.Height != w/2 {
				t.Fatalf("send %d: cfg=%+v err=%v", i, cfg, err)
			}
		}
		if fail == 2 {
			if text, ok := c.sent[2].(string); !ok || !strings.Contains(text, "未发送") || c.opts[2].ThreadID != 77 || c.opts[2].ParseMode != "" {
				t.Fatalf("expected plain failure notice, got %#v", c.sent[2])
			}
		}
	}
}

func TestAlbumProtectsUnsendableItems(t *testing.T) {
	gif, err := base64.StdEncoding.DecodeString("R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==")
	if err != nil {
		t.Fatal(err)
	}
	img := &core.Image{Data: makeTestJPEG(t, 200, 100)}
	res := core.Result{Album: true, Items: []core.Item{
		{Image: img, Text: "<b>cap</b>", HTML: true, Spoiler: true},
		{Image: img, Text: "a < b"},
		{Image: &core.Image{Data: []byte("bad")}, Spoiler: true},
		{Image: &core.Image{Data: gif}, Spoiler: true},
		{Text: "end"},
	}}
	c := &sendRecorder{}
	new(Bot).sendResult(t.Context(), c, res, core.Input{})
	if len(c.sent) != 4 {
		t.Fatalf("unexpected sends: %#v", c.sent)
	}
	album := c.sent[0].(tele.Album)
	if len(album) != 2 || !album[0].(*tele.Photo).HasSpoiler || album[1].(*tele.Photo).Caption != "a &lt; b" || c.opts[0].ParseMode != tele.ModeHTML {
		t.Fatalf("bad album: %+v", album)
	}
	if _, ok := c.sent[1].(string); !ok || !c.sent[2].(*tele.Animation).HasSpoiler || c.sent[3] != "end" {
		t.Fatalf("bad album extras: %#v", c.sent)
	}

	// Album rejection must fall back to individual photos, never a bare
	// document for the protected item, even if both photo sends fail.
	c = &sendRecorder{fail: 3}
	res.Items = res.Items[:2]
	new(Bot).sendResult(t.Context(), c, res, core.Input{})
	if len(c.sent) != 5 || !c.sent[1].(*tele.Photo).HasSpoiler || !c.sent[2].(*tele.Photo).HasSpoiler || c.sent[4].(*tele.Photo).Caption != "a < b" {
		t.Fatalf("bad fallback: %#v", c.sent)
	}
	if _, ok := c.sent[3].(string); !ok {
		t.Fatalf("wanted notice, got %T", c.sent[3])
	}
}

func TestGIFAndDocumentFallback(t *testing.T) {
	gif, err := base64.StdEncoding.DecodeString("R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		data    []byte
		spoiler bool
	}{{gif, true}, {gif, false}, {makeTestJPEG(t, 100, 50), false}} {
		c := &sendRecorder{fail: 1}
		res := core.PhotoResult("file", tc.data, "<i>cap</i>", tc.spoiler)
		res.Items[0].HTML = true
		new(Bot).sendResult(t.Context(), c, res, core.Input{ThreadID: 42})
		if len(c.sent) != 2 || c.opts[1].ThreadID != 42 {
			t.Fatalf("unexpected sends: %#v", c.sent)
		}
		if tc.spoiler {
			if _, ok := c.sent[1].(string); !ok || !c.sent[0].(*tele.Animation).HasSpoiler {
				t.Fatalf("unexpected protected GIF fallback: %#v", c.sent)
			}
		} else if doc, ok := c.sent[1].(*tele.Document); !ok || doc.Caption != "<i>cap</i>" || c.opts[1].ParseMode != tele.ModeHTML {
			t.Fatalf("unexpected document fallback: %#v", c.sent)
		}
	}
}

func TestCancelledPhotoPreparation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, ok := prepareTelegramPhoto(ctx, makeTestJPEG(t, 100, 100), true); ok {
		t.Fatal("cancelled conversion succeeded")
	}
}
