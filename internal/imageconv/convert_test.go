package imageconv

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/gen2brain/avif"
)

func makeImg(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x * 3), uint8(y * 4), 150, uint8(255 - (x+y)%64)})
		}
	}
	return img
}

func decodeIsJPEG(t *testing.T, data []byte, wantW, wantH int) {
	t.Helper()
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if format != "jpeg" {
		t.Errorf("format = %s; want jpeg", format)
	}
	if cfg.Width != wantW || cfg.Height != wantH {
		t.Errorf("dims = %dx%d; want %dx%d", cfg.Width, cfg.Height, wantW, wantH)
	}
}

func TestToJPEGPassesThroughJPEG(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, makeImg(40, 30), &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	out, ok := ToJPEG(buf.Bytes())
	if !ok {
		t.Fatal("JPEG should be accepted")
	}
	if !bytes.Equal(out, buf.Bytes()) {
		t.Error("JPEG bytes should be unchanged")
	}
}

func TestToJPEGConvertsPNG(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, makeImg(40, 30)); err != nil {
		t.Fatal(err)
	}
	out, ok := ToJPEG(buf.Bytes())
	if !ok {
		t.Fatal("PNG should be converted")
	}
	decodeIsJPEG(t, out, 40, 30)
}

func TestToJPEGKeepsGIF(t *testing.T) {
	pal := color.Palette{color.White, color.Black, color.RGBA{255, 0, 0, 255}}
	img := image.NewPaletted(image.Rect(0, 0, 20, 10), pal)
	var buf bytes.Buffer
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	out, ok := ToJPEG(buf.Bytes())
	if !ok {
		t.Fatal("GIF should be accepted")
	}
	if !bytes.Equal(out, buf.Bytes()) {
		t.Error("GIF bytes should be unchanged")
	}
	_, format, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil || format != "gif" {
		t.Errorf("format = %s err = %v; want gif", format, err)
	}
}

func TestToJPEGConvertsWebP(t *testing.T) {
	// 32x24 WebP generated with Pillow.
	data, err := base64.StdEncoding.DecodeString("UklGRkQAAABXRUJQVlA4IDgAAAAQAwCdASogABgAPp1In0slpCKhqAgAsBOJZQDA3BapagAA/uiLHO1bH2ff3Q8odii809sV9oAAAA==")
	if err != nil {
		t.Fatal(err)
	}
	if !isWebP(data) {
		t.Fatal("fixture is not WebP")
	}
	out, ok := ToJPEG(data)
	if !ok {
		t.Fatal("WebP should be converted")
	}
	decodeIsJPEG(t, out, 32, 24)
}

func isWebP(data []byte) bool {
	return len(data) >= 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP"
}

func TestToJPEGConvertsAVIF(t *testing.T) {
	var buf bytes.Buffer
	if err := avif.Encode(&buf, makeImg(32, 24), avif.Options{Quality: 60, Speed: 8}); err != nil {
		t.Skipf("avif encode unavailable: %v", err)
	}
	out, ok := ToJPEG(buf.Bytes())
	if !ok {
		t.Fatal("AVIF should be converted")
	}
	decodeIsJPEG(t, out, 32, 24)
}

func TestToJPEGRejectsGarbage(t *testing.T) {
	if _, ok := ToJPEG([]byte("not an image")); ok {
		t.Error("garbage should be rejected")
	}
	if _, ok := ToJPEG(nil); ok {
		t.Error("nil should be rejected")
	}
}

func TestJPEGName(t *testing.T) {
	cases := map[string]string{
		"":            "image.jpg",
		"foo":         "foo.jpg",
		"foo.webp":    "foo.jpg",
		"a.b.png":     "a.b.jpg",
		"pic.avif":    "pic.jpg",
		"already.jpg": "already.jpg",
	}
	for in, want := range cases {
		if got := JPEGName(in); got != want {
			t.Errorf("JPEGName(%q) = %q; want %q", in, got, want)
		}
	}
}

func TestNormalize(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, makeImg(16, 16)); err != nil {
		t.Fatal(err)
	}
	name, data, err := Normalize(t.Context(), buf.Bytes(), "shot.png")
	if err != nil {
		t.Fatal(err)
	}
	if name != "shot.jpg" {
		t.Errorf("name = %q; want shot.jpg", name)
	}
	if _, format, err := image.DecodeConfig(bytes.NewReader(data)); err != nil || format != "jpeg" {
		t.Errorf("data format = %s err = %v; want jpeg", format, err)
	}
	orig := []byte("garbage")
	name, data, err = Normalize(t.Context(), orig, "x.webp")
	if name != "" || data != nil || !errors.Is(err, ErrInvalidImage) {
		t.Error("non-image must not be returned as a file")
	}

	// GIF keeps its format and file name.
	gifData, err := base64.StdEncoding.DecodeString("R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==")
	if err == nil {
		name, data, err = Normalize(t.Context(), gifData, "anim.gif")
		if err != nil || name != "anim.gif" || !bytes.Equal(data, gifData) {
			t.Errorf("GIF should be unchanged: name=%q", name)
		}
	}
}

func TestNormalizeRejectsTruncatedJPEG(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, makeImg(80, 80), nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Normalize(t.Context(), buf.Bytes()[:buf.Len()-10], "x.jpg"); !errors.Is(err, ErrInvalidImage) {
		t.Fatalf("got %v", err)
	}
}

func TestConversionLimit(t *testing.T) {
	for range 2 {
		release, err := Acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer release()
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := Normalize(ctx, nil, "x.jpg"); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}
