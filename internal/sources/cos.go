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

	"github.com/umeabc/irohaiku-tg/internal/imageconv"
)

const (
	CosPandadiuBase = "https://www.pandadiu.com"
	CosPandadiuCat  = 30
	CosCozBase      = "https://cosz.com"
	CosCozCat       = 3
	CosCozPerPage   = 20
	CosA2cyBase     = "https://a2cy.com"
	CosA2cyCatPath  = "/acg/cos/"
)

// JKAPI bases (first is tried first, then the fallback domain).
var cosAPIBaseList = []string{"https://d-hk-01.aaapi.top", "https://jkapi.com"}

const cosAPIPath = "/api/bcy_cos"

// Weighted source list for /cos: six sources, equal weight.
var cosWeights = []WeightedSource{
	{Name: "jkapi", Weight: 1.0 / 6.0},
	{Name: "pandadiu", Weight: 1.0 / 6.0},
	{Name: "cosz", Weight: 1.0 / 6.0},
	{Name: "a2cy", Weight: 1.0 / 6.0},
	{Name: "pangcy", Weight: 1.0 / 6.0},
	{Name: "yituyu", Weight: 1.0 / 6.0},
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

var cosA2cyPageHeaders = map[string]string{
	"User-Agent":      BrowserUA,
	"Referer":         CosA2cyBase + CosA2cyCatPath,
	"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}

var cosA2cyImageHeaders = map[string]string{
	"User-Agent": BrowserUA,
	"Referer":    CosA2cyBase + "/",
	"Accept":     "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
}

// a2cy.com 的 DNS 在部分网络会返回不可达的 CDN 边缘节点，这里是实测可直连的备用 IP。
var cosA2cyIPs = []string{"159.226.227.29", "119.233.148.42"}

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
	cosPDDThrottle  = &throttle{min: time.Second}
	cosCozThrottle  = &throttle{min: time.Second}
	cosA2cyThrottle = &throttle{min: time.Second}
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

// ---------------- a2cy ----------------

var (
	cosA2cyPageRe      = regexp.MustCompile(`index_(\d+)\.html`)
	cosA2cyOldPostRe   = regexp.MustCompile(`href="(/acg/cos/cosplay/\d{4}-\d{2}-\d{2}/\d+\.html)"`)
	cosA2cyPhonePostRe = regexp.MustCompile(`href="(/phone/list/cos/\d+\.html)"`)
	cosA2cyLoadSrcRe   = regexp.MustCompile(`data-loadsrc="([^"]+)"`)
	cosA2cyDataOrigRe  = regexp.MustCompile(`data-original="([^"]+)"`)
	cosA2cySrcRe       = regexp.MustCompile(`\ssrc="([^"]+)"`)
)

func cosA2cyPageURL(page int) string {
	if page <= 1 {
		return CosA2cyBase + CosA2cyCatPath
	}
	return fmt.Sprintf("%s%sindex_%d.html", CosA2cyBase, CosA2cyCatPath, page)
}

func parseA2cyPosts(html string) []string {
	seen := map[string]bool{}
	var out []string
	for _, re := range []*regexp.Regexp{cosA2cyOldPostRe, cosA2cyPhonePostRe} {
		for _, m := range re.FindAllStringSubmatch(html, -1) {
			path := strings.ReplaceAll(m[1], "&amp;", "&")
			if seen[path] {
				continue
			}
			seen[path] = true
			out = append(out, CosA2cyBase+path)
		}
	}
	return out
}

func parseA2cyImages(html string) []string {
	start := strings.Index(html, `class="imgBox"`)
	endMarkers := []string{`class="check-ranking"`, `<!-- 猜你喜欢 -->`}
	if start == -1 {
		start = strings.Index(html, `class="cy_cosCon"`)
		endMarkers = []string{`class="cy_ranking"`, `class="cy_indexSidebar"`}
	}
	if start == -1 {
		return nil
	}
	segment := html[start:]
	end := len(segment)
	for _, marker := range endMarkers {
		if i := strings.Index(segment, marker); i != -1 && i < end {
			end = i
		}
	}
	segment = segment[:end]

	var urls []string
	for _, tag := range imgTagRe.FindAllString(segment, -1) {
		var match []string
		if m := cosA2cyLoadSrcRe.FindStringSubmatch(tag); m != nil {
			match = m
		} else if m := cosA2cyDataOrigRe.FindStringSubmatch(tag); m != nil {
			match = m
		} else if m := imgAttrDataSrcRe.FindStringSubmatch(tag); m != nil {
			match = m
		} else if m := cosA2cySrcRe.FindStringSubmatch(tag); m != nil {
			match = m
		}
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
		var u string
		switch {
		case strings.HasPrefix(raw, "https://"):
			u = raw
		case strings.HasPrefix(raw, "http://"):
			u = "https://" + strings.TrimPrefix(raw, "http://")
		case strings.HasPrefix(raw, "/"):
			u = CosA2cyBase + raw
		default:
			u = CosA2cyBase + "/" + raw
		}
		// 只使用 a2cy 本站图库（/d/file/）；部分旧文章外链图床已失效。
		host := strings.ToLower(Host(u))
		if !(host == "a2cy.com" || strings.HasSuffix(host, ".a2cy.com")) {
			continue
		}
		if !strings.HasPrefix(Path(u), "/d/file/") {
			continue
		}
		if !IsImageExt(strings.ToLower(ImageExt(u))) {
			continue
		}
		if !containsStr(urls, u) {
			urls = append(urls, u)
		}
	}
	return urls
}

func fetchCosA2cy(ctx context.Context) (string, error) {
	first, err := GetViaIPs(ctx, cosA2cyPageURL(1), cosA2cyPageHeaders, 15*time.Second, cosA2cyIPs)
	if err != nil {
		return "", err
	}
	listHTML := string(first.Body)
	maxPage := regexIntMax(cosA2cyPageRe, listHTML)
	posts := parseA2cyPosts(listHTML)
	page := rand.IntN(maxPage) + 1
	if page != 1 {
		resp, err := GetViaIPs(ctx, cosA2cyPageURL(page), cosA2cyPageHeaders, 15*time.Second, cosA2cyIPs)
		if err == nil {
			if pp := parseA2cyPosts(string(resp.Body)); len(pp) > 0 {
				posts = pp
			}
		}
	}
	if len(posts) == 0 {
		return "", fmt.Errorf("a2cy 列表解析失败")
	}
	rand.Shuffle(len(posts), func(i, j int) { posts[i], posts[j] = posts[j], posts[i] })
	tries := len(posts)
	if tries > 3 {
		tries = 3
	}
	reason := "文章没有解析到图片"
	for _, postURL := range posts[:tries] {
		post, err := GetViaIPs(ctx, postURL, cosA2cyPageHeaders, 15*time.Second, cosA2cyIPs)
		if err != nil {
			reason = err.Error()
			continue
		}
		imgs := parseA2cyImages(string(post.Body))
		if len(imgs) > 0 {
			return imgs[rand.IntN(len(imgs))], nil
		}
		reason = "文章没有解析到图片"
	}
	return "", fmt.Errorf("a2cy 没有可用图片（%s）", reason)
}

// CosSourceOrder returns the weighted /cos source order (primary first).
func CosSourceOrder() []string {
	return WeightedOrder(cosWeights)
}

// CosPickFromSource picks an image URL from one specific /cos source.
func CosPickFromSource(ctx context.Context, source, jkapiKey string) (string, error) {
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
	case "a2cy":
		cosA2cyThrottle.wait(ctx)
		imgURL, err = fetchCosA2cy(ctx)
	case "pangcy":
		pangcyThrottle.wait(ctx)
		imgURL, err = fetchPangcyURL(ctx)
	case "yituyu":
		yituyuThrottle.wait(ctx)
		imgURL, err = fetchYituyuURL(ctx, YituyuCosTag)
	case "jkapi":
		imgURL, err = fetchCosJKAPI(ctx, jkapiKey)
	default:
		err = fmt.Errorf("未知来源 %s", source)
	}
	if err == nil && imgURL == "" {
		err = fmt.Errorf("%s 未返回图片", source)
	}
	return imgURL, err
}

// CosPickImageURL picks an image URL from the weighted sources.
func CosPickImageURL(ctx context.Context, jkapiKey string) (string, error) {
	var errs []string
	for _, source := range CosSourceOrder() {
		imgURL, err := CosPickFromSource(ctx, source, jkapiKey)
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
	isA2cy := host == "a2cy.com" || strings.HasSuffix(host, ".a2cy.com")
	isYituyu := host == "yituyu.com" || strings.HasSuffix(host, ".yituyu.com")
	switch {
	case strings.HasSuffix(host, "pandadiu.com"):
		hdr = cosPDDHeaders
	case strings.HasSuffix(host, "cosz.com"):
		hdr = cosCozHeaders
	case isA2cy:
		hdr = cosA2cyImageHeaders
	case host == "pangcy.net" || strings.HasSuffix(host, ".pangcy.net") ||
		host == "imgpanpan.vip" || strings.HasSuffix(host, ".imgpanpan.vip"):
		hdr = pangcyImageHeaders
	case host == "yituyu.com" || strings.HasSuffix(host, ".yituyu.com"):
		hdr = yituyuImageHeaders
	}
	var (
		resp *HTTPResp
		err  error
	)
	switch {
	case isA2cy:
		resp, err = GetViaIPs(ctx, imgURL, hdr, 30*time.Second, cosA2cyIPs)
	case isYituyu:
		resp, err = GetSequentialViaIPs(ctx, imgURL, hdr, 20*time.Second, 6)
	default:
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
		base = fmt.Sprintf("cos_%d.%s", time.Now().Unix(), ext)
	}
	data, base = imageconv.Normalize(data, base)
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
