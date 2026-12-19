// Package imageconv converts downloaded images to JPEG so that every upload
// path (Telegram photos/albums and the AstrBot bridge) deals with JPEG. JPEG
// and GIF input are passed through unchanged (GIF is intentionally not
// converted).
package imageconv

import (
	"bytes"
	"image"
	stddraw "image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"strings"

	"github.com/gen2brain/avif"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

const (
	// Guard against decoding gigantic images (RGBA copy for alpha images would
	// be 4 bytes per pixel).
	maxConvertPixels = 24_000_000
	jpegQuality      = 85
)

// ToJPEG returns data as JPEG. JPEG and GIF input are returned unchanged (GIF
// is deliberately not converted). Images in other formats (PNG, WebP, AVIF,
// BMP, TIFF, ...) are decoded and re-encoded as JPEG (alpha is composited onto
// white). ok is false when the data is not a decodable image or is too large
// to decode safely.
func ToJPEG(data []byte) ([]byte, bool) {
	if len(data) == 0 {
		return nil, false
	}
	// JPEG and GIF: pass through as-is.
	if isJPEG(data) || isGIF(data) {
		return data, true
	}
	if isAVIF(data) {
		cfg, err := avif.DecodeConfig(bytes.NewReader(data))
		if err != nil || !validDimensions(cfg.Width, cfg.Height) {
			return nil, false
		}
		img, err := avif.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, false
		}
		return encodeJPEG(img)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || !validDimensions(cfg.Width, cfg.Height) {
		return nil, false
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, false
	}
	return encodeJPEG(img)
}

// Normalize converts data to JPEG when possible and forces name to use the
// .jpg extension. JPEG/GIF data and unconvertible data are returned unchanged
// with their original names.
func Normalize(data []byte, name string) ([]byte, string) {
	if isJPEG(data) || isGIF(data) {
		return data, name
	}
	if jpg, ok := ToJPEG(data); ok {
		return jpg, JPEGName(name)
	}
	return data, name
}

// JPEGName replaces the extension of a filename with .jpg.
func JPEGName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "image.jpg"
	}
	if i := strings.LastIndex(name, "."); i > 0 {
		name = name[:i]
	}
	return name + ".jpg"
}

func validDimensions(w, h int) bool {
	if w <= 0 || h <= 0 {
		return false
	}
	return int64(w)*int64(h) <= maxConvertPixels
}

func isAVIF(data []byte) bool {
	if len(data) < 16 || string(data[4:8]) != "ftyp" {
		return false
	}
	head := data[8:min(len(data), 64)]
	return strings.Contains(string(head), "avif") || strings.Contains(string(head), "avis")
}

func isJPEG(data []byte) bool {
	return len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff
}

func isGIF(data []byte) bool {
	return bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a"))
}

// IsGIF reports whether data is a GIF image.
func IsGIF(data []byte) bool {
	return isGIF(data)
}

func encodeJPEG(img image.Image) ([]byte, bool) {
	var buf bytes.Buffer
	if op, ok := img.(interface{ Opaque() bool }); ok && op.Opaque() {
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: jpegQuality}); err == nil {
			return buf.Bytes(), true
		}
		buf.Reset()
	}
	bounds := img.Bounds()
	canvas := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	stddraw.Draw(canvas, canvas.Bounds(), image.White, image.Point{}, stddraw.Src)
	stddraw.Draw(canvas, canvas.Bounds(), img, bounds.Min, stddraw.Over)
	if err := jpeg.Encode(&buf, canvas, &jpeg.Options{Quality: jpegQuality}); err != nil {
		return nil, false
	}
	return buf.Bytes(), true
}
