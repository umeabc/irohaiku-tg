package telegram

import (
	"bytes"
	"context"
	"image"
	stddraw "image/draw"
	"image/jpeg"
	"math"

	xdraw "golang.org/x/image/draw"

	"github.com/umeabc/irohaiku-tg/internal/imageconv"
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

// prepareTelegramPhoto shares the decode/scale budget with the source layer.
// A retry takes the previously prepared JPEG, not the original source image.
func prepareTelegramPhoto(ctx context.Context, data []byte, retry bool) ([]byte, bool) {
	if imageconv.IsGIF(data) {
		// GIFs are sent as animations instead of being converted to JPEG.
		return nil, false
	}
	release, err := imageconv.Acquire(ctx)
	if err != nil {
		return nil, false
	}
	defer release()
	jpg, ok := imageconv.ToJPEG(data)
	if !ok || ctx.Err() != nil {
		return nil, false
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(jpg))
	if err != nil {
		return nil, false
	}
	if !retry && photoFitsTelegram(cfg.Width, cfg.Height) && len(jpg) <= maxTelegramFileBytes {
		return jpg, true
	}
	if int64(cfg.Width)*int64(cfg.Height) > telegramPhotoMaxPixels {
		return nil, false
	}
	outW, outH, ok := telegramPhotoTarget(cfg.Width, cfg.Height)
	if !ok {
		return nil, false
	}
	quality := 85
	if retry || len(jpg) > maxTelegramFileBytes {
		// Round the shorter side up to keep the aspect ratio within 20:1.
		side := max(outW, outH)
		target := min(1280, (side+1)/2)
		outW = (outW*target + side - 1) / side
		outH = (outH*target + side - 1) / side
		quality = 72
	}
	src, err := jpeg.Decode(bytes.NewReader(jpg))
	if err != nil || ctx.Err() != nil {
		return nil, false
	}
	return encodeTelegramJPEG(src, outW, outH, quality)
}

// encodeTelegramJPEG scales src to fit inside outW x outH (preserving aspect
// ratio, white padding for extreme ratios) and encodes it as JPEG.
func encodeTelegramJPEG(src image.Image, outW, outH, quality int) ([]byte, bool) {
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
	if err := jpeg.Encode(&buf, canvas, &jpeg.Options{Quality: quality}); err != nil {
		return nil, false
	}
	return buf.Bytes(), true
}
