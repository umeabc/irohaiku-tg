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

	"github.com/umeabc/irohaiku-tg/internal/imageconv"
)

const (
	GirlAtlasBase    = "https://www.girl-atlas.com"
	GirlAtlasListURL = GirlAtlasBase + "/daily-updates"
	DanryokuBase     = "https://danryoku.com"
	MisskonBase      = "https://misskon.com"
	MisskonPostsURL  = MisskonBase + "/wp-json/wp/v2/posts"
	CoserLabBase     = "https://coserlab.io"
	CoserLabPostsURL = CoserLabBase + "/wp-json/wp/v2/posts"

	saojiMaxPageTries     = 3
	saojiMaxAtlasAlbums   = 4
	saojiMaxDanryokuPosts = 6
)

var danryokuCategoryPaths = []string{
	"/category/cosplay/",
	"/category/country/japan/",
	"/category/country/china/",
	"/category/country/korea/",
	"/category/country/taiwan/",
}

// Source weights for /saoji: five sources, equal weight.
var saojiWeights = []WeightedSource{
	{Name: "coserlab", Weight: 0.2},
	{Name: "misskon", Weight: 0.2},
	{Name: "girlatlas", Weight: 0.2},
	{Name: "danryoku", Weight: 0.2},
	{Name: "galleryepic", Weight: 0.2},
}

var girlAtlasPageHeaders = map[string]string{
	"User-Agent":      BrowserUA,
	"Referer":         GirlAtlasBase + "/",
	"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}

var girlAtlasImageHeaders = map[string]string{
	"User-Agent": BrowserUA,
	"Referer":    GirlAtlasBase + "/",
	"Accept":     "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
}

var danryokuPageHeaders = map[string]string{
	"User-Agent":      BrowserUA,
	"Referer":         DanryokuBase + "/",
	"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}

var danryokuImageHeaders = map[string]string{
	"User-Agent": BrowserUA,
	"Referer":    DanryokuBase + "/",
	"Accept":     "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
}

var misskonPageHeaders = map[string]string{
	"User-Agent":      BrowserUA,
	"Referer":         MisskonBase + "/",
	"Accept":          "application/json, text/plain, */*",
	"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}

var misskonImageHeaders = map[string]string{
	"User-Agent": BrowserUA,
	"Referer":    MisskonBase + "/",
	"Accept":     "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
}

var coserLabPageHeaders = map[string]string{
	"User-Agent":      BrowserUA,
	"Referer":         CoserLabBase + "/",
	"Accept":          "application/json, text/plain, */*",
	"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}

var coserLabImageHeaders = map[string]string{
	"User-Agent": BrowserUA,
	"Referer":    CoserLabBase + "/",
	"Accept":     "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
}

var saojiThrottle = &throttle{min: time.Second}

// ---------------- regexes ----------------

var (
	atlasAlbumRe = regexp.MustCompile(`album\?id=([0-9a-f]{24})`)
	atlasImageRe = regexp.MustCompile(`data-src="([^"]+)"`)

	danryokuMaxPageRe = regexp.MustCompile(`/page/(\d+)/`)
	danryokuPostRe    = regexp.MustCompile(`(?s)<h2[^>]*class="[^"]*gb-headline[^"]*"[^>]*>\s*<a[^>]+href="([^"]+)"`)

	imgTagRe         = regexp.MustCompile(`(?i)<img[^>]*>`)
	imgAttrLazyRe    = regexp.MustCompile(`data-lazy-src="([^"]+)"`)
	imgAttrDataSrcRe = regexp.MustCompile(`data-src="([^"]+)"`)
	imgAttrHTTPSrcRe = regexp.MustCompile(`src="(https://[^"]+)"`)
)

func regexIntMax(re *regexp.Regexp, s string) int {
	max := 1
	for _, m := range re.FindAllStringSubmatch(s, -1) {
		if n, err := parseIntStr(m[1]); err == nil && n > max {
			max = n
		}
	}
	return max
}

// ---------------- Girl Atlas ----------------

func parseAtlasAlbums(html string) []string {
	var albums []string
	for _, m := range atlasAlbumRe.FindAllStringSubmatch(html, -1) {
		u := fmt.Sprintf("%s/album?id=%s", GirlAtlasBase, m[1])
		if !containsStr(albums, u) {
			albums = append(albums, u)
		}
	}
	return albums
}

func parseAtlasImages(html string) []string {
	var urls []string
	for _, m := range atlasImageRe.FindAllStringSubmatch(html, -1) {
		raw := strings.TrimSpace(strings.ReplaceAll(m[1], "&amp;", "&"))
		if !strings.Contains(raw, "/static/albums/") {
			continue
		}
		base, suffix, _ := strings.Cut(raw, "!")
		if suffix == "sml" {
			raw = base + "!lrg"
		} else if suffix != "lrg" {
			continue
		}
		if !strings.HasPrefix(raw, "https://") {
			raw = GirlAtlasBase + raw
		}
		path := Path(raw)
		name := path
		if i := strings.LastIndex(path, "/"); i >= 0 {
			name = path[i+1:]
		}
		if i := strings.Index(name, "!"); i >= 0 {
			name = name[:i]
		}
		if !IsImageExt(strings.ToLower(ImageExt(name))) {
			continue
		}
		if !containsStr(urls, raw) {
			urls = append(urls, raw)
		}
	}
	return urls
}

func pickGirlAtlasURL(ctx context.Context) (string, error) {
	listing, err := Get(ctx, GirlAtlasListURL, girlAtlasPageHeaders, 25*time.Second)
	if err != nil {
		return "", err
	}
	albums := parseAtlasAlbums(string(listing.Body))
	if len(albums) == 0 {
		return "", fmt.Errorf("列表页没有解析到相册")
	}
	rand.Shuffle(len(albums), func(i, j int) { albums[i], albums[j] = albums[j], albums[i] })
	if len(albums) > saojiMaxAtlasAlbums {
		albums = albums[:saojiMaxAtlasAlbums]
	}
	for _, album := range albums {
		page, err := Get(ctx, album, girlAtlasPageHeaders, 25*time.Second)
		if err != nil {
			return "", err
		}
		images := parseAtlasImages(string(page.Body))
		if len(images) == 0 {
			continue
		}
		return images[rand.IntN(len(images))], nil
	}
	return "", fmt.Errorf("相册页没有解析到图片")
}

// ---------------- Danryoku ----------------

func parseDanryokuPosts(html string) []string {
	var links []string
	for _, m := range danryokuPostRe.FindAllStringSubmatch(html, -1) {
		href := strings.TrimSpace(strings.ReplaceAll(m[1], "&amp;", "&"))
		if !strings.HasPrefix(href, DanryokuBase+"/") {
			continue
		}
		if strings.Contains(href, "/category/") || strings.Contains(href, "/tag/") || strings.Contains(href, "/page/") {
			continue
		}
		if !containsStr(links, href) {
			links = append(links, href)
		}
	}
	return links
}

func parseDanryokuImages(html string) []string {
	start := strings.Index(html, `id="post-content"`)
	if start == -1 {
		start = strings.Index(html, `class="gb-container gb-container-9d453962 entry-content`)
	}
	if start == -1 {
		return nil
	}
	end := -1
	for _, marker := range []string{`id="tag"`, `id="related-post"`, "</article>"} {
		if idx := strings.Index(html[start:], marker); idx != -1 {
			end = start + idx
			break
		}
	}
	segment := html[start:]
	if end != -1 {
		segment = html[start:end]
	}
	var urls []string
	for _, tag := range imgTagRe.FindAllString(segment, -1) {
		var match []string
		if m := imgAttrLazyRe.FindStringSubmatch(tag); m != nil {
			match = m
		} else if m := imgAttrDataSrcRe.FindStringSubmatch(tag); m != nil {
			match = m
		} else if m := imgAttrHTTPSrcRe.FindStringSubmatch(tag); m != nil {
			match = m
		}
		if match == nil {
			continue
		}
		url := strings.TrimSpace(strings.ReplaceAll(match[1], "&amp;", "&"))
		if strings.HasPrefix(url, "//") {
			url = "https:" + url
		}
		if !strings.HasPrefix(url, "https://") {
			continue
		}
		if !IsImageExt(strings.ToLower(ImageExt(url))) {
			continue
		}
		if !containsStr(urls, url) {
			urls = append(urls, url)
		}
	}
	return urls
}

func pickDanryokuURL(ctx context.Context) (string, error) {
	path := danryokuCategoryPaths[rand.IntN(len(danryokuCategoryPaths))]
	first, err := Get(ctx, DanryokuBase+path, danryokuPageHeaders, 25*time.Second)
	if err != nil {
		return "", err
	}
	maxPage := regexIntMax(danryokuMaxPageRe, string(first.Body))
	reason := "没有找到可用的图片"
	for try := 0; try < saojiMaxPageTries; try++ {
		page := rand.IntN(maxPage) + 1
		listing := string(first.Body)
		if page != 1 {
			resp, err := Get(ctx, fmt.Sprintf("%s%spage/%d/", DanryokuBase, path, page), danryokuPageHeaders, 25*time.Second)
			if err != nil {
				return "", err
			}
			listing = string(resp.Body)
		}
		links := parseDanryokuPosts(listing)
		rand.Shuffle(len(links), func(i, j int) { links[i], links[j] = links[j], links[i] })
		if len(links) > saojiMaxDanryokuPosts {
			links = links[:saojiMaxDanryokuPosts]
		}
		for _, link := range links {
			post, err := Get(ctx, link, danryokuPageHeaders, 25*time.Second)
			if err != nil {
				return "", err
			}
			images := parseDanryokuImages(string(post.Body))
			if len(images) > 0 {
				return images[rand.IntN(len(images))], nil
			}
			reason = "文章没有解析到正文图片"
		}
	}
	return "", fmt.Errorf("没有找到可用的图片（%s）", reason)
}

// ---------------- MissKON ----------------

func misskonHostOK(host, path string) bool {
	h := strings.ToLower(host)
	switch {
	case h == "misskon.com" || strings.HasSuffix(h, ".misskon.com") ||
		h == "mrcong.com" || strings.HasSuffix(h, ".mrcong.com"):
		low := strings.ToLower(path)
		return strings.Contains(low, "/uploads/") || strings.Contains(low, "/images/") || strings.Contains(low, "/media/")
	case strings.HasSuffix(h, ".bp.blogspot.com"):
		return true
	}
	return false
}

func parseMisskonImages(html string) []string {
	var urls []string
	for _, tag := range imgTagRe.FindAllString(html, -1) {
		var match []string
		if m := imgAttrLazyRe.FindStringSubmatch(tag); m != nil {
			match = m
		} else if m := imgAttrDataSrcRe.FindStringSubmatch(tag); m != nil {
			match = m
		} else if m := imgAttrHTTPSrcRe.FindStringSubmatch(tag); m != nil {
			match = m
		}
		if match == nil {
			continue
		}
		url := strings.TrimSpace(strings.ReplaceAll(match[1], "&amp;", "&"))
		if !strings.HasPrefix(url, "https://") {
			continue
		}
		if !misskonHostOK(Host(url), Path(url)) {
			continue
		}
		if !IsImageExt(strings.ToLower(ImageExt(url))) {
			continue
		}
		if !containsStr(urls, url) {
			urls = append(urls, url)
		}
	}
	return urls
}

func pickMisskonURL(ctx context.Context) (string, error) {
	baseParams := map[string]string{
		"per_page": "20",
		"page":     "1",
		"_fields":  "id,link,content",
	}
	first, err := Get(ctx, WithParams(MisskonPostsURL, baseParams), misskonPageHeaders, 25*time.Second)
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
			"per_page": "20",
			"page":     fmt.Sprintf("%d", page),
			"_fields":  "id,link,content",
		}
		resp, err = Get(ctx, WithParams(MisskonPostsURL, params), misskonPageHeaders, 25*time.Second)
		if err != nil {
			return "", err
		}
	}
	var posts []wpPost
	if err := json.Unmarshal(resp.Body, &posts); err != nil {
		return "", fmt.Errorf("misskon 返回非 JSON")
	}
	if len(posts) == 0 {
		return "", fmt.Errorf("misskon 列表为空")
	}
	var withImages []wpPost
	for _, p := range posts {
		if len(parseMisskonImages(p.Content.Rendered)) > 0 {
			withImages = append(withImages, p)
		}
	}
	if len(withImages) == 0 {
		return "", fmt.Errorf("misskon 帖子没有解析到正文图片")
	}
	chosen := withImages[rand.IntN(len(withImages))]
	imgs := parseMisskonImages(chosen.Content.Rendered)
	return imgs[rand.IntN(len(imgs))], nil
}

// ---------------- CoserLab ----------------

func coserLabHostOK(host string) bool {
	h := strings.ToLower(host)
	return h == "nian.nz" || strings.HasSuffix(h, ".nian.nz") ||
		h == "coserlab.io" || strings.HasSuffix(h, ".coserlab.io")
}

func parseCoserLabImages(html string) []string {
	var urls []string
	for _, tag := range imgTagRe.FindAllString(html, -1) {
		var match []string
		if m := imgAttrLazyRe.FindStringSubmatch(tag); m != nil {
			match = m
		} else if m := imgAttrDataSrcRe.FindStringSubmatch(tag); m != nil {
			match = m
		} else if m := imgAttrHTTPSrcRe.FindStringSubmatch(tag); m != nil {
			match = m
		}
		if match == nil {
			continue
		}
		url := strings.TrimSpace(strings.ReplaceAll(match[1], "&amp;", "&"))
		if strings.HasPrefix(url, "//") {
			url = "https:" + url
		}
		if !strings.HasPrefix(url, "https://") {
			continue
		}
		if !coserLabHostOK(Host(url)) {
			continue
		}
		if !strings.Contains(strings.ToLower(Path(url)), "/wp-content/") {
			continue
		}
		if !IsImageExt(strings.ToLower(ImageExt(url))) {
			continue
		}
		if !containsStr(urls, url) {
			urls = append(urls, url)
		}
	}
	return urls
}

func pickCoserLabURL(ctx context.Context) (string, error) {
	baseParams := map[string]string{
		"per_page": "20",
		"page":     "1",
		"_fields":  "id,link,content",
	}
	first, err := Get(ctx, WithParams(CoserLabPostsURL, baseParams), coserLabPageHeaders, 25*time.Second)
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
			"per_page": "20",
			"page":     fmt.Sprintf("%d", page),
			"_fields":  "id,link,content",
		}
		resp, err = Get(ctx, WithParams(CoserLabPostsURL, params), coserLabPageHeaders, 25*time.Second)
		if err != nil {
			return "", err
		}
	}
	var posts []wpPost
	if err := json.Unmarshal(resp.Body, &posts); err != nil {
		return "", fmt.Errorf("coserlab 返回非 JSON")
	}
	if len(posts) == 0 {
		return "", fmt.Errorf("coserlab 列表为空")
	}
	var withImages []wpPost
	for _, p := range posts {
		if len(parseCoserLabImages(p.Content.Rendered)) > 0 {
			withImages = append(withImages, p)
		}
	}
	if len(withImages) == 0 {
		return "", fmt.Errorf("coserlab 帖子没有解析到正文图片")
	}
	chosen := withImages[rand.IntN(len(withImages))]
	imgs := parseCoserLabImages(chosen.Content.Rendered)
	return imgs[rand.IntN(len(imgs))], nil
}

// ---------------- dispatch ----------------

// SaojiPickImageURL picks an image URL using the weighted sources.
// SaojiSourceOrder returns the weighted /saoji source order (primary first).
func SaojiSourceOrder() []string {
	return WeightedOrder(saojiWeights)
}

// SaojiPickFromSource picks an image URL from one specific /saoji source.
func SaojiPickFromSource(ctx context.Context, source string) (string, error) {
	saojiThrottle.wait(ctx)
	var (
		imgURL string
		err    error
	)
	switch source {
	case "danryoku":
		imgURL, err = pickDanryokuURL(ctx)
	case "misskon":
		imgURL, err = pickMisskonURL(ctx)
	case "coserlab":
		imgURL, err = pickCoserLabURL(ctx)
	case "galleryepic":
		galleryEpicThrottle.wait(ctx)
		imgURL, err = pickGalleryEpicURL(ctx)
	case "girlatlas":
		imgURL, err = pickGirlAtlasURL(ctx)
	default:
		err = fmt.Errorf("未知来源 %s", source)
	}
	if err == nil && imgURL == "" {
		err = fmt.Errorf("%s 未返回图片", source)
	}
	return imgURL, err
}

func SaojiPickImageURL(ctx context.Context) (string, error) {
	var errs []string
	for _, source := range SaojiSourceOrder() {
		imgURL, err := SaojiPickFromSource(ctx, source)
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

func saojiImageHeaders(imgURL string) map[string]string {
	host := Host(imgURL)
	switch {
	case strings.HasSuffix(host, "girl-atlas.com"):
		return girlAtlasImageHeaders
	case strings.HasSuffix(host, "danryoku.com"):
		return danryokuImageHeaders
	case strings.HasSuffix(host, "misskon.com"), strings.HasSuffix(host, "mrcong.com"), strings.HasSuffix(host, "blogspot.com"):
		return misskonImageHeaders
	case coserLabHostOK(host):
		return coserLabImageHeaders
	case galleryEpicHostOK(host):
		return galleryEpicImageHeaders
	default:
		return map[string]string{"User-Agent": BrowserUA}
	}
}

// SaojiDownload downloads a /saoji image into memory.
func SaojiDownload(ctx context.Context, imgURL string) (string, []byte, error) {
	resp, err := Get(ctx, imgURL, saojiImageHeaders(imgURL), 60*time.Second)
	if err != nil {
		return "", nil, err
	}
	data := resp.Body
	if len(data) < 128 {
		return "", nil, fmt.Errorf("图片下载失败（内容为空）")
	}
	path := Path(imgURL)
	name := path
	if i := strings.LastIndex(path, "/"); i >= 0 {
		name = path[i+1:]
	}
	if i := strings.Index(name, "!"); i >= 0 {
		name = name[:i]
	}
	ext := strings.ToLower(ImageExt(name))
	if !IsImageExt(ext) {
		ext = "jpg"
	}
	if detected := detectImageExt(data); detected != "" {
		ext = detected
	}
	if !cosNameRe.MatchString(name) || !strings.Contains(name, ".") {
		name = fmt.Sprintf("saoji_%d.%s", time.Now().Unix(), ext)
	}
	data, name = imageconv.Normalize(data, name)
	return name, data, nil
}

// detectImageExt sniffs the image format from its magic bytes.
func detectImageExt(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff}):
		return "jpg"
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "png"
	case bytes.HasPrefix(data, []byte("GIF8")):
		return "gif"
	case len(data) >= 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "webp"
	case len(data) >= 16 && string(data[4:8]) == "ftyp":
		head := string(data[8:min(len(data), 64)])
		if strings.Contains(head, "avif") || strings.Contains(head, "avis") {
			return "avif"
		}
	}
	return ""
}
