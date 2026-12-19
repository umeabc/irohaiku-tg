package sources

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"time"

	"github.com/umeabc/irohaiku-tg/internal/imageconv"
)

const (
	JkCoszCat      = 4
	JkrsBase       = "https://www.jk.rs"
	JkrsExcludeCat = 2
	jkPerPage      = 20
)

var jkCoszHeaders = map[string]string{
	"User-Agent":      BrowserUA,
	"Referer":         CosCozBase + "/",
	"Accept":          "application/json, text/plain, */*",
	"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}

var jkrsHeaders = map[string]string{
	"User-Agent":      BrowserUA,
	"Referer":         JkrsBase + "/",
	"Accept":          "application/json, text/plain, */*",
	"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}

var jkThrottle = &throttle{min: time.Second}

// Weighted source list for /jk: three sources, equal weight.
var jkWeights = []WeightedSource{
	{Name: "cosz", Weight: 1.0 / 3.0},
	{Name: "jkrs", Weight: 1.0 / 3.0},
	{Name: "yituyu", Weight: 1.0 / 3.0},
}

var jkImgRe = regexp.MustCompile(`<img[^>]+src="([^"]+)"`)

func parseJkImages(content string) []string {
	var imgs []string
	for _, m := range jkImgRe.FindAllStringSubmatch(content, -1) {
		src := strings.ReplaceAll(m[1], "&amp;", "&")
		if strings.HasPrefix(src, "//") {
			src = "https:" + src
		}
		if !strings.HasPrefix(src, "http://") && !strings.HasPrefix(src, "https://") {
			continue
		}
		ext := strings.ToLower(ImageExt(src))
		if !IsImageExt(ext) {
			continue
		}
		if strings.Contains(src, "/thumb/") || strings.Contains(src, "/themes/") || strings.Contains(src, "/plugins/") {
			continue
		}
		if !containsStr(imgs, src) {
			imgs = append(imgs, src)
		}
	}
	return imgs
}

func jkFetchWP(ctx context.Context, base string, headers map[string]string, baseParams map[string]string) (string, error) {
	params := map[string]string{"per_page": fmt.Sprintf("%d", jkPerPage), "page": "1", "_fields": "id,link,title,content"}
	for k, v := range baseParams {
		params[k] = v
	}
	postsURL := base + "/wp-json/wp/v2/posts"
	first, err := Get(ctx, WithParams(postsURL, params), headers, 25*time.Second)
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
		params["page"] = fmt.Sprintf("%d", page)
		resp, err = Get(ctx, WithParams(postsURL, params), headers, 25*time.Second)
		if err != nil {
			return "", err
		}
	}
	var posts []wpPost
	if err := json.Unmarshal(resp.Body, &posts); err != nil {
		return "", fmt.Errorf("WP REST 返回非 JSON")
	}
	if len(posts) == 0 {
		return "", fmt.Errorf("分类列表为空")
	}
	var withImages []wpPost
	for _, p := range posts {
		if len(parseJkImages(p.Content.Rendered)) > 0 {
			withImages = append(withImages, p)
		}
	}
	if len(withImages) == 0 {
		return "", fmt.Errorf("帖子没有解析到正文图片")
	}
	chosen := withImages[rand.IntN(len(withImages))]
	imgs := parseJkImages(chosen.Content.Rendered)
	return imgs[rand.IntN(len(imgs))], nil
}

// JkSourceOrder returns the weighted /jk source order (primary first).
func JkSourceOrder() []string {
	return WeightedOrder(jkWeights)
}

// JkPickFromSource picks an image URL from one specific /jk source.
func JkPickFromSource(ctx context.Context, source string) (string, error) {
	jkThrottle.wait(ctx)
	var (
		img string
		err error
	)
	switch source {
	case "cosz":
		img, err = jkFetchWP(ctx, CosCozBase, jkCoszHeaders, map[string]string{"categories": fmt.Sprintf("%d", JkCoszCat)})
	case "yituyu":
		img, err = fetchYituyuURL(ctx, YituyuJkTag)
	case "jkrs":
		img, err = jkFetchWP(ctx, JkrsBase, jkrsHeaders, map[string]string{"categories_exclude": fmt.Sprintf("%d", JkrsExcludeCat)})
	default:
		err = fmt.Errorf("未知来源 %s", source)
	}
	if err == nil && img == "" {
		err = fmt.Errorf("%s 未返回图片", source)
	}
	return img, err
}

// JkPickImageURL picks an image URL from the weighted /jk sources.
func JkPickImageURL(ctx context.Context) (string, error) {
	var errs []string
	for _, source := range JkSourceOrder() {
		img, err := JkPickFromSource(ctx, source)
		if err == nil && img != "" {
			return img, nil
		}
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", source, err))
		}
	}
	if len(errs) == 0 {
		return "", fmt.Errorf("所有来源均失败")
	}
	return "", fmt.Errorf("%s", strings.Join(errs, "；"))
}

// JkDownload downloads a /jk image into memory.
func JkDownload(ctx context.Context, imgURL string) (string, []byte, error) {
	host := Host(imgURL)
	var hdr map[string]string
	switch {
	case strings.HasSuffix(host, "cosz.com"):
		hdr = jkCoszHeaders
	case strings.HasSuffix(host, "jk.rs"):
		hdr = jkrsHeaders
	case host == "yituyu.com" || strings.HasSuffix(host, ".yituyu.com"):
		hdr = yituyuImageHeaders
	default:
		hdr = map[string]string{"User-Agent": BrowserUA, "Referer": JkrsBase + "/"}
	}
	var (
		resp *HTTPResp
		err  error
	)
	if host == "yituyu.com" || strings.HasSuffix(host, ".yituyu.com") {
		resp, err = GetSequentialViaIPs(ctx, imgURL, hdr, 20*time.Second, 6)
	} else {
		resp, err = Get(ctx, imgURL, hdr, 60*time.Second)
	}
	if err != nil {
		return "", nil, err
	}
	data := resp.Body
	if len(data) < 128 {
		return "", nil, fmt.Errorf("图片下载失败（内容为空）")
	}
	ext := strings.ToLower(ImageExt(imgURL))
	if !IsImageExt(ext) {
		ext = "jpg"
	}
	path := Path(imgURL)
	base := path
	if i := strings.LastIndex(path, "/"); i >= 0 {
		base = path[i+1:]
	}
	if !cosNameRe.MatchString(base) || !strings.Contains(base, ".") {
		base = fmt.Sprintf("jk_%d.%s", time.Now().Unix(), ext)
	}
	data, base = imageconv.Normalize(data, base)
	return base, data, nil
}
