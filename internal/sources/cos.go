package sources

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	CosPandadiuBase = "https://www.pandadiu.com"
	CosPandadiuCat  = 30
	CosCozBase      = "https://cosz.com"
	CosCozCat       = 3
	CosCozPerPage   = 20
)

// JKAPI bases (first is tried first, then the fallback domain).
var cosAPIBaseList = []string{"https://d-hk-01.aaapi.top", "https://jkapi.com"}

const cosAPIPath = "/api/bcy_cos"

// Weighted source list for /cos, matching the Python implementation.
var cosWeights = []WeightedSource{
	{Name: "jkapi", Weight: 0.50},
	{Name: "pandadiu", Weight: 0.25},
	{Name: "cosz", Weight: 0.25},
}

// WeightedSource is one entry of a weighted random pick.
type WeightedSource struct {
	Name   string
	Weight float64
}

// WeightedOrder returns an order drawn without replacement according to weight.
// The first element is the primary source; the rest are fallbacks.
func WeightedOrder(ws []WeightedSource) []string {
	remaining := make([]WeightedSource, len(ws))
	copy(remaining, ws)
	var order []string
	for len(remaining) > 0 {
		total := 0.0
		for _, s := range remaining {
			total += s.Weight
		}
		r := rand.Float64() * total
		acc := 0.0
		chosen := remaining[len(remaining)-1].Name
		for _, s := range remaining {
			acc += s.Weight
			if r < acc {
				chosen = s.Name
				break
			}
		}
		order = append(order, chosen)
		next := remaining[:0]
		for _, s := range remaining {
			if s.Name != chosen {
				next = append(next, s)
			}
		}
		remaining = next
	}
	return order
}

var cosPDDHeaders = map[string]string{
	"User-Agent":      BrowserUA,
	"Referer":         CosPandadiuBase + "/",
	"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}

var cosCozHeaders = map[string]string{
	"User-Agent":      BrowserUA,
	"Referer":         CosCozBase + "/",
	"Accept":          "application/json, text/plain, */*",
	"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}

var cosAPIHeaders = map[string]string{
	"User-Agent": BotUA,
	"Accept":     "application/json",
}

type throttle struct {
	mu   sync.Mutex
	last time.Time
	min  time.Duration
}

func (t *throttle) wait(ctx context.Context) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if wait := t.min - time.Since(t.last); wait > 0 {
		Sleep(ctx, wait)
	}
	t.last = time.Now()
}

var (
	cosPDDThrottle = &throttle{min: time.Second}
	cosCozThrottle = &throttle{min: time.Second}
)

func cosJKAPIURL(ctx context.Context, base, key string) (string, error) {
	resp, err := Get(ctx, WithParams(base+cosAPIPath, map[string]string{"type": "json", "apiKey": key}), cosAPIHeaders, 25*time.Second)
	if err != nil {
		return "", err
	}
	var data map[string]any
	if err := json.Unmarshal(resp.Body, &data); err != nil {
		return "", fmt.Errorf("%s: 返回非 JSON", base)
	}
	if s, ok := data["content"].(string); ok {
		s = strings.TrimSpace(s)
		if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
			return s, nil
		}
	}
	msg := "未返回图片地址"
	if v, ok := data["msg"].(string); ok && v != "" {
		msg = v
	} else if v, ok := data["message"].(string); ok && v != "" {
		msg = v
	} else if v, ok := data["error"].(string); ok && v != "" {
		msg = v
	}
	return "", fmt.Errorf("%s: %s", base, msg)
}

func fetchCosJKAPI(ctx context.Context, key string) (string, error) {
	if key == "" {
		return "", fmt.Errorf("未配置 JKAPI_KEY")
	}
	var errs []string
	for _, base := range cosAPIBaseList {
		img, err := cosJKAPIURL(ctx, base, key)
		if err == nil {
			return img, nil
		}
		errs = append(errs, err.Error())
	}
	if len(errs) == 0 {
		return "", fmt.Errorf("没有可用的接口")
	}
	return "", fmt.Errorf("%s", strings.Join(errs, "；"))
}

var (
	pandadiuPostRe  = regexp.MustCompile(`href="(/show-\d+-\d+-1\.html)"`)
	pandadiuPageRe  = regexp.MustCompile(`list-30-(\d+)\.html`)
	pandadiuBlockRe = regexp.MustCompile(`(?s)<div class="con">(.*?)</div>\s*<div class="footer">`)
	pandadiuImgRe   = regexp.MustCompile(`<img[^>]+src="([^"]+)"`)
)

func parsePandadiuPosts(html string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range pandadiuPostRe.FindAllStringSubmatch(html, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}

func parsePandadiuImages(html string) []string {
	block := pandadiuBlockRe.FindStringSubmatch(html)
	if block == nil {
		return nil
	}
	var imgs []string
	for _, m := range pandadiuImgRe.FindAllStringSubmatch(block[1], -1) {
		src := m[1]
		if !strings.Contains(src, "/uploadfile/") {
			continue
		}
		var u string
		switch {
		case strings.HasPrefix(src, "http"):
			u = src
		case strings.HasPrefix(src, "/"):
			u = CosPandadiuBase + src
		default:
			u = CosPandadiuBase + "/" + src
		}
		if !containsStr(imgs, u) {
			imgs = append(imgs, u)
		}
	}
	return imgs
}

func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func fetchCosPandadiu(ctx context.Context) (string, error) {
	listResp, err := Get(ctx, fmt.Sprintf("%s/list-%d-1.html", CosPandadiuBase, CosPandadiuCat), cosPDDHeaders, 20*time.Second)
	if err != nil {
		return "", err
	}
	listHTML := string(listResp.Body)
	posts := parsePandadiuPosts(listHTML)
	if len(posts) == 0 {
		return "", fmt.Errorf("pandadiu 列表解析失败")
	}
	maxPage := 1
	for _, m := range pandadiuPageRe.FindAllStringSubmatch(listHTML, -1) {
		if n, err := parseIntStr(m[1]); err == nil && n > maxPage {
			maxPage = n
		}
	}
	page := rand.IntN(maxPage) + 1
	if page != 1 {
		resp, err := Get(ctx, fmt.Sprintf("%s/list-%d-%d.html", CosPandadiuBase, CosPandadiuCat, page), cosPDDHeaders, 20*time.Second)
		if err == nil {
			if pp := parsePandadiuPosts(string(resp.Body)); len(pp) > 0 {
				posts = pp
			}
		}
	}
	postPath := posts[rand.IntN(len(posts))]
	postURL := CosPandadiuBase + postPath
	postResp, err := Get(ctx, postURL, cosPDDHeaders, 20*time.Second)
	if err != nil {
		return "", err
	}
	imgs := parsePandadiuImages(string(postResp.Body))
	if len(imgs) == 0 {
		return "", fmt.Errorf("pandadiu 帖子没有可解析的图片: %s", postURL)
	}
	return imgs[rand.IntN(len(imgs))], nil
}

var coszImgRe = regexp.MustCompile(`<img[^>]+src="([^"]+)"`)

func parseCoszImages(content string) []string {
	var imgs []string
	for _, m := range coszImgRe.FindAllStringSubmatch(content, -1) {
		src := strings.ReplaceAll(m[1], "&amp;", "&")
		if !strings.Contains(src, "/wp-content/uploads/") || strings.Contains(src, "/thumb/") {
			continue
		}
		if strings.HasPrefix(src, "//") {
			src = "https:" + src
		}
		if !containsStr(imgs, src) {
			imgs = append(imgs, src)
		}
	}
	return imgs
}

type wpPost struct {
	Content struct {
		Rendered string `json:"rendered"`
	} `json:"content"`
}

func fetchCosCoz(ctx context.Context) (string, error) {
	baseParams := map[string]string{
		"categories": fmt.Sprintf("%d", CosCozCat),
		"per_page":   fmt.Sprintf("%d", CosCozPerPage),
		"page":       "1",
		"_fields":    "id,link,title,content",
	}
	firstResp, err := Get(ctx, WithParams(CoszPostsURL(), baseParams), cosCozHeaders, 25*time.Second)
	if err != nil {
		return "", err
	}
	totalPages := 1
	if v := firstResp.Header.Get("X-WP-TotalPages"); v != "" {
		if n, err := parseIntStr(strings.TrimSpace(v)); err == nil && n > 0 {
			totalPages = n
		}
	}
	page := rand.IntN(totalPages) + 1
	resp := firstResp
	if page != 1 {
		resp, err = Get(ctx, WithParams(CoszPostsURL(), map[string]string{
			"categories": fmt.Sprintf("%d", CosCozCat),
			"per_page":   fmt.Sprintf("%d", CosCozPerPage),
			"page":       fmt.Sprintf("%d", page),
			"_fields":    "id,link,title,content",
		}), cosCozHeaders, 25*time.Second)
		if err != nil {
			return "", err
		}
	}
	var posts []wpPost
	if err := json.Unmarshal(resp.Body, &posts); err != nil {
		return "", fmt.Errorf("cosz 返回非 JSON")
	}
	var withImages []wpPost
	for _, p := range posts {
		if len(parseCoszImages(p.Content.Rendered)) > 0 {
			withImages = append(withImages, p)
		}
	}
	if len(posts) == 0 {
		return "", fmt.Errorf("cosz 列表为空")
	}
	if len(withImages) == 0 {
		return "", fmt.Errorf("cosz 帖子没有解析到正文图片")
	}
	chosen := withImages[rand.IntN(len(withImages))]
	imgs := parseCoszImages(chosen.Content.Rendered)
	return imgs[rand.IntN(len(imgs))], nil
}

// CoszPostsURL returns the WP REST posts endpoint (variable to ease testing).
var CoszPostsURL = func() string { return CosCozBase + "/wp-json/wp/v2/posts" }

// CosPickImageURL picks an image URL from the three weighted sources.
func CosPickImageURL(ctx context.Context, jkapiKey string) (string, error) {
	var errs []string
	for _, source := range WeightedOrder(cosWeights) {
		var (
			imgURL string
			err    error
		)
		switch source {
		case "pandadiu":
			cosPDDThrottle.wait(ctx)
			imgURL, err = fetchCosPandadiu(ctx)
		case "cosz":
			cosCozThrottle.wait(ctx)
			imgURL, err = fetchCosCoz(ctx)
		default:
			imgURL, err = fetchCosJKAPI(ctx, jkapiKey)
		}
		if err == nil && imgURL != "" {
			return imgURL, nil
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

var cosNameRe = regexp.MustCompile(`^[\w.\-]+$`)

// CosDownload downloads a /cos image into memory.
func CosDownload(ctx context.Context, imgURL string) (string, []byte, error) {
	host := Host(imgURL)
	hdr := map[string]string{"User-Agent": BotUA, "Referer": "https://jkapi.com/"}
	switch {
	case strings.HasSuffix(host, "pandadiu.com"):
		hdr = cosPDDHeaders
	case strings.HasSuffix(host, "cosz.com"):
		hdr = cosCozHeaders
	}
	resp, err := Get(ctx, imgURL, hdr, 60*time.Second)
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
		base = fmt.Sprintf("cos_%d.%s", time.Now().Unix(), ext)
	}
	return base, data, nil
}

// parseIntStr parses a non-negative integer.
func parseIntStr(s string) (int, error) {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("invalid int")
		}
		n = n*10 + int(r-'0')
	}
	if s == "" {
		return 0, fmt.Errorf("empty")
	}
	return n, nil
}
