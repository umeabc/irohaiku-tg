// Package config loads the bot configuration from .env and process environment.
// Variable names are kept identical to the former NoneBot deployment.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

// TelegramBot mirrors one entry of TELEGRAM_BOTS.
type TelegramBot struct {
	Token     string `json:"token"`
	APIServer string `json:"api_server"`
	IsWebhook bool   `json:"is_webhook"`
}

// Config is the full runtime configuration.
type Config struct {
	TelegramToken     string
	TelegramAPIServer string
	Proxy             string

	JkapiKey      string
	SaucenaoKey   string
	DanbooruLogin string
	DanbooruKey   string

	BridgeToken      string
	BridgePath       string
	BridgeHealthPath string
	BridgeBotID      string
	BridgeUserID     int64
	BridgeChatID     int64
	BridgeChatType   string
	BridgeChatTitle  string
	BridgeUserName   string
	BridgeUserUser   string
	BridgeAllowed    []string
	BridgeTimeout    time.Duration

	BridgeMaxCommandChars  int
	BridgeMaxResponseChars int
	BridgeMaxImages        int
	BridgeMaxImageBytes    int
	BridgeCaptureImages    bool

	Host string
	Port string
}

type loader struct {
	file map[string]string
}

func (l *loader) get(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	if v, ok := l.file[key]; ok {
		return v
	}
	return def
}

func (l *loader) getFloat(key string, def float64) (float64, error) {
	raw := strings.TrimSpace(l.get(key, ""))
	if raw == "" {
		return def, nil
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("%s 不是合法数字: %q", key, raw)
	}
	return f, nil
}

func (l *loader) getInt64(key string, def int64) (int64, error) {
	raw := strings.TrimSpace(l.get(key, ""))
	if raw == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s 不是合法整数: %q", key, raw)
	}
	return n, nil
}

func (l *loader) getInt(key string, def int) (int, error) {
	raw := strings.TrimSpace(l.get(key, ""))
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s 不是合法整数: %q", key, raw)
	}
	return n, nil
}

func (l *loader) getBool(key string, def bool) bool {
	raw := strings.ToLower(strings.TrimSpace(l.get(key, "")))
	switch raw {
	case "":
		return def
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// Load reads envFile (if present) and overlays process environment values.
func Load(envFile string) (*Config, error) {
	fileVals := map[string]string{}
	if envFile == "" {
		envFile = ".env"
	}
	if _, err := os.ReadFile(envFile); err == nil {
		if vals, err := godotenv.Read(envFile); err == nil {
			fileVals = vals
		} else {
			return nil, fmt.Errorf("解析 %s 失败: %w", envFile, err)
		}
	}
	l := &loader{file: fileVals}

	cfg := &Config{
		Proxy:         l.get("TELEGRAM_PROXY", ""),
		JkapiKey:      strings.TrimSpace(l.get("JKAPI_KEY", "")),
		SaucenaoKey:   strings.TrimSpace(l.get("SAUCENAO_API_KEY", "")),
		DanbooruLogin: l.get("DANBOORU_LOGIN", ""),
		DanbooruKey:   l.get("DANBOORU_API_KEY", ""),

		BridgeToken:      l.get("ASTRBOT_BRIDGE_TOKEN", ""),
		BridgePath:       normPath(l.get("ASTRBOT_BRIDGE_PATH", "/astrbot_bridge/invoke")),
		BridgeHealthPath: normPath(l.get("ASTRBOT_BRIDGE_HEALTH_PATH", "/astrbot_bridge/health")),
		BridgeBotID:      l.get("ASTRBOT_BRIDGE_BOT_ID", ""),
		BridgeChatType:   l.get("ASTRBOT_BRIDGE_CHAT_TYPE", "private"),
		BridgeChatTitle:  l.get("ASTRBOT_BRIDGE_CHAT_TITLE", "AstrBot Bridge"),
		BridgeUserName:   l.get("ASTRBOT_BRIDGE_USER_NAME", "AstrBot"),
		BridgeUserUser:   l.get("ASTRBOT_BRIDGE_USER_USERNAME", ""),

		Host: l.get("HOST", "127.0.0.1"),
		Port: l.get("PORT", "8080"),
	}

	botsRaw := strings.TrimSpace(l.get("TELEGRAM_BOTS", ""))
	if botsRaw == "" {
		return nil, errors.New("TELEGRAM_BOTS 未配置")
	}
	var bots []TelegramBot
	if err := json.Unmarshal([]byte(botsRaw), &bots); err != nil {
		return nil, fmt.Errorf("TELEGRAM_BOTS 不是合法 JSON: %w", err)
	}
	if len(bots) == 0 || strings.TrimSpace(bots[0].Token) == "" {
		return nil, errors.New("TELEGRAM_BOTS 中没有有效的 bot token")
	}
	cfg.TelegramToken = strings.TrimSpace(bots[0].Token)
	cfg.TelegramAPIServer = strings.TrimSpace(bots[0].APIServer)

	if allowed := strings.TrimSpace(l.get("ASTRBOT_BRIDGE_ALLOWED_COMMANDS", "")); allowed != "" {
		if err := json.Unmarshal([]byte(allowed), &cfg.BridgeAllowed); err != nil {
			return nil, fmt.Errorf("ASTRBOT_BRIDGE_ALLOWED_COMMANDS 不是合法 JSON: %w", err)
		}
	}

	var err error
	if cfg.BridgeUserID, err = l.getInt64("ASTRBOT_BRIDGE_USER_ID", 0); err != nil {
		return nil, err
	}
	if cfg.BridgeChatID, err = l.getInt64("ASTRBOT_BRIDGE_CHAT_ID", 0); err != nil {
		return nil, err
	}
	timeoutSeconds, err := l.getFloat("ASTRBOT_BRIDGE_TIMEOUT_SECONDS", 85)
	if err != nil {
		return nil, err
	}
	if timeoutSeconds <= 0 {
		timeoutSeconds = 85
	}
	cfg.BridgeTimeout = time.Duration(timeoutSeconds * float64(time.Second))

	if cfg.BridgeMaxCommandChars, err = l.getInt("ASTRBOT_BRIDGE_MAX_COMMAND_CHARS", 4000); err != nil {
		return nil, err
	}
	if cfg.BridgeMaxResponseChars, err = l.getInt("ASTRBOT_BRIDGE_MAX_RESPONSE_CHARS", 20000); err != nil {
		return nil, err
	}
	if cfg.BridgeMaxImages, err = l.getInt("ASTRBOT_BRIDGE_MAX_IMAGES", 4); err != nil {
		return nil, err
	}
	if cfg.BridgeMaxImageBytes, err = l.getInt("ASTRBOT_BRIDGE_MAX_IMAGE_BYTES", 5*1024*1024); err != nil {
		return nil, err
	}
	cfg.BridgeCaptureImages = l.getBool("ASTRBOT_BRIDGE_CAPTURE_IMAGES", true)
	return cfg, nil
}

// CommandHead strips a leading command prefix ("/") and returns the first token,
// mirroring the bridge plugin's whitelist check.
func CommandHead(command string) string {
	text := strings.TrimSpace(command)
	if strings.HasPrefix(text, "/") {
		text = strings.TrimLeft(strings.TrimPrefix(text, "/"), " \t")
	}
	if i := strings.IndexAny(text, " \t\r\n"); i >= 0 {
		text = text[:i]
	}
	return text
}

func normPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		return "/" + p
	}
	return p
}
