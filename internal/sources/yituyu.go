package sources

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	YituyuBase     = "https://www.yituyu.com"
	YituyuCosTag   = 46  // Cosplay
	YituyuJkTag    = 424 // JK
	yituyuPageTTL  = 6 * time.Hour
	yituyuMaxPages = 512
	yituyuMinGap   = time.Second
)

var yituyuPageHeaders = map[string]string{
	"User-Agent":      BrowserUA,
	"Referer":         YituyuBase + "/",
	"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}

var yituyuImageHeaders = map[string]string{
	"User-Agent": BrowserUA,
	"Referer":    YituyuBase + "/gallery/",
	"Accept":     "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
}

var yituyuThrottle = &throttle{min: yituyuMinGap}

var (
	yituyuGalleryRe = regexp.MustCompile(`href="(?:https?://(?:www\.)?yituyu\.com)?/gallery/(\d+)/"`)
	yituyuImgRe     = regexp.MustCompile(`(?i)(?:data-img|data-src|src)="([^"]+)"`)
)

type yituyuPageCacheEntry struct {
	page int
	at   time.Time
}

var yituyuMaxPageCache = struct {
	mu sync.Mutex
	m  map[int]yituyuPageCacheEntry
}{m: map[int]yituyuPageCacheEntry{}}

func yituyuTagURL(tag, page int) string {
	if page <= 1 {
		return fmt.Sprintf("%s/tag/%d/", YituyuBase, tag)
	}
	return fmt.Sprintf("%s/tag/%d/p%d/", YituyuBase, tag, page)
}

func yituyuGalleryURL(id string) string {
	return YituyuBase + "/gallery/" + id + "/"
}

func parseYituyuGalleries(html string) []string {
	var ids []string
	for _, m := range yituyuGalleryRe.FindAllStringSubmatch(html, -1) {
		if !containsStr(ids, m[1]) {
			ids = append(ids, m[1])
		}
	}
	return ids
}

func parseYituyuImages(html string) []string {
	start := strings.Index(html, `class="gallerypic"`)
	if start == -1 {
		return nil
	}
	segment := html[start:]
	if end := strings.Index(segment, "</div>"); end != -1 {
		segment = segment[:end]
	}
	var urls []string
	for _, m := range yituyuImgRe.FindAllStringSubmatch(segment, -1) {
		raw := strings.TrimSpace(strings.ReplaceAll(m[1], "&amp;", "&"))
		if raw == "" || strings.HasPrefix(raw, "data:") {
			continue
		}
		if strings.HasPrefix(raw, "//") {
			raw = "https:" + raw
		}
		if !strings.HasPrefix(raw, "https://") && !strings.HasPrefix(raw, "http://") {
			continue
		}
		host := strings.ToLower(Host(raw))
		if !(host == "yituyu.com" || strings.HasSuffix(host, ".yituyu.com")) {
			continue
		}
		if !strings.HasPrefix(Path(raw), "/pic/") {
			continue
		}
		if !IsImageExt(strings.ToLower(ImageExt(raw))) {
			continue
		}
		if !containsStr(urls, raw) {
			urls = append(urls, raw)
		}
	}
	return urls
}

func yituyuPageExists(ctx context.Context, tag, page int) bool {
	resp, err := Do(ctx, http.MethodGet, yituyuTagURL(tag, page), yituyuPageHeaders, nil, 10*time.Second)
	if err != nil || resp.Status != 200 {
		return false
	}
	return len(parseYituyuGalleries(string(resp.Body))) > 0
}

// yituyuMaxPage discovers the last page of a tag listing by exponential
// probing followed by a binary search. The result is cached for a few hours
// so only the first request for a tag pays the probing cost.
func yituyuMaxPage(ctx context.Context, tag int) int {
	now := time.Now()
	yituyuMaxPageCache.mu.Lock()
	entry, ok := yituyuMaxPageCache.m[tag]
	yituyuMaxPageCache.mu.Unlock()
	if ok && now.Sub(entry.at) < yituyuPageTTL && entry.page > 0 {
		return entry.page
	}

	lo, hi := 1, 2
	for hi <= yituyuMaxPages && yituyuPageExists(ctx, tag, hi) {
		lo, hi = hi, hi*2
	}
	for lo+1 < hi {
		mid := (lo + hi) / 2
		if yituyuPageExists(ctx, tag, mid) {
			lo = mid
		} else {
			hi = mid
		}
	}
	yituyuMaxPageCache.mu.Lock()
	yituyuMaxPageCache.m[tag] = yituyuPageCacheEntry{page: lo, at: now}
	yituyuMaxPageCache.mu.Unlock()
	return lo
}

// fetchYituyuURL picks a random image from a yituyu tag listing.
func fetchYituyuURL(ctx context.Context, tag int) (string, error) {
	maxPage := yituyuMaxPage(ctx, tag)
	page := rand.IntN(maxPage) + 1

	resp, err := Get(ctx, yituyuTagURL(tag, page), yituyuPageHeaders, 25*time.Second)
	if err != nil && page != 1 {
		// The cached page count may be stale; fall back to the first page.
		resp, err = Get(ctx, yituyuTagURL(tag, 1), yituyuPageHeaders, 25*time.Second)
	}
	if err != nil {
		return "", err
	}
	galleries := parseYituyuGalleries(string(resp.Body))
	if len(galleries) == 0 && page != 1 {
		resp, err = Get(ctx, yituyuTagURL(tag, 1), yituyuPageHeaders, 25*time.Second)
		if err != nil {
			return "", err
		}
		galleries = parseYituyuGalleries(string(resp.Body))
	}
	if len(galleries) == 0 {
		return "", fmt.Errorf("yituyu 列表解析失败")
	}

	rand.Shuffle(len(galleries), func(i, j int) { galleries[i], galleries[j] = galleries[j], galleries[i] })
	reason := "相册页没有解析到图片"
	tries := len(galleries)
	if tries > 3 {
		tries = 3
	}
	for _, id := range galleries[:tries] {
		gallery, err := Get(ctx, yituyuGalleryURL(id), yituyuPageHeaders, 25*time.Second)
		if err != nil {
			reason = err.Error()
			continue
		}
		imgs := parseYituyuImages(string(gallery.Body))
		if len(imgs) > 0 {
			return imgs[rand.IntN(len(imgs))], nil
		}
		reason = "相册页没有解析到图片"
	}
	return "", fmt.Errorf("yituyu 没有可用图片（%s）", reason)
}
