package sources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const SetuCaptionMax = 1024

// SetuAPIURL is the Lolicon API endpoint (variable so tests can use a stub).
var SetuAPIURL = "https://api.lolicon.app/setu/v2"

// SetuItem is one item of the Lolicon API data array.
type SetuItem struct {
	PID    int64             `json:"pid"`
	UID    int64             `json:"uid"`
	R18    bool              `json:"r18"`
	AIType int               `json:"aiType"`
	Tags   []string          `json:"tags"`
	URLs   map[string]string `json:"urls"`
}

// ParseSetuArgs parses "/setu" arguments.
func ParseSetuArgs(text string) (int, int, []string, error) {
	tokens := strings.Fields(text)
	if len(tokens) > 0 && strings.HasPrefix(tokens[0], "@") {
		tokens = tokens[1:]
	}
	r18 := 0
	aiType := 1
	var tags []string
	for _, tok := range tokens {
		key, value, hasSep := strings.Cut(tok, "=")
		keyL := strings.ToLower(key)
		switch {
		case keyL == "r18" && !hasSep:
			r18 = 1
		case hasSep && keyL == "r18":
			switch strings.ToLower(value) {
			case "false", "no":
				r18 = 0
			case "true", "yes":
				r18 = 1
			default:
				n, err := strconv.Atoi(value)
				if err != nil {
					return 0, 0, nil, errors.New("r18 只能是 0、1、2 或 false/true")
				}
				r18 = n
			}
			if r18 != 0 && r18 != 1 && r18 != 2 {
				return 0, 0, nil, errors.New("r18 只能是 0、1、2 或 false/true")
			}
		case hasSep && (keyL == "aitype" || keyL == "ai_type"):
			n, err := strconv.Atoi(value)
			if err != nil || (n != 0 && n != 1 && n != 2) {
				return 0, 0, nil, errors.New("aiType 只能是 0、1、2")
			}
			aiType = n
		default:
			tags = append(tags, tok)
		}
	}
	if len(tags) > 3 {
		return 0, 0, nil, errors.New("标签最多 3 个条件（AND），单个条件内可用 | 表示 OR")
	}
	return r18, aiType, tags, nil
}

// FetchSetuPost calls Lolicon API and returns the first matching item.
func FetchSetuPost(ctx context.Context, r18, aiType int, tags []string) (*SetuItem, error) {
	payload := map[string]any{
		"r18":  r18,
		"num":  20,
		"size": []string{"regular", "small", "original"},
	}
	if aiType == 0 || aiType == 1 {
		payload["excludeAI"] = true
	}
	if len(tags) > 0 {
		payload["tag"] = tags
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	headers := map[string]string{
		"User-Agent":   BotUA,
		"Accept":       "application/json",
		"Content-Type": "application/json",
	}

	for attempt := 0; attempt < 4; attempt++ {
		resp, err := Do(ctx, http.MethodPost, SetuAPIURL, headers, body, 30*time.Second)
		if err != nil {
			return nil, errors.New("请求 Lolicon API 超时或网络错误")
		}
		if resp.Status == 429 {
			return nil, errors.New("Lolicon API 请求过于频繁，请稍后再试")
		}
		if resp.Status != 200 {
			return nil, fmt.Errorf("Lolicon API 返回 HTTP %d", resp.Status)
		}
		var doc struct {
			Error string     `json:"error"`
			Data  []SetuItem `json:"data"`
		}
		if err := json.Unmarshal(resp.Body, &doc); err != nil {
			return nil, errors.New("Lolicon API 返回内容无法解析")
		}
		if doc.Error != "" {
			return nil, fmt.Errorf("Lolicon API 错误：%s", doc.Error)
		}
		for i := range doc.Data {
			item := doc.Data[i]
			if item.AIType != aiType {
				continue
			}
			if r18 == 0 && item.R18 {
				continue
			}
			if r18 == 1 && !item.R18 {
				continue
			}
			return &item, nil
		}
		if attempt < 3 {
			Sleep(ctx, 800*time.Millisecond)
		}
	}
	return nil, errors.New("没有找到符合条件的作品，请稍后再试或换一批标签")
}

// setuMirrorCandidates returns the mirror variants of a pixiv.re URL. The
// mirrors share one upstream fetch cache, so the bot races them in parallel
// and uses whichever responds first (i.pixiv.nl / i.pixiv.cat are tried along
// with the original i.pixiv.re host).
func setuMirrorCandidates(raw string) []string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return []string{raw}
	}
	host := parsed.Hostname()
	var out []string
	if strings.HasSuffix(host, "pixiv.re") || strings.HasSuffix(host, "pixiv.nl") || strings.HasSuffix(host, "pixiv.cat") {
		for _, h := range []string{"i.pixiv.nl", "i.pixiv.re", "i.pixiv.cat"} {
			alt := *parsed
			alt.Host = h
			s := alt.String()
			if s != raw && !containsStr(out, s) {
				out = append(out, s)
			}
		}
	}
	out = append(out, raw)
	return out
}

// setuPximgURL maps a Lolicon image URL onto i.pximg.net (the source CDN).
// Direct i.pximg.net downloads are fast from this host when a pixiv Referer
// header is sent (verified: ~0.1-0.5s, HTTP 200); the i.pixiv.* mirrors are
// slower on a cold cache and are kept only as fallback.
func setuPximgURL(raw string) (string, bool) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "", false
	}
	switch parsed.Hostname() {
	case "i.pximg.net":
		return raw, true
	case "i.pixiv.re", "i.pixiv.nl", "i.pixiv.cat":
		alt := *parsed
		alt.Host = "i.pximg.net"
		return alt.String(), true
	}
	return "", false
}

type setuFetchResult struct {
	data []byte
	url  string
	err  error
}

func fetchSetuCandidate(ctx context.Context, u string, headers map[string]string, timeout time.Duration) ([]byte, string, error) {
	resp, err := Do(ctx, http.MethodGet, u, headers, nil, timeout)
	if err != nil {
		return nil, "", err
	}
	if resp.Status != http.StatusOK {
		return nil, "", &HTTPStatusError{Status: resp.Status}
	}
	if !validImage(resp.Body) {
		return nil, "", ErrInvalidImage
	}
	return resp.Body, u, nil
}

// fetchFirstSetu tries all candidate URLs in parallel and returns the first
// successful download. The others are cancelled once one succeeds.
func fetchFirstSetu(ctx context.Context, urls []string, headers map[string]string, timeout time.Duration) ([]byte, string, error) {
	if len(urls) == 1 {
		return fetchSetuCandidate(ctx, urls[0], headers, timeout)
	}
	raceCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch := make(chan setuFetchResult, len(urls))
	for _, u := range urls {
		go func(u string) {
			data, usedURL, err := fetchSetuCandidate(raceCtx, u, headers, timeout)
			ch <- setuFetchResult{data: data, url: usedURL, err: err}
		}(u)
	}
	lastErr := errors.New("没有可用的图片地址")
	for range urls {
		select {
		case <-ctx.Done():
			return nil, "", ctx.Err()
		case r := <-ch:
			if r.err == nil {
				return r.data, r.url, nil
			}
			lastErr = preferDownloadError(lastErr, r.err)
		}
	}
	return nil, "", lastErr
}

// DownloadSetuImage downloads the regular image of a Lolicon item.
func DownloadSetuImage(ctx context.Context, post *SetuItem) (string, []byte, error) {
	headers := map[string]string{"User-Agent": BotUA, "Referer": "https://www.pixiv.net/"}
	lastErr := errors.New("没有可用的图片地址")
	download := func(urls []string, timeout time.Duration) (string, []byte, error) {
		data, usedURL, err := fetchFirstSetu(ctx, urls, headers, timeout)
		if err != nil {
			return "", nil, err
		}
		ext := ImageExt(usedURL)
		if !IsImageExt(ext) {
			ext = "jpg"
		}
		return normalizeImage(ctx, data, fmt.Sprintf("setu_%d.%s", post.PID, ext))
	}
	for _, size := range []string{"regular", "small", "original"} {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		imgURL := post.URLs[size]
		if imgURL == "" {
			continue
		}
		if direct, ok := setuPximgURL(imgURL); ok {
			name, data, err := download([]string{direct}, 30*time.Second)
			if err == nil {
				return name, data, nil
			}
			lastErr = preferDownloadError(lastErr, err)
			if imgURL == direct || ctx.Err() != nil {
				continue
			}
		}
		name, data, err := download(setuMirrorCandidates(imgURL), 60*time.Second)
		if err == nil {
			return name, data, nil
		}
		lastErr = preferDownloadError(lastErr, err)
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	return "", nil, fmt.Errorf("图片下载失败：%w", lastErr)
}

// setuEscape matches Python's html.escape(..., quote=False).
func setuEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}

// BuildSetuCaption builds the HTML caption for a Lolicon item.
func BuildSetuCaption(post *SetuItem) string {
	head := fmt.Sprintf(
		`PID: <a href="https://www.pixiv.net/artworks/%d">%d</a>`+"\n"+
			`作者 UID: <a href="https://www.pixiv.net/users/%d">%d</a>`,
		post.PID, post.PID, post.UID, post.UID,
	)
	var tags []string
	for _, tag := range post.Tags {
		t := strings.TrimSpace(tag)
		if t != "" {
			tags = append(tags, "#"+setuEscape(t))
		}
	}
	if len(tags) == 0 {
		return head
	}

	prefix := head + "\n"
	line := ""
	truncated := false
	for _, tag := range tags {
		cand := tag
		if line != "" {
			cand = line + " " + tag
		}
		if utf8.RuneCountInString(prefix)+utf8.RuneCountInString(cand) <= SetuCaptionMax {
			line = cand
		} else {
			truncated = true
			break
		}
	}
	if truncated {
		const ellipsis = " …"
		for line != "" && utf8.RuneCountInString(prefix)+utf8.RuneCountInString(line)+utf8.RuneCountInString(ellipsis) > SetuCaptionMax {
			idx := strings.LastIndex(line, " ")
			if idx == -1 {
				line = ""
			} else {
				line = line[:idx]
			}
		}
		if line != "" {
			line += ellipsis
		}
	}
	if line == "" {
		return strings.TrimRight(prefix, "\n")
	}
	return prefix + line
}
