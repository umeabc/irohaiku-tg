// Package core defines the transport-independent command model shared by the
// Telegram frontend and the AstrBot bridge frontend.
package core

import (
	"context"
	"strings"
)

// Image is an in-memory image ready to be sent or returned to the bridge.
type Image struct {
	Name string
	Data []byte
}

// Item is one outgoing message fragment: a text message, a photo, or a photo
// with a caption (Text non-empty together with Image).
type Item struct {
	Text    string
	Image   *Image
	Spoiler bool // Telegram has_spoiler (photo only)
	HTML    bool // parse_mode=HTML for captions / text
}

// Result is the ordered list of items a command wants to send.
type Result struct {
	Items []Item
	// Album requests that the Telegram frontend send all images as one media
	// group (sendMediaGroup) instead of separate photo messages. The bridge
	// frontend ignores it and still returns one image per item.
	Album bool
}

// TextResult builds a result containing a single text message.
func TextResult(text string) Result {
	return Result{Items: []Item{{Text: text}}}
}

// PhotoResult builds a result containing a single photo message.
func PhotoResult(name string, data []byte, caption string, spoiler bool) Result {
	return Result{Items: []Item{{Text: caption, Image: &Image{Name: name, Data: data}, Spoiler: spoiler}}}
}

// Input carries everything a command handler needs.
type Input struct {
	Command  string // command name without the leading slash, lower-case
	Args     string // raw arguments text (after the command)
	ChatID   int64
	UserID   int64
	ThreadID int
	Bridge   bool // invoked through the AstrBot bridge (affects /ip rendering)

	// FileID is set by the Telegram frontend for /imgsearch: the image file_id
	// found in the message itself or in the replied-to message.
	FileID string

	// DownloadFile downloads a Telegram file by file_id into memory. Only set
	// by the Telegram frontend.
	DownloadFile func(ctx context.Context, fileID string) (string, []byte, error)
}

// Handler executes one command and returns the outgoing items.
type Handler func(ctx context.Context, in Input) (Result, error)

// Dispatcher maps command names to handlers.
type Dispatcher struct {
	handlers map[string]Handler
}

// NewDispatcher creates an empty dispatcher.
func NewDispatcher() *Dispatcher {
	return &Dispatcher{handlers: map[string]Handler{}}
}

// Register adds a handler for a command name (without leading slash).
func (d *Dispatcher) Register(name string, h Handler) {
	d.handlers[strings.ToLower(name)] = h
}

// Dispatch runs the handler registered for in.Command. Unknown commands yield
// an empty result (matching NoneBot: no matcher, no reply).
func (d *Dispatcher) Dispatch(ctx context.Context, in Input) (Result, error) {
	h, ok := d.handlers[strings.ToLower(in.Command)]
	if !ok {
		return Result{}, nil
	}
	return h(ctx, in)
}

// Has reports whether a command is registered.
func (d *Dispatcher) Has(name string) bool {
	_, ok := d.handlers[strings.ToLower(name)]
	return ok
}
