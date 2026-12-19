package sources

import (
	"context"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"time"
)

const (
	GalleryEpicBase   = "https://galleryepic.com"
	galleryEpicStatic = "https://static.galleryepic.xyz"
)

var galleryEpicPageHeaders = map[string]string{
	"User-Agent":      BrowserUA,
	"Referer":         GalleryEpicBase + "/",
	"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}

var galleryEpicImageHeaders = map[string]string{
	"User-Agent": BrowserUA,
	"Referer":    GalleryEpicBase + "/",
	"Accept":     "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
}

var galleryEpicThrottle = &throttle{min: time.Second}

var (
	galleryEpicIDRe     = regexp.MustCompile(`/zh/cosplay/(\d+)`)
	galleryEpicPageRe   = regexp.MustCompile(`/zh/cosplays/(\d+)`)
	galleryEpicImagesRe = regexp.MustCompile(`images\\":\[(.*?)\]`)
	galleryEpicUUIDRe   = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	galleryEpicImgURLRe = regexp.MustCompile(`<img[^>]+src="(https://static\.galleryepic\.xyz/image/[0-9a-f-]{36})"`)
)

func galleryEpicListURL(page int) string {
	if page <= 1 {
		return GalleryEpicBase + "/zh/cosplays/1"
	}
	return fmt.Sprintf("%s/zh/cosplays/%d", GalleryEpicBase, page)
}

func galleryEpicPostURL(id string) string {
	return GalleryEpicBase + "/zh/cosplay/" + id
}

func parseGalleryEpicIDs(html string) []string {
	var ids []string
	for _, m := range galleryEpicIDRe.FindAllStringSubmatch(html, -1) {
		if !containsStr(ids, m[1]) {
			ids = append(ids, m[1])
		}
	}
	return ids
}

func parseGalleryEpicMaxPage(html string) int {
	max := 1
	for _, m := range galleryEpicPageRe.FindAllStringSubmatch(html, -1) {
		if n, err := parseIntStr(m[1]); err == nil && n > max {
			max = n
		}
	}
	return max
}

// parseGalleryEpicImages extracts the full image list from a cosplay page. The
// page embeds a JSON payload with an `images` UUID array (all photos, not just
// the first page); the visible <img> tags are used as a fallback.
func parseGalleryEpicImages(html string) []string {
	var best []string
	for _, m := range galleryEpicImagesRe.FindAllStringSubmatch(html, -1) {
		ids := galleryEpicUUIDRe.FindAllString(m[1], -1)
		if len(ids) > len(best) {
			best = ids
		}
	}
	var urls []string
	for _, id := range best {
		urls = append(urls, galleryEpicStatic+"/image/"+id)
	}
	if len(urls) == 0 {
		for _, m := range galleryEpicImgURLRe.FindAllStringSubmatch(html, -1) {
			if !containsStr(urls, m[1]) {
				urls = append(urls, m[1])
			}
		}
	}
	return urls
}

func pickGalleryEpicURL(ctx context.Context) (string, error) {
	first, err := Get(ctx, galleryEpicListURL(1), galleryEpicPageHeaders, 25*time.Second)
	if err != nil {
		return "", err
	}
	firstHTML := string(first.Body)
	maxPage := parseGalleryEpicMaxPage(firstHTML)

	var ids []string
	page := rand.IntN(maxPage) + 1
	if page == 1 {
		ids = parseGalleryEpicIDs(firstHTML)
	} else {
		resp, err := Get(ctx, galleryEpicListURL(page), galleryEpicPageHeaders, 25*time.Second)
		if err != nil {
			return "", err
		}
		ids = parseGalleryEpicIDs(string(resp.Body))
	}
	if len(ids) == 0 {
		ids = parseGalleryEpicIDs(firstHTML)
	}
	if len(ids) == 0 {
		return "", fmt.Errorf("galleryepic 列表解析失败")
	}

	rand.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
	reason := "图集页没有解析到图片"
	tries := len(ids)
	if tries > 3 {
		tries = 3
	}
	for _, id := range ids[:tries] {
		post, err := Get(ctx, galleryEpicPostURL(id), galleryEpicPageHeaders, 25*time.Second)
		if err != nil {
			reason = err.Error()
			continue
		}
		imgs := parseGalleryEpicImages(string(post.Body))
		if len(imgs) > 0 {
			return imgs[rand.IntN(len(imgs))], nil
		}
		reason = "图集页没有解析到图片"
	}
	return "", fmt.Errorf("galleryepic 没有可用图片（%s）", reason)
}

func galleryEpicHostOK(host string) bool {
	h := strings.ToLower(host)
	return h == "galleryepic.com" || strings.HasSuffix(h, ".galleryepic.com") ||
		h == "galleryepic.xyz" || strings.HasSuffix(h, ".galleryepic.xyz")
}
