package commands

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/umeabc/irohaiku-tg/internal/core"
	"github.com/umeabc/irohaiku-tg/internal/sources"
)

const WELCOME = "本机器人不对外，使用中任何问题请找 @irohaumegiri\n" +
	"可用命令：\n" +
	"/danbooru - 随机发一张 Danbooru 图片\n" +
	"/cosbooru - 随机发一张 Cosbooru 图片\n" +
	"/setu - 随机发一张 Pixiv 图片\n" +
	"/cos - 随机发一张 cosplay 图片（/cos <数量> 1~9）\n" +
	"/jk - 随机发一张 JK 图片（/jk <数量> 1~9）\n" +
	"/ip - 查询 IP 地址信息\n" +
	"/imgsearch - 以图搜图"

var botStart = time.Now()

func basicStart(ctx context.Context, in core.Input) (core.Result, error) {
	return core.TextResult(WELCOME), nil
}

func basicHelp(ctx context.Context, in core.Input) (core.Result, error) {
	return core.TextResult(WELCOME), nil
}

func basicEcho(ctx context.Context, in core.Input) (core.Result, error) {
	text := strings.TrimSpace(in.Args)
	if text == "" {
		return core.TextResult("用法：/echo <文本>"), nil
	}
	return core.TextResult(text), nil
}

// ---------------- /ping helpers ----------------

func fmtSize(numBytes float64) string {
	const (
		mib = 1024 * 1024
		gib = 1024 * mib
	)
	if numBytes >= gib {
		return fmt.Sprintf("%.1f GiB", numBytes/gib)
	}
	return fmt.Sprintf("%.0f MiB", numBytes/mib)
}

func fmtDuration(seconds float64) string {
	s := int(seconds)
	days := s / 86400
	rem := s % 86400
	hours := rem / 3600
	rem %= 3600
	minutes := rem / 60
	secs := rem % 60
	var parts []string
	if days > 0 {
		parts = append(parts, fmt.Sprintf("%d天", days))
	}
	if hours > 0 {
		parts = append(parts, fmt.Sprintf("%d小时", hours))
	}
	if minutes > 0 {
		parts = append(parts, fmt.Sprintf("%d分", minutes))
	}
	if len(parts) == 0 {
		parts = append(parts, fmt.Sprintf("%d秒", secs))
	}
	return strings.Join(parts, " ")
}

func readProcFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

func readMeminfo() map[string]int64 {
	out := map[string]int64{}
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		key, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		if v, err := strconv.ParseInt(fields[0], 10, 64); err == nil {
			out[strings.TrimSpace(key)] = v * 1024
		}
	}
	return out
}

func osPretty() string {
	raw := readProcFile("/etc/os-release")
	for _, line := range strings.Split(raw, "\n") {
		if strings.HasPrefix(line, "PRETTY_NAME=") {
			v := strings.TrimPrefix(line, "PRETTY_NAME=")
			v = strings.Trim(v, `"'`)
			if v != "" {
				return v
			}
		}
	}
	return runtime.GOOS
}

var (
	publicIPMu    sync.Mutex
	publicIPValue string
	publicIPAt    time.Time
)

const publicIPCache = 600 * time.Second

func getPublicIP(ctx context.Context) string {
	publicIPMu.Lock()
	if publicIPValue != "" && time.Since(publicIPAt) < publicIPCache {
		ip := publicIPValue
		publicIPMu.Unlock()
		return ip
	}
	publicIPMu.Unlock()

	resp, err := sources.Do(ctx, http.MethodGet, "https://api.ipify.org?format=json",
		map[string]string{"User-Agent": "irohaiku-telegram-bot/1.0"}, nil, 5*time.Second)
	if err != nil || resp.Status != 200 {
		return ""
	}
	var doc struct {
		IP string `json:"ip"`
	}
	if err := json.Unmarshal(resp.Body, &doc); err != nil {
		return ""
	}
	ip := strings.TrimSpace(doc.IP)
	if ip == "" {
		return ""
	}
	publicIPMu.Lock()
	publicIPValue = ip
	publicIPAt = time.Now()
	publicIPMu.Unlock()
	return ip
}

func maskIP(ip string) string {
	ip = strings.TrimSpace(ip)
	if strings.Contains(ip, ":") {
		if addr, err := netip.ParseAddr(ip); err == nil {
			s := addr.String()
			parts := strings.Split(s, ":")
			var nonEmpty []string
			for _, p := range parts {
				if p != "" {
					nonEmpty = append(nonEmpty, p)
				}
			}
			head := ""
			switch {
			case len(nonEmpty) >= 2:
				head = nonEmpty[0] + ":" + nonEmpty[1]
			case len(nonEmpty) == 1:
				head = nonEmpty[0]
			}
			if head == "" {
				return "***"
			}
			return head + ":*:*:*:*:*:*"
		}
	}
	parts := strings.Split(ip, ".")
	if len(parts) == 4 {
		allNum := true
		for _, p := range parts {
			if _, err := strconv.Atoi(p); err != nil {
				allNum = false
				break
			}
		}
		if allNum {
			return parts[0] + "." + parts[1] + ".***.***"
		}
	}
	return "***"
}

func botLibraryVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path == "gopkg.in/telebot.v4" && dep.Version != "" {
				return dep.Version
			}
		}
	}
	return "v4.0.1"
}

func collectStatus(ctx context.Context) string {
	var lines []string

	lines = append(lines, "系统："+osPretty())

	if kernel := strings.TrimSpace(readProcFile("/proc/sys/kernel/osrelease")); kernel != "" {
		lines = append(lines, "内核："+kernel)
	}

	if uptimeRaw := readProcFile("/proc/uptime"); uptimeRaw != "" {
		fields := strings.Fields(uptimeRaw)
		if len(fields) > 0 {
			if up, err := strconv.ParseFloat(fields[0], 64); err == nil {
				lines = append(lines, "运行时间："+fmtDuration(up))
			}
		}
	}

	if loadRaw := strings.TrimSpace(readProcFile("/proc/loadavg")); loadRaw != "" {
		fields := strings.Fields(loadRaw)
		if len(fields) >= 3 {
			l1, _ := strconv.ParseFloat(fields[0], 64)
			l5, _ := strconv.ParseFloat(fields[1], 64)
			l15, _ := strconv.ParseFloat(fields[2], 64)
			lines = append(lines, fmt.Sprintf("CPU：%d 核 · 负载 %.2f / %.2f / %.2f", runtime.NumCPU(), l1, l5, l15))
		}
	}

	if mem := readMeminfo(); len(mem) > 0 {
		total := mem["MemTotal"]
		avail, ok := mem["MemAvailable"]
		if !ok {
			avail = mem["MemFree"]
		}
		used := total - avail
		if used < 0 {
			used = 0
		}
		if total > 0 {
			lines = append(lines, fmt.Sprintf("内存：%s / %s（%.1f%%）", fmtSize(float64(used)), fmtSize(float64(total)), float64(used)/float64(total)*100))
		}
		if swapTotal := mem["SwapTotal"]; swapTotal > 0 {
			swapUsed := swapTotal - mem["SwapFree"]
			if swapUsed < 0 {
				swapUsed = 0
			}
			lines = append(lines, fmt.Sprintf("Swap：%s / %s（%.1f%%）", fmtSize(float64(swapUsed)), fmtSize(float64(swapTotal)), float64(swapUsed)/float64(swapTotal)*100))
		} else {
			lines = append(lines, "Swap：未启用")
		}
	}

	if total, used, ok := diskUsage("/"); ok && total > 0 {
		lines = append(lines, fmt.Sprintf("磁盘 /：%s / %s（%.1f%%）", fmtSize(float64(used)), fmtSize(float64(total)), float64(used)/float64(total)*100))
	}

	lines = append(lines, "Bot 运行时间："+fmtDuration(time.Since(botStart).Seconds()))
	lines = append(lines, fmt.Sprintf("Go：%s · telebot：%s", runtime.Version(), botLibraryVersion()))

	if ip := getPublicIP(ctx); ip != "" {
		lines = append(lines, "公网 IP："+maskIP(ip)+"（已脱敏）")
	} else {
		lines = append(lines, "公网 IP：暂时无法获取")
	}

	return strings.Join(lines, "\n")
}

func basicPing(ctx context.Context, in core.Input) (core.Result, error) {
	return core.TextResult(collectStatus(ctx)), nil
}
