package sources

import (
	"context"
	"errors"

	"github.com/umeabc/irohaiku-tg/internal/imageconv"
)

var ErrInvalidImage = imageconv.ErrInvalidImage
var errBooruImageTooLarge = errors.New("图片超过 20 MiB 上限")

// ShouldRedraw applies only to downloaded media, never a post/tag API failure.
func ShouldRedraw(err error) bool {
	return IsHTTPNotFound(err) || errors.Is(err, ErrInvalidImage) || errors.Is(err, imageconv.ErrTooLarge) ||
		errors.Is(err, errResponseTooLarge) || errors.Is(err, errBooruImageTooLarge)
}

func validImage(data []byte) bool { return imageconv.CheckHeader(data) == nil }

func normalizeImage(ctx context.Context, data []byte, name string) (string, []byte, error) {
	return imageconv.Normalize(ctx, data, name)
}
