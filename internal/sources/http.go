// Package sources contains the HTTP scrapers / API clients ported from the
// Python plugins.
package sources

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// User agents
const (
	BotUA     = "irohaiku-telegram-bot/1.0 (Telegram bot; https://t.me/irohaiku_bot)"
	BrowserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
		"(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

const (
	maxBodyBytes   = 32 << 20
	preferredIPTTL = 10 * time.Minute
)

var (
	httpClient          = &http.Client{}
	downloadSlots       = make(chan struct{}, 8)
	errResponseTooLarge = errors.New("响应体超过 32 MiB 上限")
)

// acquireDownload is shared by HTTP and curl. Hold the slot until the body
// has been consumed, but not during backoff, image conversion or DNS probing.
func acquireDownload(ctx context.Context) (release func(), err error) {
	return acquireSlot(ctx, downloadSlots)
}

func acquireSlot(ctx context.Context, slots chan struct{}) (func(), error) {
	select {
	case slots <- struct{}{}:
		// Cancellation and admission can become ready simultaneously.
		if err := ctx.Err(); err != nil {
			<-slots
			return nil, err
		}
		return func() { <-slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// HTTPStatusError carries a non-200 GET status, including non-retryable 404.
type HTTPStatusError struct {
	Status int
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("请求失败：HTTP %d", e.Status)
}

// IsHTTPNotFound reports whether err is an HTTP 404 response.
func IsHTTPNotFound(err error) bool {
	var se *HTTPStatusError
	return errors.As(err, &se) && se.Status == 404
}

// HTTPResp holds the response body except for 404, which only needs status.
type HTTPResp struct {
	Status int
	Header http.Header
	Body   []byte
}

// Do performs a single HTTP request with a context timeout.
func Do(ctx context.Context, method, rawurl string, headers map[string]string, body []byte, timeout time.Duration) (*HTTPResp, error) {
	return doHTTP(ctx, httpClient, method, rawurl, headers, body, timeout)
}

func doHTTP(ctx context.Context, client *http.Client, method, rawurl string, headers map[string]string, body []byte, timeout time.Duration) (*HTTPResp, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	release, err := acquireDownload(cctx)
	if err != nil {
		return nil, err
	}
	defer release()

	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(cctx, method, rawurl, rdr)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		if cctx.Err() != nil {
			return nil, cctx.Err()
		}
		return nil, err
	}
	defer resp.Body.Close()
	result := &HTTPResp{Status: resp.StatusCode, Header: resp.Header}
	if resp.StatusCode == http.StatusNotFound || resp.Body == http.NoBody {
		return result, nil
	}
	result.Body, err = readLimitedBody(resp, maxBodyBytes)
	if err != nil {
		return nil, err
	}
	return result, nil
}

func readLimitedBody(resp *http.Response, limit int64) ([]byte, error) {
	if resp.ContentLength > limit {
		return nil, errResponseTooLarge
	}
	// Content-Length can be unknown (chunked or transparently decompressed).
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if int64(len(data)) > limit {
		return nil, errResponseTooLarge
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}

// getOnce normalizes status errors for every GET strategy. An empty IP uses
// the default client; only the dial target changes for a pinned address.
func getOnce(ctx context.Context, rawurl string, headers map[string]string, ip string, timeout time.Duration) (*HTTPResp, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var resp *HTTPResp
	var err error
	if ip == "" {
		resp, err = Do(ctx, http.MethodGet, rawurl, headers, nil, timeout)
	} else {
		resp, err = doViaIP(ctx, rawurl, headers, ip, timeout)
	}
	if err != nil {
		return nil, fmt.Errorf("请求失败：%w", err)
	}
	if resp.Status != http.StatusOK {
		return nil, &HTTPStatusError{Status: resp.Status}
	}
	return resp, nil
}

func retryGET(ctx context.Context, err error) bool {
	return err != nil && ctx.Err() == nil && !IsHTTPNotFound(err) && !errors.Is(err, errResponseTooLarge)
}

// Get performs a GET with up to 3 attempts, succeeding only on HTTP 200.
func Get(ctx context.Context, rawurl string, headers map[string]string, timeout time.Duration) (*HTTPResp, error) {
	for attempt := 1; ; attempt++ {
		resp, err := getOnce(ctx, rawurl, headers, "", timeout)
		if !retryGET(ctx, err) || attempt == 3 {
			return resp, err
		}
		Sleep(ctx, 500*time.Millisecond)
	}
}

// GetViaIPs performs GET attempts by dialing each candidate IP directly while
// keeping the URL hostname for the Host header, TLS SNI and certificate check.
// It is meant for hosts whose DNS answers are unreachable on this network. If
// every IP fails it makes one last attempt through the normal resolver.
func GetViaIPs(ctx context.Context, rawurl string, headers map[string]string, timeout time.Duration, ips []string) (*HTTPResp, error) {
	for _, ip := range ips {
		resp, err := getOnce(ctx, rawurl, headers, ip, timeout)
		if !retryGET(ctx, err) {
			return resp, err
		}
	}
	// Final fallback: normal DNS resolution.
	return getOnce(ctx, rawurl, headers, "", timeout)
}

func doViaIP(ctx context.Context, rawurl string, headers map[string]string, ip string, timeout time.Duration) (*HTTPResp, error) {
	u, err := url.Parse(rawurl)
	if err != nil {
		return nil, err
	}
	origHost := u.Hostname()
	tr := &http.Transport{
		DialContext: func(dctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if strings.EqualFold(host, origHost) {
				addr = net.JoinHostPort(ip, port)
			}
			return (&net.Dialer{Timeout: timeout, FallbackDelay: -1}).DialContext(dctx, network, addr)
		},
		TLSHandshakeTimeout: timeout,
		ForceAttemptHTTP2:   true,
	}
	defer tr.CloseIdleConnections()
	return doHTTP(ctx, &http.Client{Transport: tr}, http.MethodGet, rawurl, headers, nil, timeout)
}

type preferredIP struct {
	ip      string
	expires time.Time
}

type sequentialDownloader struct {
	gate      chan struct{}
	lookup    func(context.Context, string, string) ([]net.IP, error)
	perIP     time.Duration
	preferred map[string]preferredIP // guarded by gate
}

var yituyuDownloads = &sequentialDownloader{
	gate:      make(chan struct{}, 1),
	lookup:    net.DefaultResolver.LookupIP,
	perIP:     6 * time.Second,
	preferred: make(map[string]preferredIP),
}

// GetSequentialViaIPs serializes yituyu image downloads across commands and
// protocols. Queueing, DNS and all HTTP attempts share the same total budget.
func GetSequentialViaIPs(ctx context.Context, rawurl string, headers map[string]string, timeout time.Duration, maxIPs int) (*HTTPResp, error) {
	return yituyuDownloads.get(ctx, rawurl, headers, timeout, maxIPs)
}

func (d *sequentialDownloader) get(ctx context.Context, rawurl string, headers map[string]string, timeout time.Duration, maxIPs int) (*HTTPResp, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	release, err := acquireSlot(ctx, d.gate)
	if err != nil {
		return nil, err
	}
	defer release()

	u, err := url.Parse(rawurl)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || maxIPs < 1 {
		return Get(ctx, rawurl, headers, d.perIP)
	}
	host := strings.ToLower(u.Hostname())
	ips, err := d.lookup(ctx, "ip4", host)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || len(ips) == 0 {
		return Get(ctx, rawurl, headers, d.perIP)
	}
	d.orderIPs(host, ips)
	// Limit the entire request (including TLS, headers and body), not just TCP.
	for _, ip := range ips[:min(len(ips), maxIPs)] {
		var resp *HTTPResp
		resp, err = getOnce(ctx, rawurl, headers, ip.String(), d.perIP)
		if err == nil {
			d.preferred[host] = preferredIP{ip.String(), time.Now().Add(preferredIPTTL)}
			return resp, nil
		}
		if !retryGET(ctx, err) {
			return nil, err
		}
		delete(d.preferred, host)
	}
	return nil, err
}

// Never pin a stale address that has disappeared from the DNS response.
func (d *sequentialDownloader) orderIPs(host string, ips []net.IP) {
	now := time.Now()
	for key, entry := range d.preferred {
		if !now.Before(entry.expires) {
			delete(d.preferred, key)
		}
	}
	rand.Shuffle(len(ips), func(i, j int) { ips[i], ips[j] = ips[j], ips[i] })
	if best, ok := d.preferred[host]; ok {
		for i, ip := range ips {
			if ip.String() == best.ip {
				ips[0], ips[i] = ips[i], ips[0]
				break
			}
		}
	}
}

// Sleep waits for d or until ctx is done.
func Sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// Multibody builds a multipart/form-data body.
func Multibody(fields map[string]string, fileField, filename string, data []byte, mime string) ([]byte, string, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			return nil, "", err
		}
	}
	if fileField != "" {
		h := make(map[string][]string)
		h["Content-Disposition"] = []string{
			fmt.Sprintf(`form-data; name="%s"; filename="%s"`, fileField, filename),
		}
		if mime != "" {
			h["Content-Type"] = []string{mime}
		}
		part, err := w.CreatePart(h)
		if err != nil {
			return nil, "", err
		}
		if _, err := part.Write(data); err != nil {
			return nil, "", err
		}
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), w.FormDataContentType(), nil
}

// PostMultipart sends a multipart form request once.
func PostMultipart(ctx context.Context, rawurl string, headers map[string]string, fields map[string]string, fileField, filename string, data []byte, mime string, timeout time.Duration) (*HTTPResp, error) {
	body, contentType, err := Multibody(fields, fileField, filename, data, mime)
	if err != nil {
		return nil, err
	}
	hdr := map[string]string{}
	for k, v := range headers {
		hdr[k] = v
	}
	hdr["Content-Type"] = contentType
	return Do(ctx, http.MethodPost, rawurl, hdr, body, timeout)
}

// JSONPost posts a JSON body.
func JSONPost(ctx context.Context, rawurl string, headers map[string]string, body []byte, timeout time.Duration) (*HTTPResp, error) {
	hdr := map[string]string{"Content-Type": "application/json"}
	for k, v := range headers {
		hdr[k] = v
	}
	resp, err := Do(ctx, http.MethodPost, rawurl, hdr, body, timeout)
	if err != nil {
		return nil, err
	}
	if resp.Status != 200 {
		return resp, fmt.Errorf("HTTP %d", resp.Status)
	}
	return resp, nil
}

// WithParams adds query params to a URL.
func WithParams(rawurl string, params map[string]string) string {
	u, err := url.Parse(rawurl)
	if err != nil {
		return rawurl
	}
	q := u.Query()
	for k, v := range params {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// ImageExt returns the lowercase extension of a URL / file name (without query).
func ImageExt(raw string) string {
	p := raw
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	p = strings.ToLower(p)
	if i := strings.LastIndex(p, "."); i >= 0 {
		return p[i+1:]
	}
	return ""
}

// IsImageExt reports whether ext is a supported image extension.
func IsImageExt(ext string) bool {
	switch ext {
	case "jpg", "jpeg", "png", "webp", "gif":
		return true
	}
	return false
}

// Host returns the hostname of a URL.
func Host(rawurl string) string {
	u, err := url.Parse(rawurl)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// Path returns the URL path.
func Path(rawurl string) string {
	u, err := url.Parse(rawurl)
	if err != nil {
		return ""
	}
	return u.Path
}

func sortStrings(s []string) {
	sort.Strings(s)
}
