package api

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/zaiwuli/Loom/internal/p115"
)

// linkP115Ops is the subset of the 115 client exposed to Loom Sorter over the
// link API. Loom is the single owner of the 115 connection, governor budget
// and circuit state; Sorter must not talk to 115 directly (architecture
// scheme B, see P115架构方案.md).
type linkP115Ops interface {
	Files(ctx context.Context, cid string, offset int) (p115.FilePage, error)
	EnsureFolder(ctx context.Context, parentCID, name string) (string, error)
	BatchMove(ctx context.Context, sourceCID string, fids []string, targetCID string) error
	BatchRename(ctx context.Context, sourceCID string, renames map[string]string) error
	BatchDelete(ctx context.Context, sourceCID string, fids []string) error
}

func (s *Server) getLinkP115Ops() linkP115Ops {
	if s.linkP115Override != nil {
		return s.linkP115Override
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.client == nil {
		return nil
	}
	return s.client
}

func (s *Server) linkP115Connected() bool {
	if s.linkP115Override != nil {
		return true
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.client != nil
}

func parseLinkPriority(v string) (p115.Priority, bool) {
	switch strings.TrimSpace(strings.ToLower(v)) {
	case "", "task":
		return p115.P1ActiveTask, true
	case "interactive":
		return p115.P0Interactive, true
	case "background":
		return p115.P2Background, true
	}
	return 0, false
}

// linkP115Gate is the uniform auth wrapper for every /api/v1/link/p115/*
// route: the global middleware exempts the /api/v1/link/ prefix from Bearer
// auth, so these high-impact write operations must verify the pairing secret,
// the enabled flag, and (for writes) a JSON content type on every request.
func (s *Server) linkP115Gate(w http.ResponseWriter, r *http.Request, write bool) bool {
	cfg, _ := s.loadSorterLinkConfig(r.Context())
	if !cfg.Enabled {
		writeLinkP115Status(w, http.StatusForbidden, "LINK_DISABLED", false)
		return false
	}
	if !s.verifyIncomingSorterSecret(r) {
		writeLinkP115Status(w, http.StatusUnauthorized, "INVALID_LINK_SECRET", false)
		return false
	}
	if write {
		ct := strings.TrimSpace(r.Header.Get("Content-Type"))
		mt, _, err := mime.ParseMediaType(ct)
		if err != nil || !strings.EqualFold(mt, "application/json") {
			writeLinkP115Status(w, http.StatusUnsupportedMediaType, "INVALID_CONTENT_TYPE", false)
			return false
		}
	}
	return true
}

func writeLinkP115Status(w http.ResponseWriter, status int, code string, uncertain bool) {
	writeJSON(w, status, map[string]any{
		"ok": false,
		"error": map[string]any{
			"code":      code,
			"uncertain": uncertain,
			"message":   humanizeErrorText(code),
		},
	})
}

// writeLinkP115Error maps client/gateway errors onto the link error contract:
// 503 P115_NOT_CONNECTED, 429 circuit/budget/rate/cooldown/auth-challenge,
// 504 context timeout, 502 other 115 errors with the AdapterError fields
// preserved for the caller's rollback semantics. uncertainOnWrite is only
// honored for context failures that occur after the operation was invoked;
// pre-execution failures (gateway acquire, validation) are certainly false.
func writeLinkP115Error(w http.ResponseWriter, err error, uncertainOnWrite bool) {
	code := "P115_OP_FAILED"
	step, remote := "", ""
	unc := false
	status := http.StatusBadGateway
	var aErr *p115.AdapterError
	switch {
	case errors.Is(err, p115.ErrCooldownActive):
		// Gateway shed/slept before the request was issued: definitely not executed.
		code = "REMOTE_COOLDOWN"
		status = http.StatusTooManyRequests
	case errors.As(err, &aErr):
		code = aErr.Code
		step = aErr.Step
		remote = aErr.RemoteCode
		unc = aErr.Uncertain
		switch code {
		case "REMOTE_CIRCUIT_OPEN", "REQUEST_BUDGET_EXCEEDED", "REMOTE_RATE_LIMIT", "AUTH_OR_CHALLENGE_REQUIRED", "REMOTE_BUSY":
			status = http.StatusTooManyRequests
		}
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled):
		code = "REQUEST_TIMEOUT"
		status = http.StatusGatewayTimeout
		unc = uncertainOnWrite
	}
	writeJSON(w, status, map[string]any{
		"ok": false,
		"error": map[string]any{
			"code":        code,
			"step":        step,
			"remote_code": remote,
			"uncertain":   unc,
			"message":     humanizeError(err),
		},
	})
}

func decodeLinkP115Body(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512*1024)).Decode(dst); err != nil {
		writeLinkP115Status(w, http.StatusBadRequest, "INVALID_JSON", false)
		return false
	}
	return true
}

func (s *Server) handleLinkP115Files(w http.ResponseWriter, r *http.Request) {
	if !s.linkP115Gate(w, r, false) {
		return
	}
	prio, okPri := parseLinkPriority(r.URL.Query().Get("priority"))
	if !okPri {
		writeLinkP115Status(w, http.StatusBadRequest, "INVALID_PRIORITY", false)
		return
	}
	ops := s.getLinkP115Ops()
	if ops == nil {
		writeLinkP115Status(w, http.StatusServiceUnavailable, "P115_NOT_CONNECTED", false)
		return
	}
	ctx := p115.WithPriority(r.Context(), prio)
	cid := strings.TrimSpace(r.URL.Query().Get("cid"))
	if cid == "" {
		cid = "0"
	}
	offset := 0
	if rawOffset := strings.TrimSpace(r.URL.Query().Get("offset")); rawOffset != "" {
		v, err := strconv.Atoi(rawOffset)
		if err != nil || v < 0 {
			writeLinkP115Status(w, http.StatusBadRequest, "INVALID_OFFSET", false)
			return
		}
		offset = v
	}
	page, err := ops.Files(ctx, cid, offset)
	if err != nil {
		writeLinkP115Error(w, err, false)
		return
	}
	files := page.Files
	if files == nil {
		files = []p115.CloudFile{}
	}
	bcs := page.Breadcrumbs
	if bcs == nil {
		bcs = []p115.PathSegment{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"files":       files,
		"next_offset": page.NextOffset,
		"breadcrumbs": bcs,
	})
}

func (s *Server) handleLinkP115EnsureFolder(w http.ResponseWriter, r *http.Request) {
	if !s.linkP115Gate(w, r, true) {
		return
	}
	var req struct {
		ParentCID string `json:"parent_cid"`
		Name      string `json:"name"`
		Priority  string `json:"priority"`
	}
	if !decodeLinkP115Body(w, r, &req) {
		return
	}
	prio, okPri := parseLinkPriority(req.Priority)
	if !okPri {
		writeLinkP115Status(w, http.StatusBadRequest, "INVALID_PRIORITY", false)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeLinkP115Status(w, http.StatusBadRequest, "NAME_REQUIRED", false)
		return
	}
	ops := s.getLinkP115Ops()
	if ops == nil {
		writeLinkP115Status(w, http.StatusServiceUnavailable, "P115_NOT_CONNECTED", false)
		return
	}
	ctx := p115.WithPriority(r.Context(), prio)
	parentCID := strings.TrimSpace(req.ParentCID)
	if parentCID == "" {
		parentCID = "0"
	}
	cid, err := ops.EnsureFolder(ctx, parentCID, name)
	if err != nil {
		writeLinkP115Error(w, err, true)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cid": cid})
}

type linkP115FIDsRequest struct {
	SourceCID string   `json:"source_cid"`
	FIDs      []string `json:"fids"`
	TargetCID string   `json:"target_cid"`
	Priority  string   `json:"priority"`
}

func cleanLinkFIDs(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, f := range in {
		if f = strings.TrimSpace(f); f != "" && !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

func (s *Server) handleLinkP115Move(w http.ResponseWriter, r *http.Request) {
	if !s.linkP115Gate(w, r, true) {
		return
	}
	var req linkP115FIDsRequest
	if !decodeLinkP115Body(w, r, &req) {
		return
	}
	prio, okPri := parseLinkPriority(req.Priority)
	if !okPri {
		writeLinkP115Status(w, http.StatusBadRequest, "INVALID_PRIORITY", false)
		return
	}
	fids := cleanLinkFIDs(req.FIDs)
	if len(fids) == 0 || len(fids) > 1000 || strings.TrimSpace(req.TargetCID) == "" {
		writeLinkP115Status(w, http.StatusBadRequest, "INVALID_MOVE_REQUEST", false)
		return
	}
	ops := s.getLinkP115Ops()
	if ops == nil {
		writeLinkP115Status(w, http.StatusServiceUnavailable, "P115_NOT_CONNECTED", false)
		return
	}
	ctx := p115.WithPriority(r.Context(), prio)
	if err := ops.BatchMove(ctx, strings.TrimSpace(req.SourceCID), fids, strings.TrimSpace(req.TargetCID)); err != nil {
		writeLinkP115Error(w, err, true)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLinkP115Rename(w http.ResponseWriter, r *http.Request) {
	if !s.linkP115Gate(w, r, true) {
		return
	}
	var req struct {
		SourceCID string            `json:"source_cid"`
		Renames   map[string]string `json:"renames"`
		Priority  string            `json:"priority"`
	}
	if !decodeLinkP115Body(w, r, &req) {
		return
	}
	prio, okPri := parseLinkPriority(req.Priority)
	if !okPri {
		writeLinkP115Status(w, http.StatusBadRequest, "INVALID_PRIORITY", false)
		return
	}
	// Reject the whole request on any invalid or colliding entry rather
	// than silently dropping/overwriting items (map iteration order would
	// otherwise decide collisions nondeterministically).
	renames := make(map[string]string, len(req.Renames))
	for fid, name := range req.Renames {
		fid = strings.TrimSpace(fid)
		name = strings.TrimSpace(name)
		if fid == "" || name == "" {
			writeLinkP115Status(w, http.StatusBadRequest, "INVALID_RENAME_REQUEST", false)
			return
		}
		if _, dup := renames[fid]; dup {
			writeLinkP115Status(w, http.StatusBadRequest, "INVALID_RENAME_REQUEST", false)
			return
		}
		renames[fid] = name
	}
	if len(renames) == 0 || len(renames) > 1000 {
		writeLinkP115Status(w, http.StatusBadRequest, "INVALID_RENAME_REQUEST", false)
		return
	}
	ops := s.getLinkP115Ops()
	if ops == nil {
		writeLinkP115Status(w, http.StatusServiceUnavailable, "P115_NOT_CONNECTED", false)
		return
	}
	ctx := p115.WithPriority(r.Context(), prio)
	if err := ops.BatchRename(ctx, strings.TrimSpace(req.SourceCID), renames); err != nil {
		writeLinkP115Error(w, err, true)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLinkP115Delete(w http.ResponseWriter, r *http.Request) {
	if !s.linkP115Gate(w, r, true) {
		return
	}
	var req linkP115FIDsRequest
	if !decodeLinkP115Body(w, r, &req) {
		return
	}
	prio, okPri := parseLinkPriority(req.Priority)
	if !okPri {
		writeLinkP115Status(w, http.StatusBadRequest, "INVALID_PRIORITY", false)
		return
	}
	fids := cleanLinkFIDs(req.FIDs)
	if len(fids) == 0 || len(fids) > 1000 {
		writeLinkP115Status(w, http.StatusBadRequest, "INVALID_DELETE_REQUEST", false)
		return
	}
	ops := s.getLinkP115Ops()
	if ops == nil {
		writeLinkP115Status(w, http.StatusServiceUnavailable, "P115_NOT_CONNECTED", false)
		return
	}
	ctx := p115.WithPriority(r.Context(), prio)
	if err := ops.BatchDelete(ctx, strings.TrimSpace(req.SourceCID), fids); err != nil {
		writeLinkP115Error(w, err, true)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleLinkP115Status exposes connection + governor state for Sorter's
// health/overview and executor circuit checks (flat superset shape).
func (s *Server) handleLinkP115Status(w http.ResponseWriter, r *http.Request) {
	if !s.linkP115Gate(w, r, false) {
		return
	}
	connected := s.linkP115Connected()
	circuit := "closed"
	circuitOpen := false
	var reopenAt *string
	if s.gov != nil {
		st := s.gov.Status(time.Now())
		circuitOpen = st.CircuitOpen
		if circuitOpen {
			circuit = "open"
			t := st.ReopenAt.UTC().Format(time.RFC3339)
			reopenAt = &t
			writeJSON(w, http.StatusOK, map[string]any{
				"ok": true, "connected": connected, "circuit_open": circuitOpen,
				"circuit": circuit, "circuit_code": st.CircuitCode, "reopen_at": reopenAt,
				"hour_used": st.HourUsed, "hour_limit": st.HourLimit,
				"day_used": st.DayUsed, "day_limit": st.DayLimit,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "connected": connected, "circuit_open": false,
			"circuit": circuit, "circuit_code": st.CircuitCode, "reopen_at": reopenAt,
			"hour_used": st.HourUsed, "hour_limit": st.HourLimit,
			"day_used": st.DayUsed, "day_limit": st.DayLimit,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "connected": connected, "circuit_open": false,
		"circuit": circuit, "circuit_code": "", "reopen_at": reopenAt,
		"hour_used": 0, "hour_limit": 0, "day_used": 0, "day_limit": 0,
	})
}
