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
	PixibbHub        = "https://hub.pixibb.com"
	PixibbAlbumsURL  = PixibbHub + "/albums/"
	GirlAtlasBase    = "https://www.girl-atlas.com"
	GirlAtlasListURL = GirlAtlasBase + "/daily-updates"
	DanryokuBase     = "https://danryoku.com"

	saojiMaxPageTries     = 3
	saojiMaxPostTries     = 8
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

var saojiWeights = []WeightedSource{
	{Name: "pixibb", Weight: 0.25},
	{Name: "girlatlas", Weight: 0.25},
	{Name: "danryoku", Weight: 0.50},
}

var saojiExcludeCategories = map[string]bool{
	"ai-lookbook": true, "almost-real": true, "anime": true, "toon-girls": true,
}

var saojiAITags = map[string]bool{
	"ai": true, "ai-art": true, "ai-girl": true, "aigirl": true,
	"ai-generated": true, "ai-enhanced": true, "midjourney": true, "stable-diffusion": true,
}

var pixibbPageHeaders = map[string]string{
	"User-Agent":      BrowserUA,
	"Referer":         PixibbHub + "/",
	"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}

var pixibbImageHeaders = map[string]string{
	"User-Agent": BrowserUA,
	"Referer":    PixibbHub + "/",
	"Accept":     "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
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

var saojiThrottle = &throttle{min: time.Second}

// ---------------- regexes ----------------

var (
	pixibbMaxPageRe   = regexp.MustCompile(`/albums/page/(\d+)/`)
	pixibbPostLinkRe  = regexp.MustCompile(`(?s)<h2[^>]*class="post-title[^"]*"[^>]*>\s*<a[^>]+href="([^"]+)"`)
	pixibbArticleRe   = regexp.MustCompile(`(?s)<article[^>]*class="([^"]*)"`)
	pixibbImgTagRe    = regexp.MustCompile(`(?i)<img[^>]*>`)
	imgAttrDataSrcRe  = regexp.MustCompile(`data-src="([^"]+)"`)
	imgAttrSrcRe      = regexp.MustCompile(`src="([^"]+)"`)
	imgAttrLazyRe     = regexp.MustCompile(`data-lazy-src="([^"]+)"`)
	imgAttrHTTPSrcRe  = regexp.MustCompile(`src="(https://[^"]+)"`)

	atlasAlbumRe = regexp.MustCompile(`album\?id=([0-9a-f]{24})`)
	atlasImageRe = regexp.MustCompile(`data-src="([^"]+)"`)

	danryokuMaxPageRe = regexp.MustCompile(`/page/(\d+)/`)
	danryokuPostRe    = regexp.MustCompile(`(?s)<h2[^>]*class="[^"]*gb-headline[^"]*"[^>]*>\s*<a[^>]+href="([^"]+)"`)
)

// ---------------- PixiBB ----------------

func regexIntMax(re *regexp.Regexp, s string) int {
	max := 1
	for _, m := range re.FindAllStringSubmatch(s, -1) {
		if n, err := parseIntStr(m[1]); err == nil && n > max {
			max = n
		}
	}
	return max
}

func parsePixibbPostLinks(html string) []string {
	var links []string
	for _, m := range pixibbPostLinkRe.FindAllStringSubmatch(html, -1) {
		href := strings.TrimSpace(strings.ReplaceAll(m[1], "&amp;", "&"))
		host := Host(href)
		if host != "cosplay.pixibb.com" && host != "sexy.pixibb.com" {
			continue
		}
		if !containsStr(links, href) {
			links = append(links, href)
		}
	}
	return links
}

func parsePixibbArticle(html string) (categories, tags map[string]bool, ok bool) {
	m := pixibbArticleRe.FindStringSubmatch(html)
	if m == nil {
		return nil, nil, false
	}
	categories = map[string]bool{}
	tags = map[string]bool{}
	for _, c := range strings.Fields(m[1]) {
		if strings.HasPrefix(c, "category-") {
			categories[strings.TrimPrefix(c, "category-")] = true
		} else if strings.HasPrefix(c, "tag-") {
			tags[strings.TrimPrefix(c, "tag-")] = true
		}
	}
	return categories, tags, true
}

func checkPixibbPost(categories, tags map[string]bool) string {
	var excluded []string
	for c := range categories {
		if saojiExcludeCategories[c] {
			excluded = append(excluded, c)
		}
	}
	if len(excluded) > 0 {
		sortStrings(excluded)
		return fmt.Sprintf("排除分类 %v", excluded)
	}
	var aiTags []string
	for t := range tags {
		if saojiAITags[t] {
			aiTags = append(aiTags, t)
		}
	}
	if len(aiTags) > 0 {
		sortStrings(aiTags)
		return fmt.Sprintf("AI 标签 %v", aiTags)
	}
	return ""
}

func parsePixibbImages(html string) []string {
	start := strings.Index(html, `class="entry-content`)
	if start == -1 {
		return nil
	}
	end := strings.Index(html[start:], "post-tags")
	segment := ""
	if end == -1 {
		end = strings.Index(html[start:], "</article>")
	}
	if end == -1 {
		segment = html[start:]
	} else {
		segment = html[start : start+end]
	}
	var urls []string
	for _, tag := range pixibbImgTagRe.FindAllString(segment, -1) {
		var url string
		if m := imgAttrDataSrcRe.FindStringSubmatch(tag); m != nil {
			url = m[1]
		} else if m := imgAttrSrcRe.FindStringSubmatch(tag); m != nil {
			url = m[1]
		} else {
			continue
		}
		url = strings.TrimSpace(strings.ReplaceAll(url, "&amp;", "&"))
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

func pickPixibbURL(ctx context.Context) (string, error) {
	first, err := Get(ctx, PixibbAlbumsURL, pixibbPageHeaders, 25*time.Second)
	if err != nil {
		return "", err
	}
	maxPage := regexIntMax(pixibbMaxPageRe, string(first.Body))
	reason := "没有符合条件的作品"
	for try := 0; try < saojiMaxPageTries; try++ {
		page := rand.IntN(maxPage) + 1
		listing := string(first.Body)
		if page != 1 {
			resp, err := Get(ctx, fmt.Sprintf("%s/albums/page/%d/", PixibbHub, page), pixibbPageHeaders, 25*time.Second)
			if err != nil {
				return "", err
			}
			listing = string(resp.Body)
		}
		links := parsePixibbPostLinks(listing)
		rand.Shuffle(len(links), func(i, j int) { links[i], links[j] = links[j], links[i] })
		if len(links) > saojiMaxPostTries {
			links = links[:saojiMaxPostTries]
		}
		for _, link := range links {
			post, err := Get(ctx, link, pixibbPageHeaders, 25*time.Second)
			if err != nil {
				return "", err
			}
			cats, tags, ok := parsePixibbArticle(string(post.Body))
			if !ok {
				reason = "作品页缺少 article 信息"
				continue
			}
			if skip := checkPixibbPost(cats, tags); skip != "" {
				reason = skip
				continue
			}
			images := parsePixibbImages(string(post.Body))
			if len(images) == 0 {
				reason = "作品没有解析到正文图片"
				continue
			}
			return images[rand.IntN(len(images))], nil
		}
	}
	return "", fmt.Errorf("没有符合条件的图片（%s）", reason)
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
	for _, tag := range pixibbImgTagRe.FindAllString(segment, -1) {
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

// ---------------- dispatch ----------------

// SaojiPickImageURL picks an image URL using the weighted sources.
func SaojiPickImageURL(ctx context.Context) (string, error) {
	var errs []string
	for _, source := range WeightedOrder(saojiWeights) {
		saojiThrottle.wait(ctx)
		var (
			imgURL string
			err    error
		)
		switch source {
		case "pixibb":
			imgURL, err = pickPixibbURL(ctx)
		case "girlatlas":
			imgURL, err = pickGirlAtlasURL(ctx)
		default:
			imgURL, err = pickDanryokuURL(ctx)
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

func saojiImageHeaders(imgURL string) map[string]string {
	host := Host(imgURL)
	switch {
	case strings.HasSuffix(host, "girl-atlas.com"):
		return girlAtlasImageHeaders
	case strings.HasSuffix(host, "danryoku.com"):
		return danryokuImageHeaders
	default:
		return pixibbImageHeaders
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
	if !cosNameRe.MatchString(name) || !strings.Contains(name, ".") {
		name = fmt.Sprintf("saoji_%d.%s", time.Now().Unix(), ext)
	}
	return name, data, nil
}
