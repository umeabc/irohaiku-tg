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

const maxBodyBytes = 32 << 20

var httpClient = &http.Client{}

// HTTPStatusError is returned when a request receives a definitive non-200
// response that should not be retried (currently HTTP 404).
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

// HTTPResp is a fully read HTTP response.
type HTTPResp struct {
	Status int
	Header http.Header
	Body   []byte
}

// Do performs a single HTTP request with a context timeout.
func Do(ctx context.Context, method, rawurl string, headers map[string]string, body []byte, timeout time.Duration) (*HTTPResp, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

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
	resp, err := httpClient.Do(req)
	if err != nil {
		if cctx.Err() != nil {
			return nil, fmt.Errorf("请求超时")
		}
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil, err
	}
	return &HTTPResp{Status: resp.StatusCode, Header: resp.Header, Body: data}, nil
}

// Get performs a GET with up to 3 attempts, succeeding only on HTTP 200.
func Get(ctx context.Context, rawurl string, headers map[string]string, timeout time.Duration) (*HTTPResp, error) {
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		resp, err := Do(ctx, http.MethodGet, rawurl, headers, nil, timeout)
		if err == nil && resp.Status == 200 {
			return resp, nil
		}
		if err == nil && resp.Status == 404 {
			return nil, &HTTPStatusError{Status: 404}
		}
		if err == nil {
			last = fmt.Errorf("HTTP %d", resp.Status)
		} else {
			last = err
		}
		if attempt < 2 {
			Sleep(ctx, 500*time.Millisecond)
		}
	}
	return nil, fmt.Errorf("请求失败：%v", last)
}

// GetViaIPs performs GET attempts by dialing each candidate IP directly while
// keeping the URL hostname for the Host header, TLS SNI and certificate check.
// It is meant for hosts whose DNS answers are unreachable on this network. If
// every IP fails it makes one last attempt through the normal resolver.
func GetViaIPs(ctx context.Context, rawurl string, headers map[string]string, timeout time.Duration, ips []string) (*HTTPResp, error) {
	var last error
	for _, ip := range ips {
		resp, err := doViaIP(ctx, rawurl, headers, ip, timeout)
		if err == nil && resp.Status == 200 {
			return resp, nil
		}
		if err == nil && resp.Status == 404 {
			return nil, &HTTPStatusError{Status: 404}
		}
		if err != nil {
			last = err
		} else {
			last = fmt.Errorf("HTTP %d", resp.Status)
		}
	}
	// Final fallback: normal DNS resolution.
	resp, err := Do(ctx, http.MethodGet, rawurl, headers, nil, timeout)
	if err == nil && resp.Status == 200 {
		return resp, nil
	}
	if err == nil && resp.Status == 404 {
		return nil, &HTTPStatusError{Status: 404}
	}
	if err != nil {
		var se *HTTPStatusError
		if errors.As(err, &se) {
			return nil, err
		}
		last = err
	} else {
		last = fmt.Errorf("HTTP %d", resp.Status)
	}
	return nil, fmt.Errorf("请求失败：%v", last)
}

func doViaIP(ctx context.Context, rawurl string, headers map[string]string, ip string, timeout time.Duration) (*HTTPResp, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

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
			return (&net.Dialer{}).DialContext(dctx, network, addr)
		},
		ForceAttemptHTTP2: true,
	}
	defer tr.CloseIdleConnections()

	req, err := http.NewRequestWithContext(cctx, http.MethodGet, rawurl, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		if cctx.Err() != nil {
			return nil, fmt.Errorf("请求超时")
		}
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil, err
	}
	return &HTTPResp{Status: resp.StatusCode, Header: resp.Header, Body: data}, nil
}

// GetSequentialViaIPs resolves the URL hostname and dials the A records one by
// one with a short per-IP connect timeout, keeping the URL hostname for
// Host/SNI/certificate checks. Sequential (instead of parallel) connections
// avoid image CDNs that throttle/block multiple simultaneous connections from
// the same client, while a short per-IP timeout skips dead addresses quickly.
// If the URL is not HTTPS or no IP answers, it falls back to Get.
func GetSequentialViaIPs(ctx context.Context, rawurl string, headers map[string]string, timeout time.Duration, maxIPs int) (*HTTPResp, error) {
	u, err := url.Parse(rawurl)
	if err != nil || u.Scheme != "https" || maxIPs < 1 {
		return Get(ctx, rawurl, headers, timeout)
	}
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", u.Hostname())
	if err != nil || len(ips) == 0 {
		return Get(ctx, rawurl, headers, timeout)
	}
	// DNS order may put dead addresses first; try a random subset/order.
	rand.Shuffle(len(ips), func(i, j int) { ips[i], ips[j] = ips[j], ips[i] })
	if len(ips) > maxIPs {
		ips = ips[:maxIPs]
	}
	origHost := u.Hostname()
	tr := &http.Transport{
		DialContext: func(dctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if !strings.EqualFold(host, origHost) {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(dctx, network, addr)
			}
			var lastErr error
			for _, ip := range ips {
				if dctx.Err() != nil {
					return nil, dctx.Err()
				}
				conn, err := (&net.Dialer{Timeout: 4 * time.Second}).DialContext(
					dctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			if lastErr == nil {
				lastErr = fmt.Errorf("没有可用 IP")
			}
			return nil, lastErr
		},
		ForceAttemptHTTP2: true,
	}
	defer tr.CloseIdleConnections()
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(cctx, http.MethodGet, rawurl, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		if cctx.Err() != nil {
			return nil, fmt.Errorf("请求超时")
		}
		return nil, fmt.Errorf("请求失败：%v", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == 404 {
		return nil, &HTTPStatusError{Status: 404}
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("请求失败：HTTP %d", resp.StatusCode)
	}
	return &HTTPResp{Status: resp.StatusCode, Header: resp.Header, Body: data}, nil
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
