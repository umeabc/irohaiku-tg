package telegram

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestPhotoFitsTelegram(t *testing.T) {
	cases := []struct {
		w, h int
		ok   bool
	}{
		{800, 600, true},
		{1080, 1920, true},
		{5000, 5000, true}, // width+height == 10000 is allowed
		{5001, 5000, false},
		{500, 9600, false},
		{100, 5000, false}, // aspect ratio 50
		{0, 100, false},
	}
	for _, c := range cases {
		if got := photoFitsTelegram(c.w, c.h); got != c.ok {
			t.Errorf("photoFitsTelegram(%d, %d) = %v; want %v", c.w, c.h, got, c.ok)
		}
	}
}

func TestTelegramPhotoTarget(t *testing.T) {
	for _, in := range [][2]int{{500, 9600}, {100, 5000}, {5000, 100}, {1080, 12000}, {3000, 7001}} {
		w, h, ok := telegramPhotoTarget(in[0], in[1])
		if !ok {
			t.Errorf("telegramPhotoTarget(%d, %d) unexpectedly rejected", in[0], in[1])
			continue
		}
		if !photoFitsTelegram(w, h) {
			t.Errorf("target %dx%d for %v does not fit Telegram", w, h, in)
		}
		if w > telegramPhotoMaxSide || h > telegramPhotoMaxSide {
			t.Errorf("target %dx%d exceeds max side %d", w, h, telegramPhotoMaxSide)
		}
	}
	if _, _, ok := telegramPhotoTarget(5001, 5001); ok {
		t.Error("expected >24MP image to be rejected")
	}
	if _, _, ok := telegramPhotoTarget(8000, 7000); ok {
		t.Error("expected oversized image to be rejected")
	}
}

func makeTestRGBA(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x), uint8(y), 128, 255})
		}
	}
	return img
}

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, makeTestRGBA(w, h)); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, makeTestRGBA(w, h), &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPrepareTelegramPhoto(t *testing.T) {
	// Every non-JPEG format is converted to JPEG.
	pngData := makeTestPNG(t, 200, 100)
	out, ok := prepareTelegramPhoto(t.Context(), pngData, false)
	if !ok {
		t.Fatal("valid image should stay a photo")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("decode converted image: %v", err)
	}
	if format != "jpeg" || cfg.Width != 200 || cfg.Height != 100 {
		t.Errorf("PNG converted to %s %dx%d; want jpeg 200x100", format, cfg.Width, cfg.Height)
	}

	// JPEG within limits is passed through unchanged.
	jpgData := makeTestJPEG(t, 200, 100)
	out, ok = prepareTelegramPhoto(t.Context(), jpgData, false)
	if !ok || !bytes.Equal(out, jpgData) {
		t.Error("valid JPEG bytes should be unchanged")
	}

	// 100x2100 (aspect ratio 21) exceeds Telegram's 20:1 limit.
	tall := makeTestPNG(t, 100, 2100)
	out, ok = prepareTelegramPhoto(t.Context(), tall, false)
	if !ok {
		t.Fatal("tall image should be resizable")
	}
	cfg, format, err = image.DecodeConfig(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("decode resized image: %v", err)
	}
	if format != "jpeg" || !photoFitsTelegram(cfg.Width, cfg.Height) {
		t.Errorf("resized image format=%s dims=%dx%d does not fit", format, cfg.Width, cfg.Height)
	}

	if _, ok := prepareTelegramPhoto(t.Context(), []byte("not an image"), false); ok {
		t.Error("garbage should not be accepted as photo")
	}

	// GIFs are not converted to JPEG (sent as animations by the Telegram frontend).
	gifData, err := base64.StdEncoding.DecodeString("R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==")
	if err == nil {
		if _, ok := prepareTelegramPhoto(t.Context(), gifData, false); ok {
			t.Error("GIF should not be handled as a photo")
		}
	}
}
