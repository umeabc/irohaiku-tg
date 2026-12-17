package sources

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

const (
	ipAPIURL      = "http://ip-api.com/json/%s"
	ipFields      = "status,message,query,country,countryCode,region,regionName,city,zip,lat,lon,timezone,isp,org,as,asname,reverse,mobile,proxy,hosting"
	ipCacheTTL    = 600 * time.Second
	ipCacheMax    = 128
	ipMinInterval = 1400 * time.Millisecond
)

type ipCacheEntry struct {
	expires time.Time
	text    string
}

var (
	ipCacheMu    sync.Mutex
	ipCache      = map[string]ipCacheEntry{}
	ipThrottleMu sync.Mutex
	ipLast       time.Time
)

// ValidateIP validates and normalises an IP address.
func ValidateIP(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("缺少 IP 地址")
	}
	addr, err := netip.ParseAddr(text)
	if err != nil {
		return "", errors.New("无效的 IP 地址（请输入 IPv4 或 IPv6 地址）")
	}
	return addr.String(), nil
}

// QueryIP returns the formatted ip-api.com result for an IP.
func QueryIP(ctx context.Context, ip string) (string, error) {
	now := time.Now()
	ipCacheMu.Lock()
	if entry, ok := ipCache[ip]; ok && entry.expires.After(now) {
		ipCacheMu.Unlock()
		return entry.text, nil
	}
	ipCacheMu.Unlock()

	ipThrottleMu.Lock()
	if wait := ipMinInterval - time.Since(ipLast); wait > 0 {
		Sleep(ctx, wait)
	}
	ipLast = time.Now()
	ipThrottleMu.Unlock()

	headers := map[string]string{"User-Agent": BotUA, "Accept": "application/json"}
	resp, err := Do(ctx, http.MethodGet, fmt.Sprintf(ipAPIURL, ip)+"?lang=zh-CN&fields="+ipFields, headers, nil, 15*time.Second)
	if err != nil {
		return "", errors.New("请求 ip-api.com 失败：网络错误")
	}
	if resp.Status == 429 {
		return "", errors.New("ip-api.com 请求过于频繁，请稍后再试")
	}
	if resp.Status != 200 {
		return "", fmt.Errorf("ip-api.com 返回 HTTP %d", resp.Status)
	}
	dec := json.NewDecoder(bytes.NewReader(resp.Body))
	dec.UseNumber()
	var data map[string]any
	if err := dec.Decode(&data); err != nil {
		return "", errors.New("ip-api.com 返回内容无法解析")
	}
	if str(data["status"]) != "success" {
		message := str(data["message"])
		if message == "" {
			message = "查询失败"
		}
		friendly := map[string]string{
			"private range":  "该 IP 属于私有/内网地址，无法查询",
			"reserved range": "该 IP 属于保留地址，无法查询",
			"invalid query":  "无效的 IP 地址",
			"quota exceeded": "查询配额已用尽，请稍后再试",
		}
		if f, ok := friendly[message]; ok {
			message = f
		}
		return "", errors.New(message)
	}
	text := formatIPResult(data)
	ipCacheMu.Lock()
	ipCache[ip] = ipCacheEntry{expires: time.Now().Add(ipCacheTTL), text: text}
	if len(ipCache) > ipCacheMax {
		oldestKey := ""
		var oldest time.Time
		for k, v := range ipCache {
			if oldestKey == "" || v.expires.Before(oldest) {
				oldestKey, oldest = k, v.expires
			}
		}
		delete(ipCache, oldestKey)
	}
	ipCacheMu.Unlock()
	return text, nil
}

func str(v any) string {
	if v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	case bool:
		if t {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprint(t)
	}
}

func yesNo(v any) string {
	switch t := v.(type) {
	case bool:
		if t {
			return "是"
		}
		return "否"
	case nil:
		return "否"
	default:
		if str(v) == "" || str(v) == "false" || str(v) == "0" {
			return "否"
		}
		return "是"
	}
}

func formatIPResult(data map[string]any) string {
	county := str(data["country"])
	cc := str(data["countryCode"])
	region := str(data["regionName"])
	regionCode := str(data["region"])
	city := str(data["city"])
	zipCode := str(data["zip"])
	tz := str(data["timezone"])
	isp := str(data["isp"])
	org := str(data["org"])
	asn := str(data["as"])
	asname := str(data["asname"])
	reverse := str(data["reverse"])

	lines := []string{"IP：" + str(data["query"])}
	if county != "" {
		line := "国家/地区：" + county
		if cc != "" {
			line += "（" + cc + "）"
		}
		lines = append(lines, line)
	}
	if region != "" {
		line := "省/州：" + region
		if regionCode != "" {
			line += "（" + regionCode + "）"
		}
		lines = append(lines, line)
	}
	if city != "" {
		lines = append(lines, "城市："+city)
	}
	if zipCode != "" {
		lines = append(lines, "邮编："+zipCode)
	}
	if tz != "" {
		lines = append(lines, "时区："+tz)
	}
	if isp != "" {
		lines = append(lines, "ISP："+isp)
	}
	if org != "" && org != isp {
		lines = append(lines, "组织："+org)
	}
	if asn != "" {
		line := "ASN：" + asn
		if asname != "" {
			line += "（" + asname + "）"
		}
		lines = append(lines, line)
	}
	if reverse != "" {
		lines = append(lines, "反向 DNS："+reverse)
	}
	if data["lat"] != nil && data["lon"] != nil {
		lines = append(lines, "经纬度："+str(data["lat"])+", "+str(data["lon"]))
	}
	lines = append(lines, fmt.Sprintf("属性：代理 %s · 移动网络 %s · 数据中心 %s",
		yesNo(data["proxy"]), yesNo(data["mobile"]), yesNo(data["hosting"])))
	return strings.Join(lines, "\n")
}

// ---------------- PNG card rendering ----------------

var fontCandidates = [][2]string{
	{"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc", "/usr/share/fonts/opentype/noto/NotoSansCJK-Bold.ttc"},
	{"/usr/share/fonts/opentype/noto/NotoSansCJK-Medium.ttc", "/usr/share/fonts/opentype/noto/NotoSansCJK-Bold.ttc"},
	{"/usr/share/fonts/truetype/wqy/wqy-microhei.ttc", "/usr/share/fonts/truetype/wqy/wqy-microhei.ttc"},
	{"/usr/share/fonts/truetype/wqy/wqy-zenhei.ttc", "/usr/share/fonts/truetype/wqy/wqy-zenhei.ttc"},
}

func pickFont(file string) (*opentype.Font, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	if col, err := opentype.ParseCollection(data); err == nil && col.NumFonts() > 0 {
		return col.Font(0)
	}
	return opentype.Parse(data)
}

func findFontFiles() (string, string, error) {
	for _, pair := range fontCandidates {
		if pathExists(pair[0]) {
			bold := pair[1]
			if !pathExists(bold) {
				bold = pair[0]
			}
			return pair[0], bold, nil
		}
	}
	// Fallback: walk /usr/share/fonts.
	var all []string
	_ = filepath.WalkDir("/usr/share/fonts", func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		all = append(all, path)
		return nil
	})
	sort.Strings(all)
	for _, pattern := range []string{"CJK", "wqy", ".ttf", ".otf"} {
		for _, p := range all {
			low := strings.ToLower(p)
			switch pattern {
			case "CJK":
				if strings.Contains(p, "CJK") && strings.HasSuffix(low, ".ttc") {
					return p, p, nil
				}
			case "wqy":
				if strings.Contains(strings.ToLower(filepath.Base(p)), "wqy") && strings.HasSuffix(low, ".ttc") {
					return p, p, nil
				}
			default:
				if strings.HasSuffix(low, pattern) {
					return p, p, nil
				}
			}
		}
	}
	return "", "", errors.New("系统缺少可用字体（请安装 fonts-noto-cjk）")
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// RenderIPCard renders the /ip text result as a PNG (used for AstrBot bridge).
func RenderIPCard(text, title string) ([]byte, error) {
	regularPath, boldPath, err := findFontFiles()
	if err != nil {
		return nil, err
	}
	titleFont, err := pickFont(boldPath)
	if err != nil {
		return nil, fmt.Errorf("加载字体失败: %w", err)
	}
	bodyFont, err := pickFont(regularPath)
	if err != nil {
		return nil, fmt.Errorf("加载字体失败: %w", err)
	}
	titleFace, err := opentype.NewFace(titleFont, &opentype.FaceOptions{Size: 34, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		return nil, err
	}
	defer titleFace.Close()
	bodyFace, err := opentype.NewFace(bodyFont, &opentype.FaceOptions{Size: 26, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		return nil, err
	}
	defer bodyFace.Close()

	const (
		width      = 900
		pad        = 44
		titleSize  = 34
		bodySize   = 26
		lineGap    = 14
		maxTextW   = width - pad*2
	)

	// Wrap per wrap unit (rune) like the Pillow implementation.
	var lines []string
	for _, rawLine := range splitLinesOrEmpty(text) {
		if rawLine == "" {
			lines = append(lines, "")
			continue
		}
		cur := make([]rune, 0, len(rawLine))
		for _, ch := range rawLine {
			cand := string(append(append([]rune{}, cur...), ch))
			if font.MeasureString(bodyFace, cand).Ceil() <= maxTextW {
				cur = append(cur, ch)
			} else {
				if len(cur) > 0 {
					lines = append(lines, string(cur))
				}
				cur = []rune{ch}
			}
		}
		if len(cur) > 0 {
			lines = append(lines, string(cur))
		}
	}
	lineHeight := bodySize + lineGap
	headerHeight := titleSize + 34
	lineCount := len(lines)
	if lineCount < 1 {
		lineCount = 1
	}
	height := pad + headerHeight + 16 + lineCount*lineHeight + pad - lineGap

	img := image.NewRGBA(image.Rect(0, 0, width, height))
	white := image.NewUniform(color.RGBA{0xff, 0xff, 0xff, 0xff})
	draw.Draw(img, img.Bounds(), white, image.Point{}, draw.Src)

	blue := image.NewUniform(color.RGBA{0x25, 0x63, 0xeb, 0xff})
	draw.Draw(img, image.Rect(0, 0, width, 8), blue, image.Point{}, draw.Src)

	ink := image.NewUniform(color.RGBA{0x11, 0x18, 0x27, 0xff})
	titleMetrics := titleFace.Metrics()
	bodyMetrics := bodyFace.Metrics()

	// Title
	titleDrawer := &font.Drawer{
		Dst:  img,
		Src:  ink,
		Face: titleFace,
		Dot:  fixed.P(pad, pad+titleMetrics.Ascent.Ceil()),
	}
	titleDrawer.DrawString(title)

	// Divider
	dividerY := pad + headerHeight - 14
	gray := image.NewUniform(color.RGBA{0xe5, 0xe7, 0xeb, 0xff})
	draw.Draw(img, image.Rect(pad, dividerY, width-pad, dividerY+2), gray, image.Point{}, draw.Src)

	y := pad + headerHeight + 16
	for _, line := range lines {
		if line != "" {
			drawer := &font.Drawer{
				Dst:  img,
				Src:  ink,
				Face: bodyFace,
				Dot:  fixed.P(pad, y+bodyMetrics.Ascent.Ceil()),
			}
			drawer.DrawString(line)
		}
		y += lineHeight
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func splitLinesOrEmpty(text string) []string {
	if text == "" {
		return []string{""}
	}
	lines := strings.Split(text, "\n")
	if len(lines) == 0 {
		return []string{""}
	}
	return lines
}
