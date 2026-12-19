package sources

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/umeabc/irohaiku-tg/internal/imageconv"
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
	mu     sync.Mutex
	list   []int64
	set    map[int64]struct{}
	loaded bool
	path   string
}

var danbooruSeen = &seenStore{path: filepath.Join("data", "danbooru_seen.json")}

func (s *seenStore) load() {
	if s.loaded {
		return
	}
	s.set = map[int64]struct{}{}
	raw, err := os.ReadFile(s.path)
	if err == nil {
		var doc struct {
			Seen []int64 `json:"seen"`
		}
		if json.Unmarshal(raw, &doc) == nil {
			if len(doc.Seen) > DanbooruMaxSeen {
				doc.Seen = doc.Seen[len(doc.Seen)-DanbooruMaxSeen:]
			}
			s.list = doc.Seen
			for _, id := range s.list {
				s.set[id] = struct{}{}
			}
		}
	}
	s.loaded = true
}

func (s *seenStore) remember(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	if _, ok := s.set[id]; ok {
		return
	}
	s.list = append(s.list, id)
	s.set[id] = struct{}{}
	for len(s.list) > DanbooruMaxSeen {
		old := s.list[0]
		s.list = s.list[1:]
		delete(s.set, old)
	}
	doc := struct {
		Seen []int64 `json:"seen"`
	}{Seen: s.list}
	buf, err := json.Marshal(doc)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, buf, 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, s.path)
}

func (s *seenStore) has(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	_, ok := s.set[id]
	return ok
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

func danbooruCurlJSON(ctx context.Context, rawurl string) ([]byte, error) {
	return booruCurlJSON(ctx, "Danbooru", rawurl)
}

func booruCurlJSON(ctx context.Context, siteName, rawurl string) ([]byte, error) {
	args := []string{
		"-sS", "-A", DanbooruUA, "--max-time", "30",
		"-H", "Accept: application/json",
		"-w", "\n__HTTP__:%{http_code}",
		rawurl,
	}
	out, errb, rc := curlExec(ctx, args, 30*time.Second)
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

func danbooruCurlDownload(ctx context.Context, rawurl string) ([]byte, error) {
	return booruCurlDownload(ctx, rawurl, DanbooruBase+"/")
}

func booruCurlDownload(ctx context.Context, rawurl, referer string) ([]byte, error) {
	args := []string{
		"-sS", "-A", DanbooruUA, "-f", "--max-time", "90",
		"--max-filesize", strconv.Itoa(DanbooruMaxImageBytes),
		"-H", "Referer: " + referer,
		rawurl,
	}
	out, errb, rc := curlExec(ctx, args, 90*time.Second)
	if rc != 0 {
		detail := lastLine(errb)
		if detail == "" {
			detail = fmt.Sprintf("图片下载失败（退出码 %d）", rc)
		}
		return nil, errors.New(detail)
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

var danbooruAPILock sync.Mutex
var danbooruLastAPI time.Time

func danbooruAPIGet(ctx context.Context, rawurl string) ([]byte, error) {
	danbooruAPILock.Lock()
	defer danbooruAPILock.Unlock()
	if wait := DanbooruAPIInterval - time.Since(danbooruLastAPI); wait > 0 {
		Sleep(ctx, wait)
	}
	danbooruLastAPI = time.Now()
	return danbooruCurlJSON(ctx, rawurl)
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

// PickDanbooruPost picks a random unseen static-image post.
func PickDanbooruPost(ctx context.Context, tags []string, login, apiKey string) (DanbooruPost, error) {
	// NOTE: /posts/random.json rejects more than 2 search tags (HTTP 422), so the
	// blacklist is applied locally after each random draw instead of via -tag.
	rawurl := danbooruRandomURL(tags, login, apiKey)
	for attempt := 0; attempt < 8; attempt++ {
		body, err := danbooruAPIGet(ctx, rawurl)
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
		if danbooruSeen.has(post.ID) {
			continue
		}
		danbooruSeen.remember(post.ID)
		return post, nil
	}
	return DanbooruPost{}, errors.New("连续抽到的图片都已获取过或不是静态图片，请稍后再试或换一批标签")
}

// DownloadDanbooruImage downloads a post image into memory.
func DownloadDanbooruImage(ctx context.Context, post DanbooruPost) (string, []byte, error) {
	imgURL := post.LargeFileURL
	if imgURL == "" {
		imgURL = post.FileURL
	}
	if imgURL == "" {
		return "", nil, errors.New("该帖子没有可用的图片地址")
	}
	data, err := danbooruCurlDownload(ctx, imgURL)
	if err != nil {
		if post.FileURL != "" && post.FileURL != imgURL {
			data, err = danbooruCurlDownload(ctx, post.FileURL)
		}
		if err != nil {
			return "", nil, err
		}
	}
	if len(data) < 128 {
		return "", nil, errors.New("图片下载失败（内容为空）")
	}
	ext := strings.ToLower(post.FileExt)
	if ext == "" {
		ext = "jpg"
	}
	name := fmt.Sprintf("danbooru_%d.%s", post.ID, ext)
	data, name = imageconv.Normalize(data, name)
	return name, data, nil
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
