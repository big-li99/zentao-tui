package zentao

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	defaultCacheTTL      = 60 * time.Second
	defaultProbeTTL      = 30 * time.Second
	defaultImageCacheTTL = 10 * time.Minute
	defaultImageMaxBytes = 32 * 1024 * 1024
)

var imagePathPrefixes = []string{"/file-read-", "/data/upload/", "/index.php"}

// ClientFactory constructs a ZenTao HTTP client for a given baseURL (injectable for tests).
type ClientFactory func(baseURL string) *Client

// ServiceOptions configures a multi-account ZenTao Service.
type ServiceOptions struct {
	CacheTTL      time.Duration
	ProbeTTL      time.Duration
	ImageCacheTTL time.Duration
	ImageMaxBytes int64
	HTTPClient    *http.Client
	ClientFactory ClientFactory
	OnSave        func(accounts []AccountRecord, activeID string) error
}

type cachedList struct {
	at    time.Time
	cards []Card
}

type cachedImage struct {
	at   time.Time
	data ImageData
}

type accountSession struct {
	id       string
	baseURL  string
	account  string
	alias    string
	password string
	client   *Client

	mu              sync.Mutex
	cache           *cachedList
	lastProbeAt     time.Time
	loginInFlight   chan struct{}
	loginErr        error
	imgCache        map[string]cachedImage
	imgOrder        []string
	imgCacheBytes   int64
	cacheTTL        time.Duration
	probeTTL        time.Duration
	imageCacheTTL   time.Duration
	imageMaxBytes   int64
	onLoginPersisted func()
}

func newAccountSession(rec AccountRecord, opts ServiceOptions, onLoginPersisted func()) *accountSession {
	factory := opts.ClientFactory
	if factory == nil {
		factory = func(u string) *Client { return NewClient(u, opts.HTTPClient) }
	}
	c := factory(rec.BaseURL)
	c.Restore(rec.Cookies)
	return &accountSession{
		id:               rec.ID,
		baseURL:          strings.TrimRight(rec.BaseURL, "/"),
		account:          rec.Account,
		alias:            NormAlias(rec.Alias),
		password:         rec.Password,
		client:           c,
		imgCache:         make(map[string]cachedImage),
		cacheTTL:         opts.CacheTTL,
		probeTTL:         opts.ProbeTTL,
		imageCacheTTL:    opts.ImageCacheTTL,
		imageMaxBytes:    opts.ImageMaxBytes,
		onLoginPersisted: onLoginPersisted,
	}
}

func (s *accountSession) snapshot() AccountRecord {
	s.mu.Lock()
	alias := s.alias
	s.mu.Unlock()
	return AccountRecord{
		ID:       s.id,
		BaseURL:  s.baseURL,
		Account:  s.account,
		Alias:    alias,
		Password: s.password,
		Cookies:  s.client.ExportCookies(),
		SavedAt:  time.Now().UnixMilli(),
	}
}

func (s *accountSession) ensureLogin(ctx context.Context) error {
	if s.client.LoggedIn() {
		s.mu.Lock()
		recentlyProbed := time.Since(s.lastProbeAt) < s.probeTTL
		s.mu.Unlock()
		if recentlyProbed {
			return nil
		}
		if _, err := s.client.FetchMyWork(ctx, KindTask); err == nil {
			s.mu.Lock()
			s.lastProbeAt = time.Now()
			s.mu.Unlock()
			return nil
		} else if !errors.Is(err, ErrSessionExpired) {
			return err
		}
	}

	if s.account == "" || s.password == "" {
		return ErrNeedLogin
	}

	// Deduplicate concurrent re-login attempts.
	s.mu.Lock()
	if ch := s.loginInFlight; ch != nil {
		s.mu.Unlock()
		select {
		case <-ch:
			s.mu.Lock()
			err := s.loginErr
			s.mu.Unlock()
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	ch := make(chan struct{})
	s.loginInFlight = ch
	s.loginErr = nil
	s.mu.Unlock()

	_, err := s.client.Login(ctx, s.account, s.password)

	s.mu.Lock()
	if err == nil {
		s.lastProbeAt = time.Now()
	}
	s.loginErr = err
	s.loginInFlight = nil
	close(ch)
	s.mu.Unlock()

	if err == nil && s.onLoginPersisted != nil {
		s.onLoginPersisted()
	}
	return err
}

func (s *accountSession) fetchMine(ctx context.Context, refresh bool) ([]Card, time.Time, bool, error) {
	s.mu.Lock()
	if !refresh && s.cache != nil && time.Since(s.cache.at) < s.cacheTTL {
		cards := append([]Card(nil), s.cache.cards...)
		at := s.cache.at
		s.mu.Unlock()
		return cards, at, true, nil
	}
	s.mu.Unlock()

	if err := s.ensureLogin(ctx); err != nil {
		return nil, time.Time{}, false, err
	}

	type kindRes struct {
		kind  Kind
		items []map[string]any
		err   error
	}
	ch := make(chan kindRes, 3)
	for _, k := range KindOrder {
		k := k
		go func() {
			items, err := s.client.FetchMyWork(ctx, k)
			ch <- kindRes{kind: k, items: items, err: err}
		}()
	}

	byKind := make(map[Kind][]map[string]any, 3)
	var firstErr error
	for i := 0; i < 3; i++ {
		r := <-ch
		if r.err != nil && firstErr == nil {
			firstErr = r.err
		}
		byKind[r.kind] = r.items
	}
	if firstErr != nil {
		return nil, time.Time{}, false, firstErr
	}

	var cards []Card
	for _, k := range KindOrder {
		for _, raw := range byKind[k] {
			cards = append(cards, ParseCard(k, raw, s.baseURL))
		}
	}
	now := time.Now()
	s.mu.Lock()
	s.cache = &cachedList{at: now, cards: append([]Card(nil), cards...)}
	s.lastProbeAt = now
	s.mu.Unlock()
	return cards, now, false, nil
}

func (s *accountSession) fetchDetail(ctx context.Context, kind Kind, id int, fallback *Card) (Detail, error) {
	if err := s.ensureLogin(ctx); err != nil {
		return Detail{}, err
	}
	raw, err := s.client.FetchDetail(ctx, kind, id)
	if errors.Is(err, ErrSessionExpired) {
		s.mu.Lock()
		s.lastProbeAt = time.Time{}
		s.mu.Unlock()
		if err := s.ensureLogin(ctx); err != nil {
			return Detail{}, err
		}
		raw, err = s.client.FetchDetail(ctx, kind, id)
	}
	if err != nil {
		return Detail{}, err
	}
	return ParseDetail(kind, raw, s.baseURL, fallback), nil
}

func (s *accountSession) parseImageURL(rawURL string) (*url.URL, error) {
	target, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("%w：无法解析 URL", ErrBadImageURL)
	}
	if target.Scheme != "http" && target.Scheme != "https" {
		return nil, fmt.Errorf("%w：只支持 http(s) 图片", ErrBadImageURL)
	}
	if target.User != nil {
		return nil, fmt.Errorf("%w：不允许包含凭据", ErrBadImageURL)
	}
	base, err := url.Parse(s.baseURL)
	if err != nil || !strings.EqualFold(target.Scheme, base.Scheme) || !strings.EqualFold(target.Host, base.Host) {
		return nil, fmt.Errorf("%w：只允许下载禅道同源图片", ErrBadImageURL)
	}
	allowed := false
	for _, p := range imagePathPrefixes {
		if strings.HasPrefix(target.Path, p) {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, fmt.Errorf("%w：不支持的禅道文件路径 %s", ErrBadImageURL, target.Path)
	}
	return target, nil
}

func (s *accountSession) fetchImage(ctx context.Context, rawURL string) (ImageData, error) {
	target, err := s.parseImageURL(rawURL)
	if err != nil {
		return ImageData{}, err
	}
	reqPath := target.RequestURI()

	s.mu.Lock()
	if hit, ok := s.imgCache[reqPath]; ok {
		if time.Since(hit.at) < s.imageCacheTTL {
			s.mu.Unlock()
			return hit.data, nil
		}
		delete(s.imgCache, reqPath)
		s.imgCacheBytes -= int64(len(hit.data.Bytes))
	}
	s.mu.Unlock()

	if err := s.ensureLogin(ctx); err != nil {
		return ImageData{}, err
	}
	status, _, data, err := s.client.FetchFile(ctx, reqPath, MaxImageBytes)
	if err != nil {
		return ImageData{}, err
	}
	if status != http.StatusOK {
		return ImageData{}, fmt.Errorf("图片下载失败（HTTP %d）", status)
	}
	mediaType := SniffImageMediaType(data)
	if mediaType == "" {
		return ImageData{}, ErrUnsupportedImage
	}
	ext := strings.TrimPrefix(mediaType, "image/")
	if ext == "jpeg" {
		ext = "jpg"
	}
	name := ImageDisplayName(target.Path)
	if name == "" {
		name = "image." + ext
	}
	img := ImageData{Name: name, MediaType: mediaType, Bytes: data}

	if int64(len(data)) <= s.imageMaxBytes {
		s.mu.Lock()
		s.imgCache[reqPath] = cachedImage{at: time.Now(), data: img}
		s.imgOrder = append(s.imgOrder, reqPath)
		s.imgCacheBytes += int64(len(data))
		for s.imgCacheBytes > s.imageMaxBytes && len(s.imgOrder) > 1 {
			oldest := s.imgOrder[0]
			s.imgOrder = s.imgOrder[1:]
			if old, ok := s.imgCache[oldest]; ok {
				s.imgCacheBytes -= int64(len(old.data.Bytes))
				delete(s.imgCache, oldest)
			}
		}
		s.mu.Unlock()
	}
	return img, nil
}

// Service manages multiple ZenTao account sessions.
type Service struct {
	opts     ServiceOptions
	mu       sync.RWMutex
	sessions map[string]*accountSession
	order    []string
	activeID string
}

// NewService creates a multi-account ZenTao Service.
func NewService(opts ServiceOptions) *Service {
	if opts.CacheTTL <= 0 {
		opts.CacheTTL = defaultCacheTTL
	}
	if opts.ProbeTTL <= 0 {
		opts.ProbeTTL = defaultProbeTTL
	}
	if opts.ImageCacheTTL <= 0 {
		opts.ImageCacheTTL = defaultImageCacheTTL
	}
	if opts.ImageMaxBytes <= 0 {
		opts.ImageMaxBytes = defaultImageMaxBytes
	}
	return &Service{
		opts:     opts,
		sessions: make(map[string]*accountSession),
	}
}

func (svc *Service) persistLocked() {
	if svc.opts.OnSave == nil {
		return
	}
	accounts := make([]AccountRecord, 0, len(svc.order))
	for _, id := range svc.order {
		if s, ok := svc.sessions[id]; ok {
			accounts = append(accounts, s.snapshot())
		}
	}
	active := svc.activeID
	go func() {
		_ = svc.opts.OnSave(accounts, active)
	}()
}

func (svc *Service) persistSync() error {
	if svc.opts.OnSave == nil {
		return nil
	}
	svc.mu.RLock()
	accounts := make([]AccountRecord, 0, len(svc.order))
	for _, id := range svc.order {
		if s, ok := svc.sessions[id]; ok {
			accounts = append(accounts, s.snapshot())
		}
	}
	active := svc.activeID
	svc.mu.RUnlock()
	return svc.opts.OnSave(accounts, active)
}

// LoadAccounts initializes the service with saved account records.
func (svc *Service) LoadAccounts(accounts []AccountRecord, activeID string) {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	svc.sessions = make(map[string]*accountSession, len(accounts))
	svc.order = svc.order[:0]
	for _, rec := range accounts {
		if strings.TrimSpace(rec.BaseURL) == "" {
			continue
		}
		if rec.ID == "" {
			rec.ID = AccountID(rec.BaseURL, rec.Account)
		}
		s := newAccountSession(rec, svc.opts, func() { _ = svc.persistSync() })
		svc.sessions[rec.ID] = s
		svc.order = append(svc.order, rec.ID)
	}
	if activeID != "" && svc.sessions[activeID] != nil {
		svc.activeID = activeID
	} else if len(svc.order) > 0 {
		svc.activeID = svc.order[0]
	} else {
		svc.activeID = ""
	}
}

// Configure adds or updates an account and sets it active.
func (svc *Service) Configure(baseURL, account, password, alias string) (AccountSummary, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	acct := strings.TrimSpace(account)
	if base == "" || acct == "" {
		return AccountSummary{}, errors.New("禅道地址和账号不能为空")
	}
	id := AccountID(base, acct)

	svc.mu.Lock()
	resolvedAlias := NormAlias(alias)
	if alias == "" {
		if old, ok := svc.sessions[id]; ok {
			old.mu.Lock()
			resolvedAlias = old.alias
			old.mu.Unlock()
		}
	}
	rec := AccountRecord{
		ID:       id,
		BaseURL:  base,
		Account:  acct,
		Alias:    resolvedAlias,
		Password: password,
		Cookies:  map[string]CookieEntry{},
	}
	s := newAccountSession(rec, svc.opts, func() { _ = svc.persistSync() })
	if _, exists := svc.sessions[id]; !exists {
		svc.order = append(svc.order, id)
	}
	svc.sessions[id] = s
	svc.activeID = id
	svc.mu.Unlock()

	if err := svc.persistSync(); err != nil {
		return AccountSummary{}, err
	}
	return AccountSummary{
		ID:       id,
		BaseURL:  base,
		Account:  acct,
		Alias:    resolvedAlias,
		LoggedIn: s.client.LoggedIn(),
	}, nil
}

// RenameAccount updates an account's alias.
func (svc *Service) RenameAccount(id, alias string) error {
	svc.mu.RLock()
	s, ok := svc.sessions[id]
	svc.mu.RUnlock()
	if !ok {
		return errors.New("账号不存在或已移除")
	}
	s.mu.Lock()
	s.alias = NormAlias(alias)
	s.mu.Unlock()
	return svc.persistSync()
}

// SwitchAccount activates another configured account.
func (svc *Service) SwitchAccount(id string) error {
	svc.mu.Lock()
	if _, ok := svc.sessions[id]; !ok {
		svc.mu.Unlock()
		return errors.New("账号不存在或已移除")
	}
	svc.activeID = id
	svc.mu.Unlock()
	return svc.persistSync()
}

// RemoveAccount removes an account (or active account if id is empty).
func (svc *Service) RemoveAccount(id string) error {
	svc.mu.Lock()
	target := id
	if target == "" {
		target = svc.activeID
	}
	delete(svc.sessions, target)
	nextOrder := make([]string, 0, len(svc.order))
	for _, oid := range svc.order {
		if oid != target {
			nextOrder = append(nextOrder, oid)
		}
	}
	svc.order = nextOrder
	if svc.activeID == target {
		if len(svc.order) > 0 {
			svc.activeID = svc.order[0]
		} else {
			svc.activeID = ""
		}
	}
	svc.mu.Unlock()
	return svc.persistSync()
}

func (svc *Service) mustActive() (*accountSession, error) {
	svc.mu.RLock()
	s := svc.sessions[svc.activeID]
	svc.mu.RUnlock()
	if s == nil {
		return nil, errors.New("未配置禅道账号，请按 a 添加并登录")
	}
	return s, nil
}

// ActiveAccount returns the active account summary, or nil if none configured.
func (svc *Service) ActiveAccount() *AccountSummary {
	svc.mu.RLock()
	defer svc.mu.RUnlock()
	s := svc.sessions[svc.activeID]
	if s == nil {
		return nil
	}
	s.mu.Lock()
	alias := s.alias
	s.mu.Unlock()
	return &AccountSummary{
		ID:       s.id,
		BaseURL:  s.baseURL,
		Account:  s.account,
		Alias:    alias,
		LoggedIn: s.client.LoggedIn(),
	}
}

// Accounts returns summaries of all configured accounts in insertion order.
func (svc *Service) Accounts() []AccountSummary {
	svc.mu.RLock()
	defer svc.mu.RUnlock()
	out := make([]AccountSummary, 0, len(svc.order))
	for _, id := range svc.order {
		s := svc.sessions[id]
		if s == nil {
			continue
		}
		s.mu.Lock()
		alias := s.alias
		s.mu.Unlock()
		out = append(out, AccountSummary{
			ID:       s.id,
			BaseURL:  s.baseURL,
			Account:  s.account,
			Alias:    alias,
			LoggedIn: s.client.LoggedIn(),
		})
	}
	return out
}

// EnsureLogin ensures the active account has a live session.
func (svc *Service) EnsureLogin(ctx context.Context) error {
	s, err := svc.mustActive()
	if err != nil {
		return err
	}
	return s.ensureLogin(ctx)
}

// FetchMine fetches all assigned tasks, bugs, and stories for the active account.
func (svc *Service) FetchMine(ctx context.Context, refresh bool) ([]Card, time.Time, bool, error) {
	s, err := svc.mustActive()
	if err != nil {
		return nil, time.Time{}, false, err
	}
	return s.fetchMine(ctx, refresh)
}

// FetchDetail fetches full details for a single work item.
func (svc *Service) FetchDetail(ctx context.Context, kind Kind, id int, fallback *Card) (Detail, error) {
	s, err := svc.mustActive()
	if err != nil {
		return Detail{}, err
	}
	return s.fetchDetail(ctx, kind, id, fallback)
}

// FetchImage downloads an image belonging to the active account's ZenTao instance.
func (svc *Service) FetchImage(ctx context.Context, imgURL string) (ImageData, error) {
	s, err := svc.mustActive()
	if err != nil {
		return ImageData{}, err
	}
	return s.fetchImage(ctx, imgURL)
}

// DownloadImage downloads an image (using disk cache if already present) and returns its absolute file path.
func (svc *Service) DownloadImage(ctx context.Context, imgURL, cacheRoot string) (string, error) {
	s, err := svc.mustActive()
	if err != nil {
		return "", err
	}
	// Deterministic filename per account + URL so repeat prompts reuse cached files.
	sum := sha1.Sum([]byte(imgURL))
	prefix := hex.EncodeToString(sum[:])[:10]
	baseName := sanitizeFileName(ImageDisplayName(imgURL))
	if baseName == "" {
		baseName = "image.png"
	}
	dir := filepath.Join(cacheRoot, s.id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	dest := filepath.Join(dir, prefix+"_"+baseName)
	if st, err := os.Stat(dest); err == nil && st.Size() > 0 {
		now := time.Now()
		_ = os.Chtimes(dest, now, now)
		return dest, nil
	}

	img, err := s.fetchImage(ctx, imgURL)
	if err != nil {
		return "", err
	}
	// Ensure filename has an extension matching detected media type.
	if filepath.Ext(dest) == "" {
		ext := strings.TrimPrefix(img.MediaType, "image/")
		if ext == "jpeg" {
			ext = "jpg"
		}
		dest += "." + ext
	}
	tmp := dest + ".tmp"
	if err := os.WriteFile(tmp, img.Bytes, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return dest, nil
}

func sanitizeFileName(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	if name == "." || name == "/" || name == ".." {
		return ""
	}
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
