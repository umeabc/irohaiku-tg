// Package bridge implements the AstrBot bridge HTTP API (same contract as the
// former NoneBot plugin): POST /astrbot_bridge/invoke and GET /astrbot_bridge/health.
package bridge

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/umeabc/irohaiku-tg/internal/config"
	"github.com/umeabc/irohaiku-tg/internal/core"
)

const maxBodyBytes = 256 * 1024

// Server serves the bridge endpoints.
type Server struct {
	cfg    *config.Config
	disp   *core.Dispatcher
	sem    chan struct{}
	selfID string
}

// New creates a bridge server.
func New(cfg *config.Config, disp *core.Dispatcher) *Server {
	selfID := ""
	if i := strings.Index(cfg.TelegramToken, ":"); i > 0 {
		selfID = cfg.TelegramToken[:i]
	}
	return &Server{cfg: cfg, disp: disp, sem: make(chan struct{}, 4), selfID: selfID}
}

// Handler returns the HTTP handler for the bridge routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(s.cfg.BridgeHealthPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"service": "nonebot_plugin_astrbot_bridge",
			"version": "0.2.0",
		})
	})
	mux.HandleFunc(s.cfg.BridgePath, s.handleInvoke)
	return mux
}

func (s *Server) configProblem() string {
	if s.cfg.BridgeToken == "" {
		return "ASTRBOT_BRIDGE_TOKEN 未配置"
	}
	if s.cfg.BridgeUserID <= 0 {
		return "ASTRBOT_BRIDGE_USER_ID 必须是正整数"
	}
	chatID := s.cfg.BridgeChatID
	if chatID == 0 {
		chatID = s.cfg.BridgeUserID
	}
	if s.cfg.BridgeChatType == "private" && chatID != s.cfg.BridgeUserID {
		return "私聊模式下 ASTRBOT_BRIDGE_CHAT_ID 应留空或等于 ASTRBOT_BRIDGE_USER_ID"
	}
	return ""
}

func (s *Server) allowed(command string) bool {
	if len(s.cfg.BridgeAllowed) == 0 {
		return true
	}
	head := strings.ToLower(config.CommandHead(command))
	for _, entry := range s.cfg.BridgeAllowed {
		if strings.TrimSpace(entry) == "" {
			continue
		}
		if strings.ToLower(config.CommandHead(entry)) == head {
			return true
		}
	}
	return false
}

func (s *Server) chatID() int64 {
	if s.cfg.BridgeChatID != 0 {
		return s.cfg.BridgeChatID
	}
	return s.cfg.BridgeUserID
}

func (s *Server) handleInvoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if problem := s.configProblem(); problem != "" {
		slog.Warn("[astrbot-bridge] 配置不完整", "problem", problem)
		writeError(w, http.StatusServiceUnavailable, "not_configured", "bridge is not configured")
		return
	}

	auth := r.Header.Get("Authorization")
	provided := ""
	const bearer = "Bearer "
	if strings.HasPrefix(auth, bearer) {
		provided = strings.TrimSpace(auth[len(bearer):])
	}
	if provided == "" || subtle.ConstantTimeCompare([]byte(provided), []byte(s.cfg.BridgeToken)) != 1 {
		writeError(w, http.StatusUnauthorized, "unauthorized", "")
		return
	}

	if r.ContentLength > maxBodyBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "command_too_long", "")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "")
		return
	}
	if len(body) > maxBodyBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "command_too_long", "")
		return
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var raw any
	if err := dec.Decode(&raw); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "")
		return
	}
	payload, ok := raw.(map[string]any)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "")
		return
	}
	rawCommand, ok := payload["command"].(string)
	if !ok || strings.TrimSpace(rawCommand) == "" {
		writeError(w, http.StatusBadRequest, "empty_command", "")
		return
	}
	command := strings.TrimSpace(rawCommand)
	if utf8.RuneCountInString(command) > s.cfg.BridgeMaxCommandChars {
		writeError(w, http.StatusBadRequest, "command_too_long", "")
		return
	}
	if !s.allowed(command) {
		writeError(w, http.StatusForbidden, "command_not_allowed", "")
		return
	}

	requestID := ""
	if v, ok := payload["request_id"].(string); ok && strings.TrimSpace(v) != "" {
		requestID = strings.TrimSpace(v)
		if rs := []rune(requestID); len(rs) > 128 {
			requestID = string(rs[:128])
		}
	} else {
		requestID = randomHex(16)
	}

	// Single-bot deployment: ASTRBOT_BRIDGE_BOT_ID, when set, must match the
	// configured Telegram bot token prefix.
	if s.cfg.BridgeBotID != "" && s.cfg.BridgeBotID != s.selfID {
		writeError(w, http.StatusServiceUnavailable, "no_bot", "指定的 Telegram bot 未连接")
		return
	}

	// Acquire the concurrency slot (4, like the NoneBot plugin).
	select {
	case s.sem <- struct{}{}:
	case <-r.Context().Done():
		return
	}
	defer func() { <-s.sem }()

	head, args := splitCommand(command)
	in := core.Input{
		Command: head,
		Args:    args,
		ChatID:  s.chatID(),
		UserID:  s.cfg.BridgeUserID,
		Bridge:  true,
	}

	started := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.BridgeTimeout)
	defer cancel()

	type dispatchResult struct {
		res core.Result
		err error
	}
	done := make(chan dispatchResult, 1)
	go func() {
		res, err := s.disp.Dispatch(ctx, in)
		done <- dispatchResult{res, err}
	}()

	var res core.Result
	select {
	case <-ctx.Done():
		slog.Warn("[astrbot-bridge] 指令执行超时", "request_id", requestID, "head", head)
		writeError(w, http.StatusGatewayTimeout, "timeout", "")
		return
	case out := <-done:
		if out.err != nil {
			slog.Error("[astrbot-bridge] 指令执行异常", "request_id", requestID, "head", head, "err", out.err)
			writeError(w, http.StatusInternalServerError, "internal_error", "")
			return
		}
		res = out.res
	}

	elapsed := time.Since(started).Milliseconds()
	messages := s.buildMessages(res)
	slog.Info("[astrbot-bridge] 执行完成", "request_id", requestID, "head", head, "items", len(messages), "elapsed_ms", elapsed)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"request_id": requestID,
		"messages":   messages,
		"elapsed_ms": elapsed,
	})
}

func splitCommand(command string) (head, args string) {
	text := strings.TrimSpace(command)
	if strings.HasPrefix(text, "/") {
		text = strings.TrimLeft(strings.TrimPrefix(text, "/"), " \t")
	}
	if i := strings.IndexAny(text, " \t\r\n"); i >= 0 {
		return text[:i], strings.TrimSpace(text[i+1:])
	}
	return text, ""
}

func (s *Server) buildMessages(res core.Result) []map[string]any {
	items := make([]map[string]any, 0)
	remaining := s.cfg.BridgeMaxResponseChars
	if remaining < 1 {
		remaining = 1
	}
	truncated := false
	imageCount := 0
	for _, item := range res.Items {
		captured := false
		if item.Image != nil && len(item.Image.Data) > 0 &&
			s.cfg.BridgeCaptureImages && s.cfg.BridgeMaxImages > 0 &&
			imageCount < s.cfg.BridgeMaxImages && len(item.Image.Data) <= s.cfg.BridgeMaxImageBytes {
			items = append(items, map[string]any{
				"type":   "image",
				"base64": base64.StdEncoding.EncodeToString(item.Image.Data),
			})
			imageCount++
			captured = true
		}
		text := item.Text
		if item.Image != nil && !captured {
			if text != "" {
				text = text + "\n[图片]"
			} else {
				text = "[图片]"
			}
		}
		if text == "" {
			continue
		}
		if remaining <= 0 {
			truncated = true
			break
		}
		if rs := []rune(text); len(rs) > remaining {
			text = string(rs[:remaining])
			truncated = true
		}
		if text != "" {
			items = append(items, map[string]any{"type": "text", "text": text})
			remaining -= utf8.RuneCountInString(text)
		}
	}
	if truncated {
		items = append(items, map[string]any{"type": "text", "text": "（响应过长，已截断）"})
	}
	return items
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func writeError(w http.ResponseWriter, status int, code, detail string) {
	body := map[string]any{"ok": false, "error": code}
	if detail != "" {
		body["detail"] = detail
	}
	writeJSON(w, status, body)
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
