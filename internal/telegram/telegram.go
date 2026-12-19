// Package telegram is the Telegram frontend built on telebot v4.
package telegram

import (
	"bytes"
	"context"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	tele "gopkg.in/telebot.v4"

	"github.com/umeabc/irohaiku-tg/internal/commands"
	"github.com/umeabc/irohaiku-tg/internal/config"
	"github.com/umeabc/irohaiku-tg/internal/core"
	"github.com/umeabc/irohaiku-tg/internal/imageconv"
)

const maxTelegramFileBytes = 10 * 1024 * 1024

// Bot wraps the telebot instance and the shared dispatcher.
type Bot struct {
	API  *tele.Bot
	cfg  *config.Config
	disp *core.Dispatcher
}

// New creates the Telegram bot (does not start polling yet).
func New(cfg *config.Config, disp *core.Dispatcher) (*Bot, error) {
	// Allow headroom over 25s long polling, but never hang on an upload.
	client := &http.Client{Timeout: 90 * time.Second}
	if cfg.Proxy != "" {
		proxyURL, err := url.Parse(cfg.Proxy)
		if err != nil {
			return nil, fmt.Errorf("TELEGRAM_PROXY 无效: %w", err)
		}
		client.Transport = &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	}
	pref := tele.Settings{
		Token:  cfg.TelegramToken,
		URL:    strings.TrimRight(cfg.TelegramAPIServer, "/"),
		Poller: &tele.LongPoller{Timeout: 25 * time.Second},
		Client: client,
		OnError: func(err error, c tele.Context) {
			slog.Error("telegram handler error", "err", err)
		},
	}
	api, err := tele.NewBot(pref)
	if err != nil {
		return nil, err
	}
	slog.Info("Telegram: bot initialized", "id", api.Me.ID, "username", api.Me.Username)
	b := &Bot{API: api, cfg: cfg, disp: disp}
	b.register()
	return b, nil
}

// Start registers the command menu and starts long polling (blocking).
func (t *Bot) Start() {
	t.setMenu()
	slog.Info("Telegram: long polling started")
	t.API.Start()
}

// Stop stops the bot.
func (t *Bot) Stop() {
	t.API.Stop()
}

func (t *Bot) setMenu() {
	cmds := []tele.Command{
		{Text: "start", Description: "开始使用"},
		{Text: "danbooru", Description: "随机获取一张 Danbooru 图片"},
		{Text: "cosbooru", Description: "随机获取一张 Cosbooru 图片"},
		{Text: "setu", Description: "随机获取一张 Pixiv 图片"},
		{Text: "cos", Description: "随机获取一张 cosplay 图片"},
		{Text: "jk", Description: "随机获取一张 JK 图片"},
		{Text: "ip", Description: "查询 IP 地址信息"},
		{Text: "imgsearch", Description: "以图搜图"},
	}
	if err := t.API.SetCommands(cmds); err != nil {
		slog.Warn("Telegram: 设置命令菜单失败", "err", err)
	} else {
		slog.Info("Telegram: 命令菜单已更新")
	}
}

func (t *Bot) register() {
	t.API.Handle("/start", t.makeCmd("start"))
	t.API.Handle("/help", t.makeCmd("help"))
	t.API.Handle("/ping", t.makeCmd("ping"))
	t.API.Handle("/echo", t.makeCmd("echo"))
	t.API.Handle("/danbooru", t.makeCmd("danbooru"))
	t.API.Handle("/cosbooru", t.makeCmd("cosbooru"))
	t.API.Handle("/setu", t.makeCmd("setu"))
	t.API.Handle("/cos", t.makeCmd("cos"))
	t.API.Handle("/jk", t.makeCmd("jk"))
	t.API.Handle("/saoji", t.makeCmd("saoji"))
	t.API.Handle("/ip", t.makeCmd("ip"))
	t.API.Handle("/imgsearch", t.makeCmd("imgsearch"))

	t.API.Handle(tele.OnText, t.onText)
	t.API.Handle(tele.OnPhoto, t.onMedia)
	t.API.Handle(tele.OnDocument, t.onMedia)
	t.API.Handle(tele.OnAnimation, t.onMedia)
	t.API.Handle(tele.OnSticker, t.onMedia)
}

func (t *Bot) makeCmd(name string) tele.HandlerFunc {
	return func(c tele.Context) error {
		m := c.Message()
		if m == nil {
			return nil
		}
		in := t.inputFromMessage(m, name)
		in.Args = strings.TrimSpace(m.Payload)
		if name == "imgsearch" || name == "搜图" {
			in.FileID = fileIDFromMessage(m)
		}
		t.run(c, in)
		return nil
	}
}

func (t *Bot) inputFromMessage(m *tele.Message, name string) core.Input {
	var chatID, userID int64
	if m.Chat != nil {
		chatID = m.Chat.ID
	}
	if m.Sender != nil {
		userID = m.Sender.ID
	}
	return core.Input{
		Command:  name,
		ChatID:   chatID,
		UserID:   userID,
		ThreadID: m.ThreadID,
	}
}

func (t *Bot) run(c tele.Context, in core.Input) {
	in.DownloadFile = t.downloadFile
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	res, err := t.disp.Dispatch(ctx, in)
	if err != nil {
		slog.Error("command failed", "cmd", in.Command, "err", err)
		return
	}
	t.sendResult(ctx, c, res, in)
}

func (t *Bot) sendResult(ctx context.Context, c tele.Context, res core.Result, in core.Input) {
	var prepared [][]byte
	albumSent := false
	if res.Album {
		// telebot applies one parse mode to all album captions.
		opts := &tele.SendOptions{ThreadID: in.ThreadID}
		for _, item := range res.Items {
			if item.Image != nil && item.HTML {
				opts.ParseMode = tele.ModeHTML
				break
			}
		}
		prepared = make([][]byte, len(res.Items))
		var album tele.Album
		for i, item := range res.Items {
			if item.Image == nil || imageconv.IsGIF(item.Image.Data) {
				continue
			}
			data, ok := prepareTelegramPhoto(ctx, item.Image.Data, false)
			if !ok {
				continue
			}
			prepared[i] = data
			if opts.ParseMode == tele.ModeHTML && !item.HTML {
				item.Text = html.EscapeString(item.Text)
			}
			album = append(album, telegramPhoto(item, data))
		}
		if len(album) >= 2 {
			if err := c.SendAlbum(album, opts); err == nil {
				albumSent = true
			} else {
				slog.Warn("Telegram: 发送相册失败，改为逐条发送", "err", err)
			}
		}
	}
	for i, item := range res.Items {
		var data []byte
		if res.Album {
			data = prepared[i]
			if albumSent && data != nil {
				continue
			}
		} else if item.Image != nil {
			data, _ = prepareTelegramPhoto(ctx, item.Image.Data, false)
		}
		t.sendItem(ctx, c, item, in, data)
	}
}

func telegramPhoto(item core.Item, data []byte) *tele.Photo {
	return &tele.Photo{
		File:       tele.FromReader(bytes.NewReader(data)),
		Caption:    item.Text,
		HasSpoiler: item.Spoiler,
	}
}

func itemOptions(item core.Item, in core.Input) *tele.SendOptions {
	opts := &tele.SendOptions{ThreadID: in.ThreadID}
	if item.HTML {
		opts.ParseMode = tele.ModeHTML
	}
	return opts
}

func (t *Bot) sendDocumentItem(c tele.Context, item core.Item, in core.Input) {
	// Telegram documents cannot hide their contents. Guard every fallback
	// here, including rejected animations and photos omitted from an album.
	if item.Spoiler {
		if err := c.Send("剧透图片发送失败，为保留遮挡效果，未发送原文件。", &tele.SendOptions{ThreadID: in.ThreadID}); err != nil {
			slog.Error("Telegram: 无法发送剧透图片失败提示", "err", err)
		}
		return
	}
	doc := &tele.Document{
		File:     tele.FromReader(bytes.NewReader(item.Image.Data)),
		Caption:  item.Text,
		FileName: item.Image.Name,
	}
	if err := c.Send(doc, itemOptions(item, in)); err != nil {
		slog.Error("Telegram: 发送文档失败", "err", err)
	}
}

func (t *Bot) sendItem(ctx context.Context, c tele.Context, item core.Item, in core.Input, data []byte) {
	opts := itemOptions(item, in)
	if item.Image == nil {
		if item.Text != "" {
			if err := c.Send(item.Text, opts); err != nil {
				slog.Error("Telegram: 发送文本失败", "err", err)
			}
		}
		return
	}
	if imageconv.IsGIF(item.Image.Data) {
		anim := &tele.Animation{
			File:       tele.FromReader(bytes.NewReader(item.Image.Data)),
			Caption:    item.Text,
			HasSpoiler: item.Spoiler,
		}
		if err := c.Send(anim, opts); err == nil {
			return
		} else {
			slog.Warn("Telegram: 发送动图失败", "err", err)
		}
	} else if data != nil {
		if err := c.Send(telegramPhoto(item, data), opts); err == nil {
			return
		} else {
			slog.Warn("Telegram: 发送图片失败", "err", err)
		}
		if item.Spoiler {
			if smaller, ok := prepareTelegramPhoto(ctx, data, true); ok {
				if err := c.Send(telegramPhoto(item, smaller), opts); err == nil {
					return
				} else {
					slog.Warn("Telegram: 重发压缩剧透图片失败", "err", err)
				}
			}
		}
	}
	t.sendDocumentItem(c, item, in)
}

// ---------------- imgsearch helpers ----------------

// parseCommandText parses "/cmd@bot args" style text (Telegram only routes
// ASCII \w commands itself, so /搜图 and caption commands need this).
func parseCommandText(text, botUsername string) (head, args string, ok bool) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "/") {
		return "", "", false
	}
	rest := text[1:]
	if rest == "" {
		return "", "", false
	}
	if i := strings.IndexAny(rest, " \t\r\n"); i >= 0 {
		args = strings.TrimSpace(rest[i+1:])
		rest = rest[:i]
	}
	if j := strings.Index(rest, "@"); j >= 0 {
		uname := rest[j+1:]
		if uname != "" && botUsername != "" && !strings.EqualFold(uname, botUsername) {
			return "", "", false
		}
		rest = rest[:j]
	}
	if rest == "" {
		return "", "", false
	}
	return strings.ToLower(rest), args, true
}

func fileIDFromMessage(m *tele.Message) string {
	if m == nil {
		return ""
	}
	if m.Photo != nil && m.Photo.FileID != "" {
		return m.Photo.FileID
	}
	if m.Document != nil && m.Document.FileID != "" {
		return m.Document.FileID
	}
	if m.Animation != nil && m.Animation.FileID != "" {
		return m.Animation.FileID
	}
	if m.Sticker != nil && m.Sticker.FileID != "" {
		return m.Sticker.FileID
	}
	if r := m.ReplyTo; r != nil {
		if r.Photo != nil && r.Photo.FileID != "" {
			return r.Photo.FileID
		}
		if r.Document != nil && r.Document.FileID != "" {
			return r.Document.FileID
		}
		if r.Animation != nil && r.Animation.FileID != "" {
			return r.Animation.FileID
		}
		if r.Sticker != nil && r.Sticker.FileID != "" {
			return r.Sticker.FileID
		}
	}
	return ""
}

func (t *Bot) onText(c tele.Context) error {
	m := c.Message()
	if m == nil {
		return nil
	}
	head, args, ok := parseCommandText(m.Text, t.API.Me.Username)
	if !ok {
		return nil
	}
	if head == "imgsearch" || head == "搜图" {
		in := t.inputFromMessage(m, "imgsearch")
		in.Args = args
		in.FileID = fileIDFromMessage(m)
		t.run(c, in)
	}
	return nil
}

func (t *Bot) onMedia(c tele.Context) error {
	m := c.Message()
	if m == nil {
		return nil
	}
	caption := strings.TrimSpace(m.Caption)
	if head, args, ok := parseCommandText(caption, t.API.Me.Username); ok {
		if head == "imgsearch" || head == "搜图" {
			in := t.inputFromMessage(m, "imgsearch")
			in.Args = args
			in.FileID = fileIDFromMessage(m)
			t.run(c, in)
		}
		return nil
	}
	// Non-command message: check the 120s pending window for /imgsearch.
	if strings.HasPrefix(caption, "/") || strings.HasPrefix(caption, "／") {
		return nil
	}
	in := t.inputFromMessage(m, "imgsearch")
	in.FileID = fileIDFromMessage(m)
	if in.FileID == "" {
		return nil
	}
	in.DownloadFile = t.downloadFile
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	res, handled := commands.ImgsearchPending(ctx, t.cfg, in)
	if handled {
		t.sendResult(ctx, c, res, in)
	}
	return nil
}

func (t *Bot) downloadFile(ctx context.Context, fileID string) (string, []byte, error) {
	f, err := t.API.FileByID(fileID)
	if err != nil {
		return "", nil, fmt.Errorf("下载 Telegram 图片失败（%v）", err)
	}
	if f.FilePath == "" {
		return "", nil, fmt.Errorf("无法获取图片文件路径")
	}
	reader, err := t.API.File(&f)
	if err != nil {
		return "", nil, fmt.Errorf("下载 Telegram 图片失败（%v）", err)
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, maxTelegramFileBytes+1))
	if err != nil {
		return "", nil, fmt.Errorf("下载 Telegram 图片失败（%v）", err)
	}
	if len(data) == 0 {
		return "", nil, fmt.Errorf("下载到的图片为空")
	}
	if len(data) > maxTelegramFileBytes {
		return "", nil, fmt.Errorf("图片过大（%.1f MB > 10 MB），无法上传搜索", float64(len(data))/1024/1024)
	}
	name := f.FilePath
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	if name == "" {
		name = "image.jpg"
	}
	return name, data, nil
}
