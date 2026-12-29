package zentao

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// MaxResponseBytes caps list/detail responses at 8 MiB.
	MaxResponseBytes = 8 * 1024 * 1024
	// MaxImageBytes caps single image downloads at 20 MiB.
	MaxImageBytes = 20 * 1024 * 1024
)

var (
	ErrSessionExpired   = errors.New("禅道会话失效")
	ErrNeedLogin        = errors.New("禅道会话失效且本地无凭据，请重新登录")
	ErrNotFound         = errors.New("禅道条目不存在")
	ErrBadImageURL      = errors.New("图片地址非法或不在允许路径内")
	ErrUnsupportedImage = errors.New("图片格式不支持（仅支持 png/jpeg/webp/gif）")

	reDigits       = regexp.MustCompile(`^\d+$`)
	reLoginMsgHint = regexp.MustCompile(`(?i)登录|登入|超时|未登|login`)
)

var browserHeaders = map[string]string{
	"User-Agent":      "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36",
	"Accept":          "application/json, text/javascript, */*; q=0.01",
	"Accept-Language": "zh-CN,zh;q=0.9",
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// CookieJar is a lightweight thread-safe cookie container matching ZenTao's auth cookies.
type CookieJar struct {
	mu      sync.RWMutex
	cookies map[string]CookieEntry
}

// NewCookieJar creates a CookieJar preloaded with initial entries.
func NewCookieJar(initial map[string]CookieEntry) *CookieJar {
	m := make(map[string]CookieEntry, len(initial))
	for k, v := range initial {
		m[k] = v
	}
	return &CookieJar{cookies: m}
}

// Header renders all cookies as a Cookie HTTP header value.
func (j *CookieJar) Header() string {
	j.mu.RLock()
	defer j.mu.RUnlock()
	if len(j.cookies) == 0 {
		return ""
	}
	keys := make([]string, 0, len(j.cookies))
	for k := range j.cookies {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+j.cookies[k].Value)
	}
	return strings.Join(parts, "; ")
}

// Has reports whether a cookie with the given name exists.
func (j *CookieJar) Has(name string) bool {
	j.mu.RLock()
	defer j.mu.RUnlock()
	_, ok := j.cookies[name]
	return ok
}

// Get returns a cookie value or empty string.
func (j *CookieJar) Get(name string) string {
	j.mu.RLock()
	defer j.mu.RUnlock()
	return j.cookies[name].Value
}

// Absorb merges Set-Cookie header lines into the jar.
func (j *CookieJar) Absorb(setCookies []string) {
	if len(setCookies) == 0 {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, raw := range setCookies {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		parts := strings.Split(raw, ";")
		pair := parts[0]
		eq := strings.IndexByte(pair, '=')
		if eq <= 0 {
			continue
		}
		name := strings.TrimSpace(pair[:eq])
		val := strings.TrimSpace(pair[eq+1:])
		if val == "deleted" {
			delete(j.cookies, name)
			continue
		}
		entry := CookieEntry{Value: val}
		for _, attr := range parts[1:] {
			attr = strings.TrimSpace(attr)
			if len(attr) > 8 && strings.EqualFold(attr[:8], "expires=") {
				expStr := strings.TrimSpace(attr[8:])
				if t, err := http.ParseTime(expStr); err == nil {
					entry.Expires = t.UnixMilli()
				} else if t, err := time.Parse(time.RFC1123, expStr); err == nil {
					entry.Expires = t.UnixMilli()
				} else if t, err := time.Parse("Mon, 02-Jan-2006 15:04:05 MST", expStr); err == nil {
					entry.Expires = t.UnixMilli()
				}
			}
		}
		j.cookies[name] = entry
	}
}

// Export returns all non-expired cookies for persistence.
func (j *CookieJar) Export() map[string]CookieEntry {
	j.mu.RLock()
	defer j.mu.RUnlock()
	now := time.Now().UnixMilli()
	out := make(map[string]CookieEntry, len(j.cookies))
	for k, c := range j.cookies {
		if c.Expires > 0 && c.Expires <= now {
			continue
		}
		out[k] = c
	}
	return out
}

// Restore replaces the jar's contents.
func (j *CookieJar) Restore(cookies map[string]CookieEntry) {
	j.mu.Lock()
	defer j.mu.Unlock()
	m := make(map[string]CookieEntry, len(cookies))
	for k, v := range cookies {
		m[k] = v
	}
	j.cookies = m
}

// Client talks to a single ZenTao 18.x instance using the verified web-login + cookie protocol.
type Client struct {
	baseURL string
	http    *http.Client
	jar     *CookieJar
}

// NewClient constructs a ZenTao HTTP client. If httpClient is nil, a default 15s client
// that does not follow redirects is created.
func NewClient(baseURL string, httpClient *http.Client) *Client {
	hc := httpClient
	if hc == nil {
		hc = &http.Client{
			Timeout: 15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		http:    hc,
		jar:     NewCookieJar(nil),
	}
}

// BaseURL returns the normalized base URL.
func (c *Client) BaseURL() string {
	return c.baseURL
}

// LoggedIn reports whether the jar holds persistent za/zp or session zentaosid cookies.
func (c *Client) LoggedIn() bool {
	if c.jar.Has("za") && c.jar.Has("zp") {
		return true
	}
	return c.jar.Has("zentaosid")
}

// Restore loads saved cookies into the client.
func (c *Client) Restore(cookies map[string]CookieEntry) {
	c.jar.Restore(cookies)
}

// ExportCookies returns non-expired cookies for disk persistence.
func (c *Client) ExportCookies() map[string]CookieEntry {
	return c.jar.Export()
}

type rawResp struct {
	Status      int
	Headers     http.Header
	Body        []byte
	ContentType string
}

func (c *Client) request(ctx context.Context, method, path string, body []byte, extraHeaders map[string]string, ajax bool, referer string, maxBytes int64) (*rawResp, error) {
	if maxBytes <= 0 {
		maxBytes = MaxResponseBytes
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return nil, err
	}
	for k, v := range browserHeaders {
		req.Header.Set(k, v)
	}
	if ch := c.jar.Header(); ch != "" {
		req.Header.Set("Cookie", ch)
	}
	if ajax {
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	c.jar.Absorb(resp.Header.Values("Set-Cookie"))

	if resp.ContentLength > maxBytes {
		return nil, fmt.Errorf("禅道响应过大（%d bytes）", resp.ContentLength)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("禅道响应超过 %d bytes 上限", maxBytes)
	}
	return &rawResp{
		Status:      resp.StatusCode,
		Headers:     resp.Header,
		Body:        data,
		ContentType: resp.Header.Get("Content-Type"),
	}, nil
}

// Login executes the ZenTao 18.x web login handshake and absorbs the 30-day keepLogin cookies.
func (c *Client) Login(ctx context.Context, account, password string) (keepLogin bool, err error) {
	// 1) Seed session cookie
	if _, err := c.request(ctx, http.MethodGet, "/user-login.html", nil, nil, false, "", MaxResponseBytes); err != nil {
		return false, fmt.Errorf("访问禅道登录页失败：%w", err)
	}
	// 2) Fetch verifyRand
	randResp, err := c.request(ctx, http.MethodGet, "/user-refreshRandom.html", nil, nil, true, "", MaxResponseBytes)
	if err != nil {
		return false, fmt.Errorf("获取 verifyRand 失败：%w", err)
	}
	randStr := strings.TrimSpace(string(randResp.Body))
	if !reDigits.MatchString(randStr) {
		return false, errors.New("获取 verifyRand 失败（禅道返回非数字）")
	}
	// 3) Hash password and POST with full jQuery-style headers
	form := url.Values{
		"account":          {account},
		"password":         {md5Hex(md5Hex(password) + randStr)},
		"passwordStrength": {"1"},
		"referer":          {"/"},
		"verifyRand":       {randStr},
		"keepLogin":        {"1"},
		"captcha":          {""},
	}
	postResp, err := c.request(
		ctx,
		http.MethodPost,
		"/user-login.html",
		[]byte(form.Encode()),
		map[string]string{
			"Content-Type": "application/x-www-form-urlencoded; charset=UTF-8",
			"Origin":       c.baseURL,
		},
		true,
		c.baseURL+"/user-login.html",
		MaxResponseBytes,
	)
	if err != nil {
		return false, fmt.Errorf("提交禅道登录失败：%w", err)
	}
	text := string(postResp.Body)
	var parsed map[string]any
	if err := json.Unmarshal(postResp.Body, &parsed); err == nil {
		if strVal(parsed["result"]) == "success" {
			return c.jar.Has("za") && c.jar.Has("zp"), nil
		}
		if msg := strings.TrimSpace(strVal(parsed["message"])); msg != "" {
			return false, fmt.Errorf("禅道登录失败：%s", msg)
		}
	}
	if strings.Contains(text, "用户登录") {
		return false, errors.New("禅道登录失败：登录被拒（返回登录页）")
	}
	return false, errors.New("禅道登录失败")
}

// unwrapEnvelope decodes outer {"status":"success","data":"<json string>"} envelopes.
func unwrapEnvelope(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var outer map[string]any
	if err := dec.Decode(&outer); err != nil {
		return nil, err
	}
	if dataStr, ok := outer["data"].(string); ok {
		innerDec := json.NewDecoder(strings.NewReader(dataStr))
		innerDec.UseNumber()
		var inner map[string]any
		if err := innerDec.Decode(&inner); err != nil {
			return nil, err
		}
		return inner, nil
	}
	return outer, nil
}

// FetchMyWork retrieves all "assigned to me" items of the given kind via /my-work-{kind}.json.
func (c *Client) FetchMyWork(ctx context.Context, kind Kind) ([]map[string]any, error) {
	resp, err := c.request(ctx, http.MethodGet, fmt.Sprintf("/my-work-%s.json", kind), nil, nil, true, c.baseURL+"/my.html", MaxResponseBytes)
	if err != nil {
		return nil, err
	}
	text := string(resp.Body)
	// Session expired shape 1: redirected / rendered login page
	if strings.Contains(text, "user-login") {
		return nil, ErrSessionExpired
	}
	d, err := unwrapEnvelope(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("解析禅道 %s 列表失败：%w", kind, err)
	}
	// Session expired shape 2: HTTP 200 + {"result":false,"message":"登录已超时，请重新登入!"}
	dataKey := string(kind) + "s"
	if kind == KindStory {
		dataKey = "stories"
	}
	_, hasExpected := d[dataKey]
	if !hasExpected {
		resVal := d["result"]
		isFail := false
		if b, ok := resVal.(bool); ok && !b {
			isFail = true
		} else if s, ok := resVal.(string); ok && s == "fail" {
			isFail = true
		}
		if isFail {
			msg := strings.TrimSpace(strVal(d["message"]))
			if msg == "" {
				msg = "禅道接口返回失败"
			}
			if reLoginMsgHint.MatchString(msg) {
				return nil, fmt.Errorf("%w：%s", ErrSessionExpired, msg)
			}
			return nil, fmt.Errorf("禅道接口返回失败：%s", msg)
		}
	}

	rawItems := d[dataKey]
	if rawItems == nil {
		return nil, nil
	}
	// Normalize both JSON array and ID-keyed object (story & some bug instances) into a slice.
	switch list := rawItems.(type) {
	case []any:
		out := make([]map[string]any, 0, len(list))
		for _, item := range list {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out, nil
	case map[string]any:
		keys := make([]string, 0, len(list))
		for k := range list {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]map[string]any, 0, len(keys))
		for _, k := range keys {
			if m, ok := list[k].(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out, nil
	default:
		return nil, nil
	}
}

var v1KindPaths = map[Kind]string{
	KindTask:  "tasks",
	KindBug:   "bugs",
	KindStory: "stories",
}

// FetchDetail retrieves full item details from /api.php/v1/{tasks,bugs,stories}/{id}.
func (c *Client) FetchDetail(ctx context.Context, kind Kind, id int) (map[string]any, error) {
	plural, ok := v1KindPaths[kind]
	if !ok {
		plural = string(kind) + "s"
	}
	resp, err := c.request(ctx, http.MethodGet, fmt.Sprintf("/api.php/v1/%s/%d", plural, id), nil, nil, false, "", MaxResponseBytes)
	if err != nil {
		return nil, err
	}
	if resp.Status == http.StatusNotFound {
		return nil, fmt.Errorf("%w：禅道%s #%d 不存在", ErrNotFound, KindLabel(kind), id)
	}
	if resp.Status == http.StatusUnauthorized || resp.Status == http.StatusForbidden {
		return nil, ErrSessionExpired
	}
	if resp.Status != http.StatusOK {
		return nil, fmt.Errorf("禅道详情请求失败（HTTP %d）", resp.Status)
	}
	if strings.Contains(string(resp.Body), "user-login") {
		return nil, ErrSessionExpired
	}
	dec := json.NewDecoder(bytes.NewReader(resp.Body))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("解析禅道详情失败：%w", err)
	}
	return out, nil
}

// FetchFile downloads an authenticated file path relative to baseURL.
func (c *Client) FetchFile(ctx context.Context, relPath string, maxBytes int64) (status int, contentType string, data []byte, err error) {
	if maxBytes <= 0 {
		maxBytes = MaxImageBytes
	}
	resp, err := c.request(ctx, http.MethodGet, relPath, nil, nil, false, c.baseURL+"/my.html", maxBytes)
	if err != nil {
		return 0, "", nil, err
	}
	return resp.Status, resp.ContentType, resp.Body, nil
}
