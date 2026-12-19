package telegram

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/gen2brain/avif"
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

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x), uint8(y), 128, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPrepareTelegramPhoto(t *testing.T) {
	valid := makeTestPNG(t, 200, 100)
	out, ok := prepareTelegramPhoto(valid)
	if !ok {
		t.Fatal("valid image should stay a photo")
	}
	if !bytes.Equal(out, valid) {
		t.Error("valid image bytes should be unchanged")
	}

	// 100x2100 (aspect ratio 21) exceeds Telegram's 20:1 limit.
	tall := makeTestPNG(t, 100, 2100)
	out, ok = prepareTelegramPhoto(tall)
	if !ok {
		t.Fatal("tall image should be resizable")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("decode resized image: %v", err)
	}
	if format != "jpeg" || !photoFitsTelegram(cfg.Width, cfg.Height) {
		t.Errorf("resized image format=%s dims=%dx%d does not fit", format, cfg.Width, cfg.Height)
	}

	if _, ok := prepareTelegramPhoto([]byte("not an image")); ok {
		t.Error("garbage should not be accepted as photo")
	}
}

func TestPrepareTelegramPhotoConvertsAVIF(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 64, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x * 4), uint8(y * 5), 100, 255})
		}
	}
	var buf bytes.Buffer
	if err := avif.Encode(&buf, img, avif.Options{Quality: 60, Speed: 8}); err != nil {
		t.Skipf("avif encode unavailable: %v", err)
	}
	data := buf.Bytes()
	if !isAVIF(data) {
		t.Fatalf("encoded data not detected as AVIF: %x", data[:min(len(data), 16)])
	}
	out, ok := prepareTelegramPhoto(data)
	if !ok {
		t.Fatal("AVIF should be transcoded")
	}
	if isAVIF(out) {
		t.Error("transcoded photo is still AVIF")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("decode transcoded photo: %v", err)
	}
	if format != "jpeg" || cfg.Width != 64 || cfg.Height != 48 {
		t.Errorf("transcoded = %s %dx%d; want jpeg 64x48", format, cfg.Width, cfg.Height)
	}
}

func TestPrepareTelegramAlbumPhotoConvertsWebP(t *testing.T) {
	// 32x24 WebP generated with Pillow.
	data, err := base64.StdEncoding.DecodeString("UklGRkQAAABXRUJQVlA4IDgAAAAQAwCdASogABgAPp1In0slpCKhqAgAsBOJZQDA3BapagAA/uiLHO1bH2ff3Q8odii809sV9oAAAA==")
	if err != nil {
		t.Fatal(err)
	}
	if !isWebP(data) {
		t.Fatal("fixture is not WebP")
	}
	out, ok := prepareTelegramAlbumPhoto(data)
	if !ok {
		t.Fatal("WebP should be transcoded for albums")
	}
	if isWebP(out) {
		t.Error("album photo is still WebP")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("decode album photo: %v", err)
	}
	if format != "jpeg" || cfg.Width != 32 || cfg.Height != 24 {
		t.Errorf("album photo = %s %dx%d; want jpeg 32x24", format, cfg.Width, cfg.Height)
	}
	single, ok := prepareTelegramPhoto(data)
	if !ok {
		t.Fatal("single WebP should remain valid")
	}
	if !isWebP(single) {
		t.Error("single WebP should not be transcoded")
	}
}
