package sources

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DanbooruBase          = "https://danbooru.donmai.us"
	DanbooruUA            = BotUA
	DanbooruMaxSeen       = 20000
	DanbooruMaxImageBytes = 20 * 1024 * 1024
	DanbooruAPIInterval   = time.Second
	DanbooruMaxCount      = 10
	DanbooruSendInterval  = time.Second
)

// Blacklisted Danbooru tags: posts carrying these are skipped and re-drawn.
var danbooruBlacklist = []string{"yaoi", "scat", "guro", "furry"}

func danbooruIsBlacklisted(tagString string) bool {
	for _, tag := range strings.Fields(strings.ToLower(tagString)) {
		for _, blocked := range danbooruBlacklist {
			if tag == blocked {
				return true
			}
		}
	}
	return false
}

// ---------------- seen store ----------------

type seenStore struct {
	mu       sync.Mutex
	list     []int64
	set      map[int64]struct{}
	pending  map[int64]struct{}
	loaded   bool
	readOnly bool
	path     string
}

var danbooruSeen = &seenStore{path: filepath.Join("data", "danbooru_seen.json")}

func (s *seenStore) load() error {
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var doc struct {
		Seen []int64 `json:"seen"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	if len(doc.Seen) > DanbooruMaxSeen {
		doc.Seen = doc.Seen[len(doc.Seen)-DanbooruMaxSeen:]
	}
	s.list = doc.Seen
	for _, id := range s.list {
		s.set[id] = struct{}{}
	}
	return nil
}

// reserve checks completed and active downloads atomically. Pending IDs must
// never be included in a snapshot written by another concurrent download.
func (s *seenStore) reserve(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.loaded {
		s.set = make(map[int64]struct{})
		s.pending = make(map[int64]struct{})
		if err := s.load(); err != nil {
			// Do not overwrite unreadable history with a new, empty store.
			s.readOnly = true
			slog.Warn("加载去重记录失败，本次运行仅在内存中去重", "path", s.path, "err", err)
		}
		s.loaded = true
	}
	if _, ok := s.set[id]; ok {
		return false
	}
	if _, ok := s.pending[id]; ok {
		return false
	}
	s.pending[id] = struct{}{}
	return true
}

func (s *seenStore) finish(id int64, success bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.pending[id]; !ok {
		return
	}
	delete(s.pending, id)
	if !success {
		return
	}
	s.list = append(s.list, id)
	s.set[id] = struct{}{}
	for len(s.list) > DanbooruMaxSeen {
		old := s.list[0]
		s.list = s.list[1:]
		delete(s.set, old)
	}
	if !s.readOnly {
		if err := s.save(); err != nil {
			slog.Warn("保存去重记录失败", "path", s.path, "err", err)
		}
	}
}

func (s *seenStore) save() error {
	doc := struct {
		Seen []int64 `json:"seen"`
	}{Seen: s.list}
	buf, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, buf, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// ---------------- curl helpers ----------------

func curlExec(ctx context.Context, args []string, timeout time.Duration) ([]byte, []byte, int) {
	cctx, cancel := context.WithTimeout(ctx, timeout+5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, "curl", args...)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	rc := 0
	if err != nil {
		rc = -1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			rc = ee.ExitCode()
		}
	}
	return out.Bytes(), errb.Bytes(), rc
}

func lastLine(b []byte) string {
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) == 0 {
		return ""
	}
	return strings.TrimSpace(lines[len(lines)-1])
}

var (
	danbooruAPIHTTP = regexp.MustCompile(`\n__HTTP__:(\d+)`)
)

func booruCurlJSON(ctx context.Context, siteName, rawurl string) ([]byte, error) {
	args := []string{
		"-sS", "-A", DanbooruUA, "--max-time", "30",
		"-H", "Accept: application/json",
		"-w", "\n__HTTP__:%{http_code}",
		rawurl,
	}
	out, errb, rc := curlExec(ctx, args, 30*time.Second)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rc != 0 {
		detail := lastLine(errb)
		if detail == "" {
			detail = fmt.Sprintf("curl 错误（退出码 %d）", rc)
		}
		return nil, errors.New(detail)
	}
	text := string(out)
	idx := strings.LastIndex(text, "\n__HTTP__:")
	body := text
	code := 0
	if idx >= 0 {
		body = text[:idx]
		if m := danbooruAPIHTTP.FindStringSubmatch(text[idx:]); m != nil {
			code, _ = strconv.Atoi(m[1])
		}
	}
	switch {
	case code == 404:
		return nil, errors.New("没有找到符合条件的图片（请检查标签是否有效）")
	case code == 403:
		return nil, fmt.Errorf("%s 拒绝了请求（Cloudflare 403）", siteName)
	case code == 429:
		return nil, errors.New("请求过于频繁，请稍后再试")
	case code >= 500:
		return nil, fmt.Errorf("%s 服务器异常或查询超时，请稍后再试", siteName)
	case code != 200:
		return nil, fmt.Errorf("%s 返回 HTTP %d", siteName, code)
	}
	return []byte(body), nil
}

func booruCurlDownload(ctx context.Context, rawurl, referer string) ([]byte, error) {
	release, err := acquireDownload(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	// Keep stdout byte-for-byte identical to the image. With -s, stderr
	// carries only curl's explicit write-out, even for a -f exit code of 22.
	args := []string{
		"-q", "-s", "-f", "-g", "-A", DanbooruUA, "--max-time", "90",
		"--max-filesize", strconv.Itoa(DanbooruMaxImageBytes),
		"-H", "Referer: " + referer,
		"-w", "%{stderr}%{http_code}", "--", rawurl,
	}
	out, status, rc := curlExec(ctx, args, 90*time.Second)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	code, err := strconv.Atoi(strings.TrimSpace(string(status)))
	if err == nil && code != 0 && code != 200 {
		return nil, &HTTPStatusError{Status: code}
	}
	if rc == 63 || len(out) > DanbooruMaxImageBytes {
		return nil, errBooruImageTooLarge
	}
	if rc != 0 {
		return nil, fmt.Errorf("图片下载失败（curl 退出码 %d）", rc)
	}
	if code != 200 || err != nil {
		return nil, errors.New("图片下载失败（未收到 HTTP 状态码）")
	}
	return out, nil
}

// ---------------- model ----------------

// DanbooruPost is the subset of the Danbooru post JSON used by the bot.
type DanbooruPost struct {
	ID              int64  `json:"id"`
	FileExt         string `json:"file_ext"`
	LargeFileURL    string `json:"large_file_url"`
	FileURL         string `json:"file_url"`
	Rating          string `json:"rating"`
	TagStringArtist string `json:"tag_string_artist"`
	TagString       string `json:"tag_string"`
	Source          string `json:"source"`
}

// Keep one API request in flight per site and space starts by at least the
// configured interval. A cancelled waiter never consumes a time slot.
type booruGate struct {
	busy chan struct{}
	last time.Time
}

var danbooruAPI = booruGate{busy: make(chan struct{}, 1)}

func (g *booruGate) get(ctx context.Context, interval time.Duration, site, rawurl string) ([]byte, error) {
	release, err := acquireSlot(ctx, g.busy)
	if err != nil {
		return nil, err
	}
	defer release()
	if wait := interval - time.Since(g.last); wait > 0 {
		Sleep(ctx, wait)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g.last = time.Now()
	return booruCurlJSON(ctx, site, rawurl)
}

func danbooruRandomURL(tags []string, login, apiKey string) string {
	params := url.Values{}
	params.Set("tags", strings.Join(tags, " "))
	if login != "" && apiKey != "" {
		params.Set("login", login)
		params.Set("api_key", apiKey)
	}
	return DanbooruBase + "/posts/random.json?" + params.Encode()
}

// PickDanbooruPost reserves a random unseen post. Call DownloadDanbooruImage
// for every successful pick, even on cancellation, to settle the reservation.
func PickDanbooruPost(ctx context.Context, tags []string, login, apiKey string) (DanbooruPost, error) {
	// NOTE: /posts/random.json rejects more than 2 search tags (HTTP 422), so the
	// blacklist is applied locally after each random draw instead of via -tag.
	rawurl := danbooruRandomURL(tags, login, apiKey)
	for attempt := 0; attempt < 8; attempt++ {
		body, err := danbooruAPI.get(ctx, DanbooruAPIInterval, "Danbooru", rawurl)
		if err != nil {
			return DanbooruPost{}, err
		}
		trimmed := bytes.TrimSpace(body)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return DanbooruPost{}, errors.New("没有找到符合条件的图片")
		}
		var post DanbooruPost
		if err := json.Unmarshal(trimmed, &post); err != nil {
			return DanbooruPost{}, errors.New("Danbooru 返回内容无法解析")
		}
		if post.ID == 0 {
			return DanbooruPost{}, errors.New("没有找到符合条件的图片")
		}
		ext := strings.ToLower(post.FileExt)
		if !IsImageExt(ext) || (post.LargeFileURL == "" && post.FileURL == "") {
			continue
		}
		if danbooruIsBlacklisted(post.TagString) {
			continue // 命中黑名单 tag，换一张
		}
		if !danbooruSeen.reserve(post.ID) {
			continue
		}
		return post, nil
	}
	return DanbooruPost{}, errors.New("连续抽到的图片都已获取过或不是静态图片，请稍后再试或换一批标签")
}

// DownloadDanbooruImage downloads a post image into memory.
func DownloadDanbooruImage(ctx context.Context, post DanbooruPost) (string, []byte, error) {
	return danbooruSeen.download(ctx, post.ID, "danbooru", DanbooruBase+"/", post.FileExt, post.LargeFileURL, post.FileURL)
}

// Prefer a redraw signal over transient errors when all candidates fail.
// Do not join unrelated HTTP errors: errors.As would see only the first one.
func preferDownloadError(prev, next error) error {
	if IsHTTPNotFound(next) || !ShouldRedraw(prev) {
		return next
	}
	return prev
}

// Prefer the preview but allow a valid original to rescue a stale preview.
func (s *seenStore) download(ctx context.Context, id int64, site, referer, ext, large, original string) (string, []byte, error) {
	success := false
	defer func() { s.finish(id, success) }()
	if ext == "" {
		ext = "jpg"
	}
	name := fmt.Sprintf("%s_%d.%s", site, id, strings.ToLower(ext))
	lastErr := errors.New("该帖子没有可用的图片地址")
	for i, u := range []string{large, original} {
		if u == "" || (i == 1 && u == large) {
			continue
		}
		data, err := booruCurlDownload(ctx, u, referer)
		if err == nil {
			var filename string
			filename, data, err = normalizeImage(ctx, data, name)
			if err == nil {
				success = true
				return filename, data, nil
			}
		}
		if ctx.Err() != nil {
			return "", nil, ctx.Err()
		}
		lastErr = preferDownloadError(lastErr, err)
	}
	return "", nil, lastErr
}

// ---------------- text helpers ----------------

var (
	pximgIDRe = regexp.MustCompile(`(?i)/(\d+)_p\d+(?:_[A-Za-z0-9]+)?\.(?:jpe?g|png|gif|webp)$`)
	pixivIDRe = regexp.MustCompile(`pixiv\.net/(?:member_illust\.php\?[^#]*\billust_id=|(?:en/)?artworks/|i/)(\d+)`)
)

// NormalizeSource turns Pixiv original-image links into artwork page links.
func NormalizeSource(source string) string {
	text := strings.TrimSpace(source)
	if text == "" {
		return text
	}
	low := strings.ToLower(text)
	path := text
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	if strings.Contains(low, "pximg.net") || strings.Contains(low, "pixiv.re") {
		if m := pximgIDRe.FindStringSubmatch(path); m != nil {
			return "https://www.pixiv.net/artworks/" + m[1]
		}
	}
	if m := pixivIDRe.FindStringSubmatch(text); m != nil {
		return "https://www.pixiv.net/artworks/" + m[1]
	}
	return text
}

// BuildDanbooruCaption builds the caption shown with a Danbooru image.
func BuildDanbooruCaption(post DanbooruPost) string {
	artists := strings.Join(strings.Fields(post.TagStringArtist), ", ")
	if artists == "" {
		artists = "未知"
	}
	source := NormalizeSource(strings.TrimSpace(post.Source))
	if source == "" {
		source = "无"
	}
	lines := []string{
		fmt.Sprintf("图片地址：%s/posts/%d", DanbooruBase, post.ID),
		"画师：" + artists,
		"原图地址（Source）：" + source,
	}
	if u := strings.TrimSpace(post.FileURL); u != "" {
		lines = append(lines, "原图直链："+u)
	}
	return strings.Join(lines, "\n")
}

// ParseDanbooruArgs parses "/danbooru [count] [tags...]".
func ParseDanbooruArgs(text string) (int, []string, error) {
	tokens := strings.Fields(text)
	if len(tokens) > 0 && strings.HasPrefix(tokens[0], "@") {
		tokens = tokens[1:]
	}
	count := 1
	if len(tokens) > 0 {
		if n, err := strconv.Atoi(tokens[0]); err == nil {
			count = n
			tokens = tokens[1:]
		}
	}
	if count < 1 || count > DanbooruMaxCount {
		return 0, nil, fmt.Errorf("数量需要在 1 到 %d 之间", DanbooruMaxCount)
	}
	tags := tokens
	if len(tags) == 0 {
		tags = []string{"1girl"}
	}
	hasRating := false
	for _, t := range tags {
		if strings.Contains(t, "rating:") {
			hasRating = true
			break
		}
	}
	if !hasRating {
		tags = append(tags, "rating:safe")
	}
	return count, tags, nil
}
