package sources

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

const (
	CosbooruBase        = "https://cos.lycore.co"
	CosbooruAPIInterval = time.Second
)

// cosbooruSeen stores Cosbooru post IDs separately from /danbooru's seen file.
var cosbooruSeen = &seenStore{path: filepath.Join("data", "cosbooru_seen.json")}

// CosbooruPost is the subset of the Cosbooru post JSON used by the bot.
type CosbooruPost struct {
	ID              int64  `json:"id"`
	FileExt         string `json:"file_ext"`
	LargeFileURL    string `json:"large_file_url"`
	FileURL         string `json:"file_url"`
	Rating          string `json:"rating"`
	TagStringArtist string `json:"tag_string_artist"`
	TagString       string `json:"tag_string"`
}

var cosbooruAPI = booruGate{busy: make(chan struct{}, 1)}

func cosbooruRandomURL(tags []string) string {
	params := url.Values{}
	params.Set("tags", strings.Join(tags, " "))
	return CosbooruBase + "/posts/random.json?" + params.Encode()
}

// PickCosbooruPost reserves a random unseen post. Call DownloadCosbooruImage
// for every successful pick, even on cancellation, to settle the reservation.
func PickCosbooruPost(ctx context.Context, tags []string) (CosbooruPost, error) {
	// The blacklist is applied locally after each random draw (same as /danbooru).
	rawurl := cosbooruRandomURL(tags)
	for attempt := 0; attempt < 8; attempt++ {
		body, err := cosbooruAPI.get(ctx, CosbooruAPIInterval, "Cosbooru", rawurl)
		if err != nil {
			return CosbooruPost{}, err
		}
		trimmed := bytes.TrimSpace(body)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return CosbooruPost{}, errors.New("没有找到符合条件的图片")
		}
		var post CosbooruPost
		if err := json.Unmarshal(trimmed, &post); err != nil {
			return CosbooruPost{}, errors.New("Cosbooru 返回内容无法解析")
		}
		if post.ID == 0 {
			return CosbooruPost{}, errors.New("没有找到符合条件的图片")
		}
		ext := strings.ToLower(post.FileExt)
		if !IsImageExt(ext) || (post.LargeFileURL == "" && post.FileURL == "") {
			continue
		}
		if danbooruIsBlacklisted(post.TagString) {
			continue
		}
		if !cosbooruSeen.reserve(post.ID) {
			continue
		}
		return post, nil
	}
	return CosbooruPost{}, errors.New("连续抽到的图片都已获取过或不是静态图片，请稍后再试或换一批标签")
}

// DownloadCosbooruImage downloads a post image into memory.
func DownloadCosbooruImage(ctx context.Context, post CosbooruPost) (string, []byte, error) {
	return cosbooruSeen.download(ctx, post.ID, "cosbooru", CosbooruBase+"/", post.FileExt, post.LargeFileURL, post.FileURL)
}

// BuildCosbooruCaption builds the caption shown with a Cosbooru image.
// Unlike /danbooru, the source line is intentionally omitted.
func BuildCosbooruCaption(post CosbooruPost) string {
	artists := strings.Join(strings.Fields(post.TagStringArtist), ", ")
	if artists == "" {
		artists = "未知"
	}
	lines := []string{
		fmt.Sprintf("图片地址：%s/posts/%d", CosbooruBase, post.ID),
		"画师：" + artists,
	}
	if u := strings.TrimSpace(post.FileURL); u != "" {
		lines = append(lines, "原图直链："+u)
	}
	return strings.Join(lines, "\n")
}

// ParseCosbooruArgs parses "/cosbooru [count] [tags...]" with the same rules as /danbooru.
func ParseCosbooruArgs(text string) (int, []string, error) {
	return ParseDanbooruArgs(text)
}
