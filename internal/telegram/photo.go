package telegram

import (
	"bytes"
	"image"
	stddraw "image/draw"
	"image/jpeg"
	_ "image/png"
	"math"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	_ "image/gif"
)

const (
	// Telegram rejects photos whose width+height exceeds 10000 or whose aspect
	// ratio exceeds 20 (PHOTO_INVALID_DIMENSIONS).
	telegramPhotoMaxSum   = 10000
	telegramPhotoMaxRatio = 20
	// Guard against decoding gigantic images just to resize them.
	telegramPhotoMaxPixels = 24_000_000
	// Resized photos do not need more than this on either side.
	telegramPhotoMaxSide = 2560
)

// photoFitsTelegram reports whether width x height is acceptable as a Telegram photo.
func photoFitsTelegram(w, h int) bool {
	if w <= 0 || h <= 0 {
		return false
	}
	if w+h > telegramPhotoMaxSum {
		return false
	}
	if w > h*telegramPhotoMaxRatio || h > w*telegramPhotoMaxRatio {
		return false
	}
	return true
}

// telegramPhotoTarget returns safe output dimensions for an image that does not
// fit Telegram's photo limits. The source aspect ratio is preserved; extreme
// ratios (> 20) are padded up to the 20:1 limit.
func telegramPhotoTarget(w, h int) (int, int, bool) {
	if w <= 0 || h <= 0 {
		return 0, 0, false
	}
	if photoFitsTelegram(w, h) {
		return w, h, true
	}
	if int64(w)*int64(h) > telegramPhotoMaxPixels {
		return 0, 0, false
	}
	ratio := float64(w) / float64(h)
	if ratio > telegramPhotoMaxRatio {
		ratio = telegramPhotoMaxRatio
	} else if ratio < 1.0/telegramPhotoMaxRatio {
		ratio = 1.0 / telegramPhotoMaxRatio
	}
	const sumBudget = telegramPhotoMaxSum - 10
	ch := sumBudget / (ratio + 1)
	cw := ch * ratio
	if cw > telegramPhotoMaxSide {
		cw = telegramPhotoMaxSide
		ch = cw / ratio
	}
	if ch > telegramPhotoMaxSide {
		ch = telegramPhotoMaxSide
		cw = ch * ratio
	}
	outW := int(math.Floor(cw))
	outH := int(math.Floor(ch))
	if outW < 1 {
		outW = 1
	}
	if outH < 1 {
		outH = 1
	}
	for !photoFitsTelegram(outW, outH) {
		if outW >= outH {
			outW--
		} else {
			outH--
		}
		if outW < 1 || outH < 1 {
			return 0, 0, false
		}
	}
	return outW, outH, true
}

// prepareTelegramPhoto inspects image bytes and makes them acceptable as a
// Telegram photo. It returns the original bytes when no change is needed,
// a scaled (and re-encoded JPEG) copy when dimensions violate Telegram's
// limits, or ok=false when the image should be sent as a document instead.
func prepareTelegramPhoto(data []byte) ([]byte, bool) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, false
	}
	if photoFitsTelegram(cfg.Width, cfg.Height) {
		return data, true
	}
	outW, outH, ok := telegramPhotoTarget(cfg.Width, cfg.Height)
	if !ok {
		return nil, false
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, false
	}

	canvas := image.NewRGBA(image.Rect(0, 0, outW, outH))
	stddraw.Draw(canvas, canvas.Bounds(), image.White, image.Point{}, stddraw.Src)

	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	cw, ch := outW, outH
	if int64(sw)*int64(outH) > int64(outW)*int64(sh) {
		// Source is wider than the canvas: fit width.
		ch = int(math.Round(float64(outW) * float64(sh) / float64(sw)))
	} else {
		// Source is taller than the canvas: fit height.
		cw = int(math.Round(float64(outH) * float64(sw) / float64(sh)))
	}
	if cw < 1 {
		cw = 1
	}
	if ch < 1 {
		ch = 1
	}
	if cw > outW {
		cw = outW
	}
	if ch > outH {
		ch = outH
	}
	x0 := (outW - cw) / 2
	y0 := (outH - ch) / 2
	xdraw.ApproxBiLinear.Scale(canvas, image.Rect(x0, y0, x0+cw, y0+ch), src, src.Bounds(), xdraw.Over, nil)

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, canvas, &jpeg.Options{Quality: 85}); err != nil {
		return nil, false
	}
	return buf.Bytes(), true
}
