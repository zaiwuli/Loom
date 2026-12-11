package p115

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type AdapterError struct {
	Code       string
	Uncertain  bool
	RemoteCode string
	Step       string
}

func (e *AdapterError) Error() string {
	if e.Step != "" && e.RemoteCode != "" {
		return fmt.Sprintf("%s (%s, remote=%s)", e.Code, e.Step, e.RemoteCode)
	}
	if e.RemoteCode != "" {
		return fmt.Sprintf("%s (remote=%s)", e.Code, e.RemoteCode)
	}
	if e.Step != "" {
		return fmt.Sprintf("%s (%s)", e.Code, e.Step)
	}
	return e.Code
}

type CloudFile struct {
	FID      string `json:"fid"`
	CID      string `json:"cid"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Pickcode string `json:"pickcode"`
	IsDir    bool   `json:"is_dir"`
	SHA1     string `json:"sha1"`
	ModTime  int64  `json:"mod_time,omitempty"`
}

type FilePage struct {
	Files       []CloudFile
	NextOffset  *int
	Breadcrumbs []PathSegment
}

type OfflineTask struct {
	InfoHash string `json:"info_hash"`
	URL      string `json:"url"`
	Name     string `json:"name"`
	Status   string `json:"status"` // downloading | success | failed
	TargetID string `json:"target_cid"`
	AddTime  int64  `json:"add_time"`
}

type DownloadInfo struct {
	URL     string
	Headers map[string]string
	SHA1    string
}

// Governor enforces circuit breaking and hourly/daily request budgets to protect the 115 account.
type Governor struct {
	mu           sync.Mutex
	circuitUntil time.Time
	circuitCode  string
	hourlyLimit  int
	dailyLimit   int
	hourBucket   int64
	hourCount    int
	dayBucket    int64
	dayCount     int
	totalCalls   int64
	totalErrors  int64
	onCircuit    func(until time.Time, code string)
}

type GovernorStatus struct {
	CircuitOpen bool      `json:"circuit_open"`
	CircuitCode string    `json:"circuit_code,omitempty"`
	ReopenAt    time.Time `json:"reopen_at,omitempty"`
	HourUsed    int       `json:"hour_used"`
	HourLimit   int       `json:"hour_limit"`
	DayUsed     int       `json:"day_used"`
	DayLimit    int       `json:"day_limit"`
}

func NewGovernor(hourlyLimit int) *Governor {
	return NewGovernorWithLimits(hourlyLimit, 0)
}

func NewGovernorWithLimits(hourlyLimit, dailyLimit int) *Governor {
	if hourlyLimit <= 0 {
		hourlyLimit = 600
	}
	if dailyLimit <= 0 {
		dailyLimit = hourlyLimit * 6
		if dailyLimit < 4000 && hourlyLimit >= 600 {
			dailyLimit = 4000
		}
	}
	return &Governor{hourlyLimit: hourlyLimit, dailyLimit: dailyLimit}
}

func (g *Governor) Status(now time.Time) GovernorStatus {
	g.mu.Lock()
	defer g.mu.Unlock()
	st := GovernorStatus{
		HourLimit: g.hourlyLimit,
		DayLimit:  g.dailyLimit,
	}
	if now.Before(g.circuitUntil) {
		st.CircuitOpen = true
		st.CircuitCode = g.circuitCode
		st.ReopenAt = g.circuitUntil
	}
	if now.Unix()/3600 == g.hourBucket {
		st.HourUsed = g.hourCount
	}
	if now.Unix()/86400 == g.dayBucket {
		st.DayUsed = g.dayCount
	}
	return st
}

func (g *Governor) SetOnCircuit(fn func(until time.Time, code string)) {
	g.mu.Lock()
	g.onCircuit = fn
	g.mu.Unlock()
}

func (g *Governor) RestoreCircuit(until time.Time, code string) {
	g.mu.Lock()
	if until.After(g.circuitUntil) {
		g.circuitUntil = until
		g.circuitCode = code
	}
	g.mu.Unlock()
}

func (g *Governor) Before(now time.Time) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if now.Before(g.circuitUntil) {
		return &AdapterError{Code: "REMOTE_CIRCUIT_OPEN", Step: g.circuitCode}
	}
	bucket := now.Unix() / 3600
	if bucket != g.hourBucket {
		g.hourBucket = bucket
		g.hourCount = 0
	}
	day := now.Unix() / 86400
	if day != g.dayBucket {
		g.dayBucket = day
		g.dayCount = 0
	}
	if g.hourCount >= g.hourlyLimit || (g.dailyLimit > 0 && g.dayCount >= g.dailyLimit) {
		return &AdapterError{Code: "REQUEST_BUDGET_EXCEEDED"}
	}
	g.hourCount++
	g.dayCount++
	g.totalCalls++
	return nil
}

func (g *Governor) Failure(code string, now time.Time) {
	g.mu.Lock()
	g.totalErrors++
	var until time.Time
	switch code {
	case "AUTH_OR_CHALLENGE_REQUIRED":
		until = now.Add(45 * time.Minute)
		g.circuitUntil = until
		g.circuitCode = code
	case "REMOTE_RATE_LIMIT":
		until = now.Add(10 * time.Minute)
		g.circuitUntil = until
		g.circuitCode = code
	}
	cb := g.onCircuit
	g.mu.Unlock()
	if !until.IsZero() && cb != nil {
		cb(until, code)
	}
}

// IsFatalRiskError reports whether err indicates an active 115 risk-control circuit, auth challenge,
// rate limit, or budget exhaustion where callers MUST immediately break out of batch loops.
func IsFatalRiskError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrCooldownActive) {
		return true
	}
	var aErr *AdapterError
	if errors.As(err, &aErr) {
		switch aErr.Code {
		case "REMOTE_CIRCUIT_OPEN", "AUTH_OR_CHALLENGE_REQUIRED", "REMOTE_RATE_LIMIT", "REQUEST_BUDGET_EXCEEDED":
			return true
		}
	}
	return false
}

func (g *Governor) CircuitErr(now time.Time) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if now.Before(g.circuitUntil) {
		return &AdapterError{Code: "REMOTE_CIRCUIT_OPEN", Step: g.circuitCode}
	}
	return nil
}

func (g *Governor) ResetCircuit() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.circuitUntil = time.Time{}
	g.circuitCode = ""
}

type cachedFilePage struct {
	page FilePage
	at   time.Time
}

const (
	dirCacheTTL    = 60 * time.Second
	maxCacheBucket = 256
)

// priorityCtxKey carries a per-request gateway Priority through ctx so
// paginated/chunked client operations (EnsureFolder paging, batch ops) can
// re-acquire the gateway before every underlying HTTP request instead of
// only once at the handler entry point.
type priorityCtxKey struct{}

// WithPriority returns a ctx carrying the gateway priority for this call.
func WithPriority(ctx context.Context, prio Priority) context.Context {
	return context.WithValue(ctx, priorityCtxKey{}, prio)
}

// PriorityFromCtx extracts a priority set by WithPriority.
func PriorityFromCtx(ctx context.Context) (Priority, bool) {
	p, ok := ctx.Value(priorityCtxKey{}).(Priority)
	return p, ok
}

// batchRetryBackoff is the delay between 990009 busy retries. Var (not const)
// so tests can shorten it.
var batchRetryBackoff = 4 * time.Second

func sleepBatchRetry(ctx context.Context) error {
	t := time.NewTimer(batchRetryBackoff)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// partialUncertainErr rewraps a batch failure that occurred after at least
// one chunk succeeded: the operation may have partially applied remotely,
// so Uncertain must be true regardless of the underlying error's flag.
func partialUncertainErr(err error) error {
	var aErr *AdapterError
	if errors.As(err, &aErr) {
		cp := *aErr
		cp.Uncertain = true
		return &cp
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &AdapterError{Code: "PARTIAL_CONTEXT_ABORTED", Uncertain: true}
	}
	return &AdapterError{Code: "PARTIAL_BATCH_FAILURE", Uncertain: true}
}

type Client struct {
	cookie     string
	userAgent  string
	httpClient *http.Client
	gov        *Governor
	onCooldown  func(time.Duration)
	// AcquireHook, when set, is invoked before every underlying HTTP request
	// if the ctx carries a Priority (see WithPriority). No-op otherwise, so
	// internal callers (poller etc.) are unaffected.
	AcquireHook func(ctx context.Context) error

	// Overridable base URLs for deterministic contract tests.
	webAPIBase  string
	natsortBase string
	lixianBase  string
	proAPIBase  string
	lifeAPIBase string

	reqMu       sync.Mutex
	writeMu     sync.Mutex // strict single-flight lock for mutating 115 writes
	nextReqAt   time.Time
	minInterval time.Duration

	folderMu sync.Mutex

	cacheMu     sync.Mutex
	dirCache    map[string]cachedFilePage // "cid:offset" -> page
	natsortCIDs map[string]time.Time      // "cid" -> breadcrumb

	snapMu    sync.Mutex
	snapAt    time.Time
	snapItems []OfflineTask

	signMu   sync.Mutex
	signAt   time.Time
	signUID  string
	signVal  string
	signTime int64
}

func NewClient(cookie string, gov *Governor) (*Client, error) {
	cookie = strings.TrimSpace(cookie)
	if cookie == "" {
		return nil, errors.New("COOKIE_REQUIRED")
	}
	if gov == nil {
		gov = NewGovernor(0)
	}
	directTransport := http.DefaultTransport.(*http.Transport).Clone()
	directTransport.Proxy = nil // 115 API always connects directly (proxy is scoped strictly to Git & Telegram)
	return &Client{
		cookie:    cookie,
		userAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
		httpClient: &http.Client{
			Timeout:   45 * time.Second,
			Transport: directTransport,
		},
		gov:         gov,
		webAPIBase:  "https://webapi.115.com",
		natsortBase: "https://aps.115.com",
		lixianBase:  "https://115.com",
		proAPIBase:  "https://proapi.115.com",
		lifeAPIBase: "https://lifebehavior.115.com",
		minInterval: 1500 * time.Millisecond,
		dirCache:    make(map[string]cachedFilePage),
	}, nil
}

func (c *Client) SetOnCooldown(fn func(time.Duration)) {
	c.onCooldown = fn
}

func (c *Client) InvalidateDirCache(cids ...string) {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	if len(cids) == 0 {
		clear(c.dirCache)
		return
	}
	for _, cid := range cids {
		if cid == "" {
			continue
		}
		prefix := cid + ":"
		for k := range c.dirCache {
			if strings.HasPrefix(k, prefix) {
				delete(c.dirCache, k)
			}
		}
	}
}

func (c *Client) doJSON(ctx context.Context, method, rawURL string, form url.Values, mutation bool) (map[string]any, error) {
	parsed, _, err := c.doJSONWithCookies(ctx, method, rawURL, form, mutation)
	return parsed, err
}

func (c *Client) doJSONWithCookies(ctx context.Context, method, rawURL string, form url.Values, mutation bool) (map[string]any, []*http.Cookie, error) {
	res, cookies, err := c.doJSONWithCookiesInner(ctx, method, rawURL, form, mutation)
	if err != nil && mutation {
		// An uncertain write may have been applied remotely despite the
		// error (even a single-chunk failure before any success was
		// recorded): conservatively drop cached listings so follow-up
		// reads/stats don't act on a stale snapshot.
		var aErr *AdapterError
		if errors.As(err, &aErr) && aErr.Uncertain {
			c.InvalidateDirCache()
		}
	}
	return res, cookies, err
}

func (c *Client) doJSONWithCookiesInner(ctx context.Context, method, rawURL string, form url.Values, mutation bool) (map[string]any, []*http.Cookie, error) {
	if mutation {
		c.writeMu.Lock()
		defer c.writeMu.Unlock()
	}
	if c.AcquireHook != nil {
		if _, hasPrio := PriorityFromCtx(ctx); hasPrio {
			if err := c.AcquireHook(ctx); err != nil {
				return nil, nil, err
			}
		}
	}
	if err := c.gov.CircuitErr(time.Now()); err != nil {
		return nil, nil, err
	}
	c.reqMu.Lock()
	now := time.Now()
	if err := c.gov.CircuitErr(now); err != nil {
		c.reqMu.Unlock()
		return nil, nil, err
	}
	slot := now
	if c.nextReqAt.After(slot) {
		slot = c.nextReqAt
	}
	wait := slot.Sub(now)
	jitter := time.Duration(0)
	if c.minInterval >= 500*time.Millisecond {
		jitter = time.Duration(rand.IntN(450)) * time.Millisecond
	}
	c.nextReqAt = slot.Add(c.minInterval + jitter)
	c.reqMu.Unlock()

	if wait > 0 {
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, nil, ctx.Err()
		case <-timer.C:
		}
	}
	if err := c.gov.Before(time.Now()); err != nil {
		return nil, nil, err
	}

	var bodyReader io.Reader
	if form != nil {
		bodyReader = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bodyReader)
	if err != nil {
		return nil, nil, &AdapterError{Code: "REQUEST_BUILD_FAILED"}
	}
	req.Header.Set("Cookie", c.cookie)
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Referer", "https://115.com/")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, nil, err
		}
		c.gov.Failure("REMOTE_UNAVAILABLE", time.Now())
		// Never include raw HTTP error text which could embed signed URLs or tokens.
		return nil, nil, &AdapterError{Code: "REMOTE_UNAVAILABLE", Uncertain: mutation}
	}
	defer resp.Body.Close()
	respCookies := resp.Cookies()

	if resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusForbidden {
		c.gov.Failure("AUTH_OR_CHALLENGE_REQUIRED", time.Now())
		if c.onCooldown != nil {
			c.onCooldown(45 * time.Minute)
		}
		return nil, nil, &AdapterError{Code: "AUTH_OR_CHALLENGE_REQUIRED", RemoteCode: strconv.Itoa(resp.StatusCode)}
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		c.gov.Failure("REMOTE_RATE_LIMIT", time.Now())
		if c.onCooldown != nil {
			c.onCooldown(10 * time.Minute)
		}
		return nil, nil, &AdapterError{Code: "REMOTE_RATE_LIMIT", RemoteCode: "429"}
	}
	if resp.StatusCode >= 500 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		c.gov.Failure("REMOTE_UNAVAILABLE", time.Now())
		return nil, nil, &AdapterError{Code: "REMOTE_UNAVAILABLE", RemoteCode: strconv.Itoa(resp.StatusCode), Uncertain: mutation}
	}

	limited := io.LimitReader(resp.Body, 4*1024*1024)
	raw, err := io.ReadAll(limited)
	if err != nil {
		c.gov.Failure("REMOTE_UNAVAILABLE", time.Now())
		return nil, nil, &AdapterError{Code: "REMOTE_UNAVAILABLE", Uncertain: mutation}
	}

	var parsed map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&parsed); err != nil {
		low := strings.ToLower(string(raw[:min(len(raw), 512)]))
		if strings.Contains(low, "<html") || strings.Contains(low, "<!doctype") || strings.Contains(low, "captcha") || strings.Contains(low, "验证") {
			c.gov.Failure("AUTH_OR_CHALLENGE_REQUIRED", time.Now())
			if c.onCooldown != nil {
				c.onCooldown(45 * time.Minute)
			}
			return nil, nil, &AdapterError{Code: "AUTH_OR_CHALLENGE_REQUIRED", RemoteCode: "html_waf", Uncertain: mutation}
		}
		return nil, nil, &AdapterError{Code: "REMOTE_RESPONSE_INVALID", Uncertain: mutation}
	}
	if isStateFalse(parsed["state"]) {
		code := firstString(parsed, "errno", "errcode", "errNo", "code")
		msg := firstString(parsed, "message", "error", "msg")
		if len(msg) > 120 {
			msg = msg[:120]
		}
		switch code {
		case "99", "401", "911", "990001", "40101012", "40101017":
			c.gov.Failure("AUTH_OR_CHALLENGE_REQUIRED", time.Now())
			if c.onCooldown != nil {
				c.onCooldown(45 * time.Minute)
			}
			return nil, nil, &AdapterError{Code: "AUTH_OR_CHALLENGE_REQUIRED", RemoteCode: code, Step: msg}
		case "990009":
			// 115 returns 990009 when a previous async move/delete is still in progress ("操作尚未执行完成，请稍后再试").
			// Never trip the 30-minute auth circuit breaker for this transient busy state.
			return nil, nil, &AdapterError{Code: "REMOTE_BUSY", RemoteCode: code, Step: msg}
		case "429", "10001", "10008", "50038":
			c.gov.Failure("REMOTE_RATE_LIMIT", time.Now())
			if c.onCooldown != nil {
				c.onCooldown(10 * time.Minute)
			}
			return nil, nil, &AdapterError{Code: "REMOTE_RATE_LIMIT", RemoteCode: code, Step: msg}
		default:
			return nil, nil, &AdapterError{Code: "REMOTE_REJECTED", RemoteCode: code, Step: msg}
		}
	}
	return parsed, respCookies, nil
}

func isStateFalse(v any) bool {
	switch t := v.(type) {
	case bool:
		return !t
	case json.Number:
		return t.String() == "0"
	case float64:
		return t == 0
	case string:
		return strings.EqualFold(t, "false") || t == "0"
	default:
		return false
	}
}

func (c *Client) isNatsortCID(cid string) bool {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	if c.natsortCIDs == nil {
		return false
	}
	if exp, ok := c.natsortCIDs[cid]; ok && time.Now().Before(exp) {
		return true
	}
	return false
}

func (c *Client) markNatsortCID(cid string) {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	if c.natsortCIDs == nil {
		c.natsortCIDs = make(map[string]time.Time)
	}
	if len(c.natsortCIDs) >= maxCacheBucket {
		clear(c.natsortCIDs)
	}
	c.natsortCIDs[cid] = time.Now().Add(30 * time.Minute)
}

func (c *Client) fetchFilesJSON(ctx context.Context, cid string, offset, limit int) (map[string]any, error) {
	q := url.Values{
		"aid":           {"1"},
		"cid":           {cid},
		"offset":        {strconv.Itoa(offset)},
		"show_dir":      {"1"},
		"limit":         {strconv.Itoa(limit)},
		"cur":           {"1"},
		"count_folders": {"1"}, // synced from p115client fs_files defaults
		"format":        {"json"},
	}
	if c.isNatsortCID(cid) {
		q.Set("natsort", "1")
		return c.doJSON(ctx, http.MethodGet, c.natsortBase+"/natsort/files.php?"+q.Encode(), nil, false)
	}
	resp, err := c.doJSON(ctx, http.MethodGet, c.webAPIBase+"/files?"+q.Encode(), nil, false)
	if err != nil {
		var aErr *AdapterError
		if errors.As(err, &aErr) && aErr.RemoteCode == "20130827" {
			c.markNatsortCID(cid)
			q.Set("natsort", "1")
			return c.doJSON(ctx, http.MethodGet, c.natsortBase+"/natsort/files.php?"+q.Encode(), nil, false)
		}
		return nil, err
	}
	return resp, nil
}

func verifyCIDResponse(resp map[string]any, cid string) ([]string, error) {
	parts := extractBreadcrumb(resp["path"])
	if cid == "0" {
		if len(parts) == 0 {
			return []string{"0"}, nil
		}
		return parts, nil
	}
	if len(parts) > 0 && parts[len(parts)-1] == cid {
		return parts, nil
	}
	topCID := firstString(resp, "cid")
	if len(parts) == 0 && topCID == cid {
		return []string{"0", cid}, nil
	}
	got := topCID
	if len(parts) > 0 {
		got = parts[len(parts)-1]
	}
	if got == "" {
		got = "empty"
	}
	return nil, &AdapterError{Code: "CID_NOT_VERIFIED", Step: cid, RemoteCode: "got=" + got}
}

func (c *Client) Files(ctx context.Context, cid string, offset int) (FilePage, error) {
	if err := c.gov.CircuitErr(time.Now()); err != nil {
		return FilePage{}, err
	}
	cacheKey := cid + ":" + strconv.Itoa(offset)
	c.cacheMu.Lock()
	if c.dirCache != nil {
		if entry, ok := c.dirCache[cacheKey]; ok && time.Since(entry.at) < dirCacheTTL {
			out := FilePage{
				Files:       append([]CloudFile(nil), entry.page.Files...),
				NextOffset:  entry.page.NextOffset,
				Breadcrumbs: append([]PathSegment(nil), entry.page.Breadcrumbs...),
			}
			c.cacheMu.Unlock()
			return out, nil
		}
	}
	c.cacheMu.Unlock()

	resp, err := c.fetchFilesJSON(ctx, cid, offset, 1150)
	if err != nil {
		return FilePage{}, err
	}
	// Verify returned breadcrumb path ends with requested CID (prevents silent fallback to root).
	parts, err := verifyCIDResponse(resp, cid)
	if err != nil {
		return FilePage{}, err
	}
	rawList, ok := resp["data"].([]any)
	if !ok {
		return FilePage{}, &AdapterError{Code: "INVALID_FILE_LIST"}
	}
	files := make([]CloudFile, 0, len(rawList))
	for _, entry := range rawList {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		fid := firstString(m, "fid")
		dirCID := firstString(m, "cid")
		isDir := fid == ""
		id := fid
		if isDir {
			id = dirCID
		}
		modTime := asInt64(m["te"])
		if modTime <= 0 {
			modTime = asInt64(m["tp"])
		}
		files = append(files, CloudFile{
			FID:      id,
			CID:      cid,
			Name:     firstString(m, "n"),
			Size:     asInt64(m["s"]),
			Pickcode: firstString(m, "pc"),
			IsDir:    isDir,
			SHA1:     strings.ToLower(firstString(m, "sha", "sha1")),
			ModTime:  modTime,
		})
	}
	count := int(asInt64(resp["count"]))
	var nextOffset *int
	if len(rawList) > 0 && offset+len(rawList) < count {
		n := offset + len(rawList)
		nextOffset = &n
	}
	page := FilePage{Files: files, NextOffset: nextOffset, Breadcrumbs: extractBreadcrumbSegments(resp["path"])}

	now := time.Now()
	c.cacheMu.Lock()
	if c.dirCache == nil {
		c.dirCache = make(map[string]cachedFilePage)
	}
	if len(c.dirCache) >= maxCacheBucket {
		clear(c.dirCache)
	}
	c.dirCache[cacheKey] = cachedFilePage{
		page: FilePage{
			Files:       append([]CloudFile(nil), files...),
			NextOffset:  nextOffset,
			Breadcrumbs: append([]PathSegment(nil), page.Breadcrumbs...),
		},
		at: now,
	}
	_ = parts
	c.cacheMu.Unlock()

	return page, nil
}

func (c *Client) EnsureFolder(ctx context.Context, parentCID, name string) (string, error) {
	c.folderMu.Lock()
	defer c.folderMu.Unlock()

	offset := 0
	for range 100 {
		page, err := c.Files(ctx, parentCID, offset)
		if err != nil {
			return "", err
		}
		var matches []CloudFile
		for _, f := range page.Files {
			if f.IsDir && f.Name == name {
				matches = append(matches, f)
			}
		}
		if len(matches) > 1 {
			return "", &AdapterError{Code: "AMBIGUOUS_FOLDER", Step: name}
		}
		if len(matches) == 1 {
			return matches[0].FID, nil
		}
		if page.NextOffset == nil {
			break
		}
		offset = *page.NextOffset
	}

	form := url.Values{"pid": {parentCID}, "cname": {name}}
	resp, err := c.doJSON(ctx, http.MethodPost, c.webAPIBase+"/files/add", form, true)
	if err != nil {
		return "", err
	}
	cid := firstString(resp, "cid", "file_id")
	if cid == "" {
		if data, ok := resp["data"].(map[string]any); ok {
			cid = firstString(data, "cid", "file_id")
		}
	}
	if cid == "" {
		return "", &AdapterError{Code: "FOLDER_CREATE_UNKNOWN", Uncertain: true}
	}
	c.InvalidateDirCache(parentCID)
	return cid, nil
}

func (c *Client) Rename(ctx context.Context, parentCID, fid, newName string) error {
	fid = strings.TrimSpace(fid)
	newName = strings.TrimSpace(newName)
	if fid == "" || newName == "" {
		return fmt.Errorf("rename requires fid and newName")
	}
	// p115client's canonical web rename is /files/batch_rename (its fs_edit
	// docs do not list a `name` attribute for the legacy edit endpoint).
	// Note: the new name must keep any extension, or 115 truncates at the
	// last dot. Callers always pass complete names.
	return c.BatchRename(ctx, parentCID, map[string]string{fid: newName})
}

// BatchRename renames up to 50 files/folders per HTTP request via
// /files/batch_rename (files_new_name[{fid}] = newName), retrying the
// retryable 990009 busy code with backoff. New names must keep extensions.
func (c *Client) BatchRename(ctx context.Context, sourceCID string, renames map[string]string) error {
	if len(renames) == 0 {
		return nil
	}
	fids := make([]string, 0, len(renames))
	for fid := range renames {
		fids = append(fids, fid)
	}
	sort.Strings(fids)
	anySucceeded := false
	defer func() {
		if !anySucceeded {
			return
		}
		if sourceCID == "" {
			c.InvalidateDirCache()
		} else {
			c.InvalidateDirCache(sourceCID)
		}
	}()
	const chunkSize = 50
	for i := 0; i < len(fids); i += chunkSize {
		end := i + chunkSize
		if end > len(fids) {
			end = len(fids)
		}
		form := url.Values{}
		for _, fid := range fids[i:end] {
			form.Set(fmt.Sprintf("files_new_name[%s]", fid), renames[fid])
		}
		var lastErr error
		for attempt := 0; attempt < 4; attempt++ {
			_, lastErr = c.doJSON(ctx, http.MethodPost, c.webAPIBase+"/files/batch_rename", form, true)
			if lastErr == nil {
				break
			}
			var aErr *AdapterError
			if !errors.As(lastErr, &aErr) || aErr.RemoteCode != "990009" {
				if anySucceeded {
					return partialUncertainErr(lastErr)
				}
				return lastErr
			}
			if attempt < 3 {
				if serr := sleepBatchRetry(ctx); serr != nil {
					if anySucceeded {
						return partialUncertainErr(serr)
					}
					return serr
				}
			}
		}
		if lastErr != nil {
			if anySucceeded {
				return partialUncertainErr(lastErr)
			}
			return lastErr
		}
		anySucceeded = true
	}
	return nil
}

func (c *Client) BatchMove(ctx context.Context, sourceCID string, fids []string, targetCID string) error {
	if len(fids) == 0 {
		return nil
	}
	anySucceeded := false
	defer func() {
		if anySucceeded {
			if sourceCID == "" || targetCID == "" {
				c.InvalidateDirCache()
			} else {
				c.InvalidateDirCache(sourceCID, targetCID)
			}
		}
	}()
	const chunkSize = 50
	for i := 0; i < len(fids); i += chunkSize {
		end := i + chunkSize
		if end > len(fids) {
			end = len(fids)
		}
		form := url.Values{"pid": {targetCID}}
		for j, fid := range fids[i:end] {
			form.Set(fmt.Sprintf("fid[%d]", j), fid)
		}
		var lastErr error
		for attempt := 0; attempt < 4; attempt++ {
			_, lastErr = c.doJSON(ctx, http.MethodPost, c.webAPIBase+"/files/move", form, true)
			if lastErr == nil {
				break
			}
			var aErr *AdapterError
			if !errors.As(lastErr, &aErr) || aErr.RemoteCode != "990009" {
				if anySucceeded {
					return partialUncertainErr(lastErr)
				}
				return lastErr
			}
			if attempt < 3 {
				if serr := sleepBatchRetry(ctx); serr != nil {
					if anySucceeded {
						return partialUncertainErr(serr)
					}
					return serr
				}
			}
		}
		if lastErr != nil {
			if anySucceeded {
				return partialUncertainErr(lastErr)
			}
			return lastErr
		}
		anySucceeded = true
	}
	return nil
}

// BatchDelete moves up to 50 FIDs per HTTP request into the 115 recycle bin (/rb/delete).
func (c *Client) BatchDelete(ctx context.Context, sourceCID string, fids []string) error {
	if len(fids) == 0 {
		return nil
	}
	anySucceeded := false
	defer func() {
		if !anySucceeded {
			return
		}
		if sourceCID == "" {
			c.InvalidateDirCache()
		} else {
			c.InvalidateDirCache(sourceCID)
		}
	}()
	const chunkSize = 50
	for i := 0; i < len(fids); i += chunkSize {
		end := i + chunkSize
		if end > len(fids) {
			end = len(fids)
		}
		form := url.Values{"ignore_warn": {"1"}}
		for j, fid := range fids[i:end] {
			form.Set(fmt.Sprintf("fid[%d]", j), fid)
		}
		var lastErr error
		for attempt := 0; attempt < 4; attempt++ {
			_, lastErr = c.doJSON(ctx, http.MethodPost, c.webAPIBase+"/rb/delete", form, true)
			if lastErr == nil {
				break
			}
			var aErr *AdapterError
			if !errors.As(lastErr, &aErr) || aErr.RemoteCode != "990009" {
				if anySucceeded {
					return partialUncertainErr(lastErr)
				}
				return lastErr
			}
			if attempt < 3 {
				if serr := sleepBatchRetry(ctx); serr != nil {
					if anySucceeded {
						return partialUncertainErr(serr)
					}
					return serr
				}
			}
		}
		if lastErr != nil {
			if anySucceeded {
				return partialUncertainErr(lastErr)
			}
			return lastErr
		}
		anySucceeded = true
	}
	return nil
}

func (c *Client) offlineSign(ctx context.Context) (uid, sign string, ts int64, err error) {
	c.signMu.Lock()
	if c.signVal != "" && time.Since(c.signAt) < 10*time.Minute {
		uid, sign, ts = c.signUID, c.signVal, c.signTime
		c.signMu.Unlock()
		return uid, sign, ts, nil
	}
	c.signMu.Unlock()

	rawURL := fmt.Sprintf("%s/?ct=offline&ac=space&_=%d", c.lixianBase, time.Now().UnixMilli())
	resp, err := c.doJSON(ctx, http.MethodGet, rawURL, nil, false)
	if err != nil {
		return "", "", 0, err
	}
	sign = firstString(resp, "sign")
	ts = asInt64(resp["time"])
	uid = extractUIDFromCookie(c.cookie)
	if sign == "" {
		return "", "", 0, &AdapterError{Code: "OFFLINE_SIGN_UNAVAILABLE"}
	}
	c.signMu.Lock()
	c.signAt = time.Now()
	c.signUID, c.signVal, c.signTime = uid, sign, ts
	c.signMu.Unlock()
	return uid, sign, ts, nil
}

func (c *Client) SubmitOffline(ctx context.Context, links []string, targetCID string) error {
	if len(links) == 0 || len(links) > 10 {
		return errors.New("SUBMIT_BATCH_LIMIT_10")
	}
	uid, sign, ts, err := c.offlineSign(ctx)
	if err != nil {
		return err
	}
	form := url.Values{
		"wp_path_id": {targetCID},
		"uid":        {uid},
		"sign":       {sign},
		"time":       {strconv.FormatInt(ts, 10)},
	}
	for i, l := range links {
		form.Set(fmt.Sprintf("url[%d]", i), l)
	}
	resp, err := c.doJSON(ctx, http.MethodPost, c.lixianBase+"/web/lixian/?ct=lixian&ac=add_task_urls", form, true)
	if err != nil {
		return err
	}
	if results, ok := resp["result"].([]any); ok {
		for _, item := range results {
			if m, ok := item.(map[string]any); ok {
				if st, exists := m["state"].(bool); exists && !st {
					return &AdapterError{Code: "PARTIAL_SUBMISSION_REQUIRES_RECONCILIATION", Uncertain: true}
				}
			}
		}
	}
	c.InvalidateOfflineCache()
	return nil
}

func (c *Client) InvalidateOfflineCache() {
	c.snapMu.Lock()
	c.snapAt = time.Time{}
	c.snapMu.Unlock()
}

func (c *Client) OfflineSnapshot(ctx context.Context) ([]OfflineTask, error) {
	c.snapMu.Lock()
	defer c.snapMu.Unlock()

	if time.Since(c.snapAt) < 20*time.Second && c.snapItems != nil {
		out := make([]OfflineTask, len(c.snapItems))
		copy(out, c.snapItems)
		return out, nil
	}

	uid := extractUIDFromCookie(c.cookie)
	form := url.Values{"page": {"1"}, "page_size": {"100"}, "uid": {uid}}
	resp, err := c.doJSON(ctx, http.MethodPost, c.lixianBase+"/web/lixian/?ct=lixian&ac=task_lists", form, false)
	if err != nil {
		return nil, err
	}
	rawList, _ := resp["tasks"].([]any)
	if rawList == nil {
		if data, ok := resp["data"].([]any); ok {
			rawList = data
		} else if dm, ok := resp["data"].(map[string]any); ok {
			if l, ok := dm["tasks"].([]any); ok {
				rawList = l
			} else if l, ok := dm["list"].([]any); ok {
				rawList = l
			}
		}
	}
	if rawList == nil {
		rawList = []any{}
	}
	tasks := make([]OfflineTask, 0, len(rawList))
	for _, entry := range rawList {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		stNum := asInt64(m["status"])
		st := "downloading"
		if stNum == 2 {
			st = "success"
		} else if stNum < 0 {
			st = "failed"
		}
		tasks = append(tasks, OfflineTask{
			InfoHash: strings.ToLower(firstString(m, "info_hash", "hash")),
			URL:      firstString(m, "url"),
			Name:     firstString(m, "name", "file_name"),
			Status:   st,
			TargetID: firstString(m, "wp_path_id"),
			AddTime:  asInt64(m["add_time"]),
		})
	}
	c.snapAt = time.Now()
	c.snapItems = tasks
	out := make([]OfflineTask, len(tasks))
	copy(out, tasks)
	return out, nil
}

func mapUnzipStatus(resp map[string]any) string {
	data, ok := resp["data"].(map[string]any)
	if !ok {
		return "unknown"
	}
	raw, exists := data["unzip_status"]
	if !exists {
		return "unknown"
	}
	switch asInt64(raw) {
	case 0, 1:
		return "running"
	case 2, 3, 7:
		return "failed"
	case 4:
		return "success"
	case 6:
		return "password"
	default:
		return "unknown"
	}
}

func (c *Client) PrepareExtract(ctx context.Context, pickcode, secret string) (string, error) {
	form := url.Values{"pick_code": {pickcode}, "secret": {secret}}
	resp, err := c.doJSON(ctx, http.MethodPost, c.webAPIBase+"/files/push_extract", form, true)
	if err != nil {
		return "", err
	}
	return mapUnzipStatus(resp), nil
}

func (c *Client) InspectExtract(ctx context.Context, pickcode string) (string, error) {
	q := url.Values{"pick_code": {pickcode}}
	resp, err := c.doJSON(ctx, http.MethodGet, c.webAPIBase+"/files/push_extract?"+q.Encode(), nil, false)
	if err != nil {
		return "", err
	}
	return mapUnzipStatus(resp), nil
}

func (c *Client) StartExtract(ctx context.Context, pickcode, outputCID string) (string, error) {
	// 115 requires enumerating top-level entries via /files/extract_list before posting /files/add_extract_file.
	form := url.Values{
		"pick_code": {pickcode},
		"paths":     {"文件"},
		"to_pid":    {outputCID},
	}
	marker := ""
	entryCount := 0
	seenEntries := map[string]bool{}
	for range 100 {
		q := url.Values{
			"pick_code":   {pickcode},
			"file_name":   {""},
			"paths":       {"文件"},
			"next_marker": {marker},
			"page_count":  {"999"},
		}
		listResp, err := c.doJSON(ctx, http.MethodGet, c.webAPIBase+"/files/extract_info?"+q.Encode(), nil, false)
		if err != nil {
			return "", err
		}
		data, ok := listResp["data"].(map[string]any)
		if !ok {
			return "", &AdapterError{Code: "INVALID_ARCHIVE_MANIFEST"}
		}
		items, ok := data["list"].([]any)
		if !ok {
			return "", &AdapterError{Code: "INVALID_ARCHIVE_MANIFEST"}
		}
		for _, raw := range items {
			m, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			name := strings.Trim(firstString(m, "file_name"), "/")
			if name == "" {
				continue
			}
			isDirEntry := asInt64(m["file_category"]) == 0
			dedupeKey := name
			if isDirEntry {
				dedupeKey = "d:" + name
			} else {
				dedupeKey = "f:" + name
			}
			if seenEntries[dedupeKey] {
				continue
			}
			seenEntries[dedupeKey] = true
			if isDirEntry {
				form.Add("extract_dir[]", name)
			} else {
				form.Add("extract_file[]", name)
			}
			entryCount++
		}
		marker = firstString(data, "next_marker")
		if marker == "" {
			break
		}
	}
	if entryCount == 0 {
		return "", &AdapterError{Code: "EMPTY_ARCHIVE"}
	}

	resp, err := c.doJSON(ctx, http.MethodPost, c.webAPIBase+"/files/add_extract_file", form, true)
	if err != nil {
		return "", err
	}
	remoteID := firstString(resp, "extract_id")
	if remoteID == "" {
		if data, ok := resp["data"].(map[string]any); ok {
			remoteID = firstString(data, "extract_id")
		}
	}
	if remoteID == "" {
		return "", &AdapterError{Code: "EXTRACT_SUBMISSION_UNKNOWN", Uncertain: true}
	}
	return remoteID, nil
}

func (c *Client) ExtractStatus(ctx context.Context, remoteID string) (string, error) {
	q := url.Values{"extract_id": {remoteID}}
	resp, err := c.doJSON(ctx, http.MethodGet, c.webAPIBase+"/files/add_extract_file?"+q.Encode(), nil, false)
	if err != nil {
		return "", err
	}
	data, ok := resp["data"].(map[string]any)
	if !ok || len(data) == 0 {
		return "unknown", nil
	}
	if asInt64(data["extract_status"]) == -1 {
		return "failed", nil
	}
	pct := strings.TrimSuffix(strings.TrimSpace(firstString(data, "percent", "progress")), "%")
	if pct == "100" || asInt64(data["percent"]) >= 100 || asInt64(data["progress"]) >= 100 {
		return "success", nil
	}
	return "running", nil
}

func (c *Client) DownloadURL(ctx context.Context, pickcode string) (DownloadInfo, error) {
	key, err := GenerateM115Key()
	if err != nil {
		return DownloadInfo{}, &AdapterError{Code: "DOWNLOAD_CAPABILITY_UNAVAILABLE"}
	}
	downPayload := map[string]string{"pickcode": pickcode}
	if uid := extractUIDFromCookie(c.cookie); uid != "" {
		downPayload["user_id"] = uid // p115client download_url_app always sends user_id
	}
	payload, _ := json.Marshal(downPayload)
	encoded := M115Encode(payload, key)
	rawURL := fmt.Sprintf("%s/app/chrome/downurl?t=%d", c.proAPIBase, time.Now().Unix())
	resp, respCookies, err := c.doJSONWithCookies(ctx, http.MethodPost, rawURL, url.Values{"data": {encoded}}, false)
	if err != nil {
		return DownloadInfo{}, err
	}
	encData := firstString(resp, "data")
	if encData == "" {
		return DownloadInfo{}, &AdapterError{Code: "DOWNLOAD_CAPABILITY_UNAVAILABLE"}
	}
	plain, err := M115Decode(encData, key)
	if err != nil {
		return DownloadInfo{}, &AdapterError{Code: "DOWNLOAD_CAPABILITY_UNAVAILABLE"}
	}
	var decoded map[string]any
	if err := json.Unmarshal(plain, &decoded); err != nil {
		return DownloadInfo{}, &AdapterError{Code: "DOWNLOAD_CAPABILITY_UNAVAILABLE"}
	}
	mergedCookie := mergeCookieHeader(c.cookie, respCookies)
	for _, val := range decoded {
		if m, ok := val.(map[string]any); ok {
			if urlObj, ok := m["url"].(map[string]any); ok {
				if u := firstString(urlObj, "url"); u != "" {
					return DownloadInfo{
						URL: u,
						Headers: map[string]string{
							"User-Agent": c.userAgent,
							"Cookie":     mergedCookie,
						},
						SHA1: strings.ToLower(firstString(m, "sha1")),
					}, nil
				}
			}
		}
	}
	return DownloadInfo{}, &AdapterError{Code: "DOWNLOAD_CAPABILITY_UNAVAILABLE"}
}

func verifyBreadcrumb(raw any, cid string) bool {
	parts := extractBreadcrumb(raw)
	return len(parts) > 0 && parts[len(parts)-1] == cid
}

type PathSegment struct {
	CID  string `json:"cid"`
	Name string `json:"name"`
}

func extractBreadcrumbSegments(raw any) []PathSegment {
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]PathSegment, 0, len(list))
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			id := firstString(m, "cid", "file_id")
			if id == "" {
				continue
			}
			name := firstString(m, "name")
			if name == "" {
				if id == "0" {
					name = "115 根目录"
				} else {
					name = id
				}
			}
			out = append(out, PathSegment{CID: id, Name: name})
		}
	}
	return out
}

func (c *Client) DirectoryBreadcrumbs(ctx context.Context, cid string) ([]PathSegment, error) {
	if err := c.gov.CircuitErr(time.Now()); err != nil {
		return nil, err
	}
	resp, err := c.fetchFilesJSON(ctx, cid, 0, 1)
	if err != nil {
		return nil, err
	}
	if _, err := verifyCIDResponse(resp, cid); err != nil {
		return nil, err
	}
	segs := extractBreadcrumbSegments(resp["path"])
	if len(segs) == 0 {
		if cid == "0" {
			return []PathSegment{{CID: "0", Name: "115 根目录"}}, nil
		}
		return []PathSegment{{CID: "0", Name: "115 根目录"}, {CID: cid, Name: cid}}, nil
	}
	return segs, nil
}

func extractBreadcrumb(raw any) []string {
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			if id := firstString(m, "cid", "file_id"); id != "" {
				out = append(out, id)
			}
		}
	}
	return out
}

func extractUIDFromCookie(cookie string) string {
	for _, part := range strings.Split(cookie, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) == 2 && strings.EqualFold(kv[0], "UID") {
			if idx := strings.IndexByte(kv[1], '_'); idx > 0 {
				return kv[1][:idx]
			}
			return kv[1]
		}
	}
	return ""
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch t := v.(type) {
		case string:
			if t != "" {
				return t
			}
		case float64:
			return strconv.FormatInt(int64(t), 10)
		case json.Number:
			return t.String()
		}
	}
	return ""
}

func asInt64(v any) int64 {
	switch t := v.(type) {
	case json.Number:
		if n, err := t.Int64(); err == nil {
			return n
		}
		if f, err := t.Float64(); err == nil {
			return int64(f)
		}
		return 0
	case float64:
		return int64(t)
	case int64:
		return t
	case int:
		return int64(t)
	case string:
		n, _ := strconv.ParseInt(t, 10, 64)
		return n
	default:
		return 0
	}
}

func mergeCookieHeader(base string, updates []*http.Cookie) string {
	if len(updates) == 0 {
		return base
	}
	order := make([]string, 0, 16)
	kv := make(map[string]string, 16)
	for _, seg := range strings.Split(base, ";") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		eq := strings.IndexByte(seg, '=')
		if eq <= 0 {
			continue
		}
		k := strings.TrimSpace(seg[:eq])
		v := strings.TrimSpace(seg[eq+1:])
		if _, exists := kv[k]; !exists {
			order = append(order, k)
		}
		kv[k] = v
	}
	for _, ck := range updates {
		if ck == nil || strings.TrimSpace(ck.Name) == "" {
			continue
		}
		k := strings.TrimSpace(ck.Name)
		if ck.MaxAge < 0 {
			// Deletion cookie: remove the key entirely instead of sending a
			// misleading empty value downstream.
			delete(kv, k)
			for i, existing := range order {
				if existing == k {
					order = append(order[:i], order[i+1:]...)
					break
				}
			}
			continue
		}
		if _, exists := kv[k]; !exists {
			order = append(order, k)
		}
		kv[k] = ck.Value
	}
	parts := make([]string, 0, len(order))
	for _, k := range order {
		parts = append(parts, k+"="+kv[k])
	}
	return strings.Join(parts, "; ")
}
