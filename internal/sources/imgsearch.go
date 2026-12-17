package sources

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	saucenaoURL            = "https://saucenao.com/search.php"
	saucenaoMinInterval    = 7500 * time.Millisecond
	iqdbURL                = "https://iqdb.org/"
	ascii2dBase            = "https://ascii2d.net"
	animeTraceModelsURL    = "https://api.animetrace.com/v1/model/list"
	animeTraceSearchURL    = "https://api.animetrace.com/v1/search"
	animeTraceFallback     = "animetrace-yuri-4.2"
	similarityThreshold    = 60.0
)

var (
	sauceThrottle = &throttle{min: saucenaoMinInterval}

	atModelMu     sync.Mutex
	atModelID     string
	atModelExpiry time.Time
)

// GuessMIME guesses image MIME from magic bytes / extension.
func GuessMIME(filename string, data []byte) string {
	if len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return "image/jpeg"
	}
	if len(data) >= 8 && string(data[:8]) == "\x89PNG\r\n\x1a\n" {
		return "image/png"
	}
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return "image/webp"
	}
	if len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a") {
		return "image/gif"
	}
	ext := strings.ToLower(ImageExt(filename))
	switch ext {
	case "jpg", "jpeg":
		return "image/jpeg"
	case "png":
		return "image/png"
	case "webp":
		return "image/webp"
	case "gif":
		return "image/gif"
	}
	return "application/octet-stream"
}

// ---------------- SauceNAO ----------------

func toFloat(v any) float64 {
	switch t := v.(type) {
	case json.Number:
		f, _ := t.Float64()
		return f
	case float64:
		return t
	case string:
		f, _ := strconv.ParseFloat(t, 64)
		return f
	}
	return 0
}

func pickBestSN(results []map[string]any) (float64, map[string]any, error) {
	best := -1.0
	var bestResult map[string]any
	for _, r := range results {
		sim := 0.0
		if header, ok := r["header"].(map[string]any); ok {
			sim = toFloat(header["similarity"])
		}
		if sim > best {
			best = sim
			bestResult = r
		}
	}
	if bestResult == nil {
		return 0, nil, errors.New("没有找到搜索结果")
	}
	return best, bestResult, nil
}

func pickSourceLink(result map[string]any) string {
	data, _ := result["data"].(map[string]any)
	if data == nil {
		return ""
	}
	if urls, ok := data["ext_urls"].([]any); ok {
		for _, u := range urls {
			if s, ok := u.(string); ok {
				if t := strings.TrimSpace(s); t != "" {
					return NormalizeSource(t)
				}
			}
		}
	}
	if source, ok := data["source"].(string); ok {
		s := strings.TrimSpace(source)
		if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
			return NormalizeSource(s)
		}
	}
	if pid, ok := data["pixiv_id"]; ok && pid != nil {
		s := str(pid)
		if s != "" && allDigits(s) {
			return "https://www.pixiv.net/artworks/" + s
		}
	}
	return ""
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func friendlySauceError(message string, status any) string {
	low := strings.ToLower(message)
	if strings.Contains(low, "anonymous account") || strings.Contains(low, "invalid api key") || strings.Contains(low, "api key") {
		return "SauceNAO API Key 无效或未启用"
	}
	if strings.Contains(low, "limit") || strings.Contains(low, "exceeded") || strings.Contains(low, "too many") {
		return "SauceNAO 请求过于频繁或额度已用尽"
	}
	if strings.Contains(low, "image") && (strings.Contains(low, "need") || strings.Contains(low, "url") || strings.Contains(low, "usable")) {
		return "SauceNAO 无法处理这张图片"
	}
	return fmt.Sprintf("SauceNAO 返回错误（status=%s）", str(status))
}

func searchSaucenao(ctx context.Context, filename string, data []byte, mime, key string) (string, error) {
	if key == "" {
		return "", errors.New("未配置 SAUCENAO_API_KEY")
	}
	sauceThrottle.wait(ctx)
	fields := map[string]string{"output_type": "2", "db": "999", "numres": "10", "api_key": key}
	resp, err := PostMultipart(ctx, saucenaoURL, map[string]string{"User-Agent": BotUA}, fields, "file", filename, data, mime, 60*time.Second)
	if err != nil {
		return "", errors.New("请求失败：网络错误")
	}
	dec := json.NewDecoder(bytes.NewReader(resp.Body))
	dec.UseNumber()
	var payload map[string]any
	if err := dec.Decode(&payload); err != nil {
		return "", fmt.Errorf("返回异常（HTTP %d）", resp.Status)
	}
	header, _ := payload["header"].(map[string]any)
	if header == nil {
		header = map[string]any{}
	}
	status := toFloat(header["status"])
	if status != 0 {
		msg := str(header["message"])
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.Status)
		}
		return "", errors.New(friendlySauceError(msg, header["status"]))
	}
	rawResults, _ := payload["results"].([]any)
	var results []map[string]any
	for _, r := range rawResults {
		if m, ok := r.(map[string]any); ok {
			results = append(results, m)
		}
	}
	if len(results) == 0 {
		return "", nil
	}
	sim, best, err := pickBestSN(results)
	if err != nil {
		return "", err
	}
	if sim < similarityThreshold {
		return "", nil
	}
	link := pickSourceLink(best)
	if link == "" {
		return fmt.Sprintf("SauceNAO（%.2f%%）\n该结果没有可用的来源链接", sim), nil
	}
	return fmt.Sprintf("SauceNAO（%.2f%%）\n%s", sim, link), nil
}

// ---------------- IQDB ----------------

var (
	iqdbLinkRe = regexp.MustCompile(`<a href="([^"]+)"`)
	iqdbSimRe  = regexp.MustCompile(`(\d+(?:\.\d+)?)%\s*similarity`)
)

type iqdbResult struct {
	sim float64
	url string
}

func parseIQDB(html string) []iqdbResult {
	var out []iqdbResult
	parts := strings.Split(html, "<div><table>")
	for _, block := range parts[1:] {
		if i := strings.Index(block, "</table>"); i >= 0 {
			block = block[:i]
		}
		lm := iqdbLinkRe.FindStringSubmatch(block)
		sm := iqdbSimRe.FindStringSubmatch(block)
		if lm == nil || sm == nil {
			continue
		}
		u := lm[1]
		if strings.HasPrefix(u, "//") {
			u = "https:" + u
		}
		sim, err := strconv.ParseFloat(sm[1], 64)
		if err != nil {
			continue
		}
		out = append(out, iqdbResult{sim: sim, url: u})
	}
	return out
}

func searchIQDB(ctx context.Context, filename string, data []byte, mime string) (string, error) {
	resp, err := PostMultipart(ctx, iqdbURL, map[string]string{"User-Agent": BrowserUA}, nil, "file", filename, data, mime, 60*time.Second)
	if err != nil {
		return "", errors.New("请求失败：网络错误")
	}
	if resp.Status != 200 {
		return "", fmt.Errorf("HTTP %d", resp.Status)
	}
	results := parseIQDB(string(resp.Body))
	if len(results) == 0 {
		return "", nil
	}
	best := results[0]
	for _, r := range results[1:] {
		if r.sim > best.sim {
			best = r
		}
	}
	if best.sim < similarityThreshold {
		return "", nil
	}
	return fmt.Sprintf("IQDB（%s%%）\n%s", strconv.FormatFloat(best.sim, 'g', -1, 64), best.url), nil
}

// ---------------- ascii2d ----------------

var (
	ascii2dLinkRe = regexp.MustCompile(`<a[^>]+href="([^"]+)"`)
	ascii2dHashRe = regexp.MustCompile(`class="hash"[^>]*>\s*([^<\s]+)\s*<`)
)

func parseAscii2d(html string) string {
	parts := strings.Split(html, `class="item-box`)
	for _, part := range parts[minInt(2, len(parts)):] {
		detail := strings.SplitN(part, "detail-box", 2)
		if len(detail) < 2 {
			continue
		}
		m := ascii2dLinkRe.FindStringSubmatch(detail[1])
		if m == nil {
			continue
		}
		u := m[1]
		if strings.HasPrefix(u, "//") {
			u = "https:" + u
		} else if strings.HasPrefix(u, "/") {
			u = ascii2dBase + u
		}
		if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
			return u
		}
	}
	return ""
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func searchAscii2d(ctx context.Context, filename string, data []byte, mime string) (string, error) {
	headers := map[string]string{"User-Agent": "PostmanRuntime/7.29.0"}
	resp, err := PostMultipart(ctx, ascii2dBase+"/search/file", headers, nil, "file", filename, data, mime, 60*time.Second)
	if err != nil {
		return "", errors.New("请求失败：网络错误")
	}
	if resp.Status != 200 {
		if resp.Status == 403 {
			head := string(resp.Body)
			if len(head) > 2000 {
				head = head[:2000]
			}
			if resp.Header.Get("cf-mitigated") == "challenge" || strings.Contains(head, "Just a moment") {
				return "", errors.New("Cloudflare 拦截（403）")
			}
		}
		return "", fmt.Errorf("HTTP %d", resp.Status)
	}
	html := string(resp.Body)
	u := parseAscii2d(html)
	if hm := ascii2dHashRe.FindStringSubmatch(html); hm != nil {
		if r2, err := Do(ctx, http.MethodGet, ascii2dBase+"/search/bovw/"+hm[1], headers, nil, 60*time.Second); err == nil && r2.Status == 200 {
			if u2 := parseAscii2d(string(r2.Body)); u2 != "" {
				u = u2
			}
		}
	}
	if u == "" {
		return "", nil
	}
	return "ascii2d（不提供相似度数值，最相似结果）\n" + u, nil
}

// ---------------- AnimeTrace ----------------

func animeTraceModel(ctx context.Context) string {
	now := time.Now()
	atModelMu.Lock()
	if atModelID != "" && atModelExpiry.After(now) {
		id := atModelID
		atModelMu.Unlock()
		return id
	}
	atModelMu.Unlock()

	resp, err := Do(ctx, http.MethodGet, animeTraceModelsURL, map[string]string{"User-Agent": BrowserUA}, nil, 60*time.Second)
	if err == nil {
		dec := json.NewDecoder(bytes.NewReader(resp.Body))
		dec.UseNumber()
		var payload map[string]any
		if err := dec.Decode(&payload); err == nil {
			if models, ok := payload["data"].([]any); ok {
				var enabled []map[string]any
				for _, m := range models {
					if mm, ok := m.(map[string]any); ok && truthy(mm["enabled"]) {
						enabled = append(enabled, mm)
					}
				}
				var chosen map[string]any
				for _, m := range enabled {
					if truthy(m["default"]) {
						chosen = m
						break
					}
				}
				if chosen == nil && len(enabled) > 0 {
					chosen = enabled[0]
				}
				if chosen != nil {
					if id := str(chosen["id"]); id != "" {
						atModelMu.Lock()
						atModelID = id
						atModelExpiry = now.Add(time.Hour)
						atModelMu.Unlock()
						return id
					}
				}
			}
		}
	}
	return animeTraceFallback
}

func truthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return t != "" && t != "false" && t != "0"
	case json.Number:
		f, _ := t.Float64()
		return f != 0
	case float64:
		return t != 0
	}
	return true
}

func pickAnimeTrace(payload map[string]any) (character, work string, ok bool) {
	blocks, _ := payload["data"].([]any)
	for _, b := range blocks {
		block, ok := b.(map[string]any)
		if !ok {
			continue
		}
		if truthy(block["not_confident"]) {
			continue
		}
		chars, _ := block["character"].([]any)
		if len(chars) > 0 {
			if first, ok := chars[0].(map[string]any); ok {
				return str(first["character"]), str(first["work"]), true
			}
		}
	}
	return "", "", false
}

func searchAnimeTrace(ctx context.Context, filename string, data []byte, mime string) (string, error) {
	model := animeTraceModel(ctx)
	resp, err := PostMultipart(ctx, animeTraceSearchURL, map[string]string{"User-Agent": BrowserUA},
		map[string]string{"model": model, "is_multi": "1", "ai_detect": "0"}, "file", filename, data, mime, 60*time.Second)
	if err != nil {
		return "", errors.New("请求失败：网络错误")
	}
	dec := json.NewDecoder(bytes.NewReader(resp.Body))
	dec.UseNumber()
	var payload map[string]any
	if err := dec.Decode(&payload); err != nil {
		return "", fmt.Errorf("返回异常（HTTP %d）", resp.Status)
	}
	if code := toFloat(payload["code"]); code != 0 {
		msg := str(payload["zh_message"])
		if msg == "" {
			msg = str(payload["message"])
		}
		if msg == "" {
			msg = fmt.Sprintf("code=%s", str(payload["code"]))
		}
		return "", errors.New(msg)
	}
	character, work, ok := pickAnimeTrace(payload)
	if !ok {
		return "", nil
	}
	return fmt.Sprintf("AnimeTrace（不提供相似度数值，高置信结果）\n角色：%s / 作品：%s", character, work), nil
}

// ---------------- aggregate ----------------

type engineResult struct {
	name string
	text string
	err  error
}

// ImgsearchAll queries all four engines concurrently and combines the results.
func ImgsearchAll(ctx context.Context, filename string, data []byte, saucenaoKey string) string {
	mime := GuessMIME(filename, data)
	engines := []struct {
		name string
		fn   func(context.Context, string, []byte, string) (string, error)
	}{
		{"SauceNAO", func(c context.Context, f string, d []byte, m string) (string, error) {
			return searchSaucenao(c, f, d, m, saucenaoKey)
		}},
		{"IQDB", func(c context.Context, f string, d []byte, m string) (string, error) {
			return searchIQDB(c, f, d, m)
		}},
		{"ascii2d", func(c context.Context, f string, d []byte, m string) (string, error) {
			return searchAscii2d(c, f, d, m)
		}},
		{"AnimeTrace", func(c context.Context, f string, d []byte, m string) (string, error) {
			return searchAnimeTrace(c, f, d, m)
		}},
	}

	outcomes := make([]engineResult, len(engines))
	var wg sync.WaitGroup
	for i, eng := range engines {
		wg.Add(1)
		go func(i int, name string, fn func(context.Context, string, []byte, string) (string, error)) {
			defer wg.Done()
			text, err := fn(ctx, filename, data, mime)
			outcomes[i] = engineResult{name: name, text: text, err: err}
		}(i, eng.name, eng.fn)
	}
	wg.Wait()

	var blocks, failed []string
	for _, o := range outcomes {
		if o.err != nil {
			failed = append(failed, fmt.Sprintf("%s（%v）", o.name, o.err))
		} else if o.text != "" {
			blocks = append(blocks, o.text)
		}
	}
	text := strings.Join(blocks, "\n\n")
	if len(failed) > 0 {
		note := "未获取到结果：" + strings.Join(failed, "；")
		if text != "" {
			text = text + "\n\n" + note
		} else {
			text = "没有找到相似度 ≥60% 的结果\n" + note
		}
	}
	if text == "" {
		text = "没有找到相似度 ≥60% 的结果"
	}
	return text
}
