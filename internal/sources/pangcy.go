package sources

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"time"
)

const (
	PangcyBase       = "https://pangcy.net"
	PangcyPostsURL   = PangcyBase + "/wp-json/wp/v2/posts"
	PangcyExcludeCat = 124 // 手办（宅圈子分类）；/cos 不使用该分类
	pangcyPerPage    = 20
)

var pangcyPageHeaders = map[string]string{
	"User-Agent":      BrowserUA,
	"Referer":         PangcyBase + "/",
	"Accept":          "application/json, text/plain, */*",
	"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}

var pangcyImageHeaders = map[string]string{
	"User-Agent": BrowserUA,
	"Referer":    PangcyBase + "/",
	"Accept":     "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
}

var pangcyThrottle = &throttle{min: time.Second}

type pangcyPost struct {
	Link       string `json:"link"`
	Categories []int  `json:"categories"`
	Content    struct {
		Rendered string `json:"rendered"`
	} `json:"content"`
}

var (
	pangcyImgSrcRe = regexp.MustCompile(`(?i)<img[^>]+(?:data-lazy-src|data-src|src)="([^"]+)"`)
)

func pangcyHostOK(host, path string) bool {
	h := strings.ToLower(host)
	low := strings.ToLower(path)
	if !strings.Contains(low, "/wp-content/uploads/") {
		return false
	}
	return h == "pangcy.net" || strings.HasSuffix(h, ".pangcy.net") ||
		h == "imgpanpan.vip" || strings.HasSuffix(h, ".imgpanpan.vip")
}

func parsePangcyImages(html string) []string {
	var urls []string
	for _, tag := range imgTagRe.FindAllString(html, -1) {
		match := pangcyImgSrcRe.FindStringSubmatch(tag)
		if match == nil {
			continue
		}
		raw := strings.TrimSpace(strings.ReplaceAll(match[1], "&amp;", "&"))
		if raw == "" || strings.HasPrefix(raw, "data:") {
			continue
		}
		if strings.HasPrefix(raw, "//") {
			raw = "https:" + raw
		}
		if !strings.HasPrefix(raw, "https://") && !strings.HasPrefix(raw, "http://") {
			continue
		}
		if !pangcyHostOK(Host(raw), Path(raw)) {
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

// trimJSONArray finds the start of a JSON array in a body that may carry PHP
// warning HTML in front of the JSON.
func trimJSONArray(body []byte) []byte {
	if i := bytes.IndexByte(body, '['); i > 0 {
		return body[i:]
	}
	return body
}

func fetchPangcyURL(ctx context.Context) (string, error) {
	baseParams := map[string]string{
		"per_page":           fmt.Sprintf("%d", pangcyPerPage),
		"page":               "1",
		"categories_exclude": fmt.Sprintf("%d", PangcyExcludeCat),
		"_fields":            "id,link,content,categories",
	}
	first, err := Get(ctx, WithParams(PangcyPostsURL, baseParams), pangcyPageHeaders, 25*time.Second)
	if err != nil {
		return "", err
	}
	totalPages := 1
	if v := first.Header.Get("X-WP-TotalPages"); v != "" {
		if n, err := parseIntStr(strings.TrimSpace(v)); err == nil && n > 0 {
			totalPages = n
		}
	}
	page := rand.IntN(totalPages) + 1
	resp := first
	if page != 1 {
		params := map[string]string{
			"per_page":           fmt.Sprintf("%d", pangcyPerPage),
			"page":               fmt.Sprintf("%d", page),
			"categories_exclude": fmt.Sprintf("%d", PangcyExcludeCat),
			"_fields":            "id,link,content,categories",
		}
		resp, err = Get(ctx, WithParams(PangcyPostsURL, params), pangcyPageHeaders, 25*time.Second)
		if err != nil {
			return "", err
		}
	}
	var posts []pangcyPost
	if err := json.Unmarshal(trimJSONArray(resp.Body), &posts); err != nil {
		return "", fmt.Errorf("pangcy 返回非 JSON")
	}
	if len(posts) == 0 {
		return "", fmt.Errorf("pangcy 列表为空")
	}
	var withImages []pangcyPost
	for _, p := range posts {
		if containsInt(p.Categories, PangcyExcludeCat) {
			continue
		}
		if len(parsePangcyImages(p.Content.Rendered)) > 0 {
			withImages = append(withImages, p)
		}
	}
	if len(withImages) == 0 {
		return "", fmt.Errorf("pangcy 帖子没有解析到正文图片")
	}
	chosen := withImages[rand.IntN(len(withImages))]
	imgs := parsePangcyImages(chosen.Content.Rendered)
	return imgs[rand.IntN(len(imgs))], nil
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
