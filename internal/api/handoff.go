package api

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/extract"
)

const (
	handoffSchemaV1         = "loom.handoff/v1"
	handoffDefaultRetainDay = 30
)

var (
	handoffSyncFile = func(f *os.File) error { return f.Sync() }
	handoffSyncDir  = func(dir string) error {
		if runtime.GOOS == "windows" {
			return nil
		}
		dirFile, err := os.Open(dir)
		if err != nil {
			return fmt.Errorf("open handoff directory for sync: %w", err)
		}
		syncErr := dirFile.Sync()
		closeErr := dirFile.Close()
		if syncErr != nil {
			return fmt.Errorf("sync handoff directory: %w", syncErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close handoff directory: %w", closeErr)
		}
		return nil
	}
)

type HandoffConfig struct {
	Enabled       bool `json:"enabled"`
	RetentionDays int  `json:"retention_days"`
}

type HandoffSource struct {
	Name       string `json:"name"`
	Volumes    int    `json:"volumes"`
	TotalBytes int64  `json:"total_bytes"`
	Route      string `json:"route"`
}

type HandoffOutput struct {
	Ref         string  `json:"ref"`
	CID         *string `json:"cid"`
	DateDir     string  `json:"date_dir,omitempty"`
	RootDirName string  `json:"root_dir_name,omitempty"`
	Encoding    string  `json:"encoding,omitempty"`
}

type HandoffSummary struct {
	FileCount      int   `json:"file_count"`
	DirCount       int   `json:"dir_count"`
	TotalBytes     int64 `json:"total_bytes"`
	NestedArchives int   `json:"nested_archives"`
}

type HandoffRenamedEntry struct {
	FromHash string `json:"from_hash"`
	To       string `json:"to"`
}

type HandoffManifest struct {
	Schema         string                `json:"schema"`
	ManifestID     string                `json:"manifest_id"`
	Supersedes     *string               `json:"supersedes"`
	CreatedAt      string                `json:"created_at"`
	LoomVersion    string                `json:"loom_version"`
	TaskID         string                `json:"task_id"`
	Trigger        string                `json:"trigger"`
	Backend        string                `json:"backend"` // local | p115
	Source         HandoffSource         `json:"source"`
	Output         HandoffOutput         `json:"output"`
	Summary        HandoffSummary        `json:"summary"`
	Renamed        []HandoffRenamedEntry `json:"renamed"`
	OriginalAction string                `json:"original_action"`
	Status         string                `json:"status"` // ready
}

const ulidAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// newULID generates a lexicographically sortable 26-char Crockford Base32 ULID without external deps.
func newULID(now time.Time) string {
	ms := uint64(now.UTC().UnixMilli())
	var out [26]byte
	for i := 9; i >= 0; i-- {
		out[i] = ulidAlphabet[ms&31]
		ms >>= 5
	}
	var rnd [10]byte
	_, _ = rand.Read(rnd[:])
	// 80 bits -> 16 base32 chars
	out[10] = ulidAlphabet[(rnd[0]&0xF8)>>3]
	out[11] = ulidAlphabet[((rnd[0]&0x07)<<2)|((rnd[1]&0xC0)>>6)]
	out[12] = ulidAlphabet[(rnd[1]&0x3E)>>1]
	out[13] = ulidAlphabet[((rnd[1]&0x01)<<4)|((rnd[2]&0xF0)>>4)]
	out[14] = ulidAlphabet[((rnd[2]&0x0F)<<1)|((rnd[3]&0x80)>>7)]
	out[15] = ulidAlphabet[(rnd[3]&0x7C)>>2]
	out[16] = ulidAlphabet[((rnd[3]&0x03)<<3)|((rnd[4]&0xE0)>>5)]
	out[17] = ulidAlphabet[rnd[4]&0x1F]
	out[18] = ulidAlphabet[(rnd[5]&0xF8)>>3]
	out[19] = ulidAlphabet[((rnd[5]&0x07)<<2)|((rnd[6]&0xC0)>>6)]
	out[20] = ulidAlphabet[(rnd[6]&0x3E)>>1]
	out[21] = ulidAlphabet[((rnd[6]&0x01)<<4)|((rnd[7]&0xF0)>>4)]
	out[22] = ulidAlphabet[((rnd[7]&0x0F)<<1)|((rnd[8]&0x80)>>7)]
	out[23] = ulidAlphabet[(rnd[8]&0x7C)>>2]
	out[24] = ulidAlphabet[((rnd[8]&0x03)<<3)|((rnd[9]&0xE0)>>5)]
	out[25] = ulidAlphabet[rnd[9]&0x1F]
	return string(out[:])
}

func (s *Server) loadHandoffConfig(ctx context.Context) HandoffConfig {
	cfg := HandoffConfig{Enabled: true, RetentionDays: handoffDefaultRetainDay}
	_, _ = s.store.GetJSON(ctx, "handoff_config", &cfg)
	if cfg.RetentionDays < 7 {
		cfg.RetentionDays = handoffDefaultRetainDay
	}
	if cfg.RetentionDays > 90 {
		cfg.RetentionDays = 90
	}
	return cfg
}

func (s *Server) handoffDir(ctx context.Context) string {
	cfg := s.loadLocalPathsConfig(ctx)
	if cfg.WorkDir != "" {
		st := inspectMountPath("work", "暂存盘", cfg.WorkDir, 1)
		if st.Exists && st.IsDir && st.Writable {
			return filepath.Join(cfg.WorkDir, ".loom-handoff")
		}
	}
	base := strings.TrimSpace(s.cfg.DataDir)
	if base == "" {
		base = "/data"
	}
	return filepath.Join(base, "handoff")
}

// toAliasLocalRef converts an internal filesystem path into a root-aliased relative path
// (e.g. "media:/解压输出/2026-12-09/demo") so host absolute paths never leak into manifests or APIs.
func (s *Server) toAliasLocalRef(ctx context.Context, absPath string) string {
	clean := filepath.Clean(absPath)
	realPath, err := filepath.EvalSymlinks(clean)
	if err != nil {
		realPath = clean
	}
	for _, rt := range s.allowedLocalRoots(ctx) {
		rootReal, rErr := filepath.EvalSymlinks(rt.Path)
		if rErr != nil {
			rootReal = filepath.Clean(rt.Path)
		}
		if isWithinRealRoot(realPath, rootReal) {
			rel, err := filepath.Rel(rootReal, realPath)
			if err == nil {
				rel = filepath.ToSlash(rel)
				if rel == "." {
					return rt.Key + ":/"
				}
				return rt.Key + ":/" + strings.TrimPrefix(rel, "/")
			}
		}
	}
	// Path is outside every configured root: emit an explicit unsupported ref
	// instead of a plausible-looking media:/ path that silently resolves to a
	// wrong location on the sorter side.
	return "unsupported:/" + filepath.Base(clean)
}

func (s *Server) writeHandoffManifest(ctx context.Context, m HandoffManifest) (HandoffManifest, error) {
	hCfg := s.loadHandoffConfig(ctx)
	if !hCfg.Enabled {
		return HandoffManifest{}, nil
	}
	now := time.Now().UTC()
	m.Schema = handoffSchemaV1
	if m.ManifestID == "" {
		m.ManifestID = newULID(now)
	}
	if m.CreatedAt == "" {
		m.CreatedAt = now.Format("2006-01-02T15:04:05.000Z")
	}
	if m.LoomVersion == "" {
		m.LoomVersion = s.cfg.Version
	}
	if m.Renamed == nil {
		m.Renamed = []HandoffRenamedEntry{}
	}
	m.Status = "ready"

	dir := s.handoffDir(ctx)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return HandoffManifest{}, err
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return HandoffManifest{}, err
	}
	tmpPath := filepath.Join(dir, "."+m.ManifestID+".tmp")
	finalPath := filepath.Join(dir, m.ManifestID+".json")
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return HandoffManifest{}, err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return HandoffManifest{}, err
	}
	if err := handoffSyncFile(f); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return HandoffManifest{}, fmt.Errorf("sync handoff manifest: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return HandoffManifest{}, err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return HandoffManifest{}, err
	}
	if err := handoffSyncDir(dir); err != nil {
		return HandoffManifest{}, err
	}

	s.pruneExpiredHandoffManifests(dir, hCfg.RetentionDays)
	s.bus.Publish(events.Event{
		Type:    "handoff.ready",
		Topic:   "handoff",
		Message: fmt.Sprintf("解压产出已就绪并生成交接清单 %s（%s）", m.ManifestID, m.Output.Ref),
		Data:    map[string]any{"manifest_id": m.ManifestID, "backend": m.Backend, "output_ref": m.Output.Ref},
	})
	return m, nil
}

func (s *Server) pruneExpiredHandoffManifests(dir string, retainDays int) {
	if retainDays <= 0 {
		retainDays = handoffDefaultRetainDay
	}
	cutoff := time.Now().AddDate(0, 0, -retainDays)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

func (s *Server) emitLocalHandoffManifest(ctx context.Context, taskID int64, trigger, srcName string, volumes int, srcBytes int64, route, dateDir string, res extract.Result, origAction string) string {
	dirSet := map[string]bool{}
	nestedArchives := 0
	for _, ef := range res.Files {
		d := filepath.ToSlash(filepath.Dir(filepath.FromSlash(ef.Path)))
		if d != "." && d != "" {
			dirSet[d] = true
		}
		if extract.IsArchiveExt(ef.Path) {
			nestedArchives++
		}
	}
	renamed := make([]HandoffRenamedEntry, 0, len(res.NameMapping))
	for oldRel, newRel := range res.NameMapping {
		hashPart := ""
		if idx := strings.LastIndex(newRel, "~"); idx >= 0 {
			rest := newRel[idx+1:]
			if dot := strings.Index(rest, "."); dot > 0 {
				hashPart = rest[:dot]
			} else {
				hashPart = rest
			}
		}
		if hashPart == "" {
			hashPart = oldRel
		}
		renamed = append(renamed, HandoffRenamedEntry{FromHash: hashPart, To: newRel})
	}
	sort.Slice(renamed, func(i, j int) bool { return renamed[i].To < renamed[j].To })

	outputRef := s.toAliasLocalRef(ctx, res.OutputPath)
	if strings.HasPrefix(outputRef, "unsupported:/") {
		s.store.AppendLog(ctx, "handoff", "warn", "本地解压输出不在已配置的媒体/工作根目录下，交接清单引用可能无法被整理工具解析："+res.OutputPath)
	}

	m, err := s.writeHandoffManifest(ctx, HandoffManifest{
		TaskID:  strconv.FormatInt(taskID, 10),
		Trigger: trigger,
		Backend: "local",
		Source: HandoffSource{
			Name:       srcName,
			Volumes:    max(volumes, 1),
			TotalBytes: srcBytes,
			Route:      route,
		},
		Output: HandoffOutput{
			Ref:         outputRef,
			CID:         nil,
			DateDir:     dateDir,
			RootDirName: filepath.Base(res.OutputPath),
			Encoding:    "utf-8",
		},
		Summary: HandoffSummary{
			FileCount:      len(res.Files),
			DirCount:       len(dirSet),
			TotalBytes:     res.TotalBytes,
			NestedArchives: nestedArchives,
		},
		Renamed:        renamed,
		OriginalAction: origAction,
	})
	if err != nil {
		s.store.AppendLog(ctx, "handoff", "warn", "写入本地解压交接清单失败："+err.Error())
		return ""
	}
	return m.ManifestID
}

func (s *Server) emitCloudHandoffManifest(ctx context.Context, taskID int64, trigger, title, targetCID, dateDir, origAction string) string {
	cidCopy := strings.TrimSpace(targetCID)
	var cidPtr *string
	if cidCopy != "" {
		cidPtr = &cidCopy
	}
	rootDirName := safeArchiveFolderName(strings.TrimPrefix(title, "云端解压："))
	ref := "p115:/cid/" + cidCopy
	if dateDir != "" {
		ref = "p115:/" + dateDir + "/" + rootDirName
	}
	m, err := s.writeHandoffManifest(ctx, HandoffManifest{
		TaskID:  strconv.FormatInt(taskID, 10),
		Trigger: trigger,
		Backend: "p115",
		Source: HandoffSource{
			Name:    strings.TrimPrefix(title, "云端解压："),
			Volumes: 1,
			Route:   string(extract.RouteCloud115),
		},
		Output: HandoffOutput{
			Ref:         ref,
			CID:         cidPtr,
			DateDir:     dateDir,
			RootDirName: rootDirName,
			Encoding:    "utf-8",
		},
		OriginalAction: origAction,
	})
	if err != nil {
		s.store.AppendLog(ctx, "handoff", "warn", "写入云端解压交接清单失败："+err.Error())
		return ""
	}
	return m.ManifestID
}

func (s *Server) readHandoffManifests(ctx context.Context, after string, limit int) ([]HandoffManifest, *string, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	dir := s.handoffDir(ctx)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []HandoffManifest{}, nil, nil
		}
		return nil, nil, err
	}
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		if after != "" && id <= after {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)

	items := make([]HandoffManifest, 0, min(len(ids), limit))
	var next *string
	for _, id := range ids {
		if len(items) >= limit {
			last := items[len(items)-1].ManifestID
			next = &last
			break
		}
		raw, err := os.ReadFile(filepath.Join(dir, id+".json"))
		if err != nil {
			continue
		}
		var m HandoffManifest
		if json.Unmarshal(raw, &m) == nil && m.ManifestID != "" {
			items = append(items, m)
		}
	}
	return items, next, nil
}

func (s *Server) handleListHandoffManifests(w http.ResponseWriter, r *http.Request) {
	after := strings.TrimSpace(r.URL.Query().Get("after"))
	limit, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
	items, next, err := s.readHandoffManifests(r.Context(), after, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"schema": handoffSchemaV1,
		"items":  items,
		"next":   next,
	})
}

func (s *Server) handleGetHandoffManifest(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" || strings.ContainsAny(id, `/\.`) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid manifest_id"})
		return
	}
	raw, err := os.ReadFile(filepath.Join(s.handoffDir(r.Context()), id+".json"))
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "manifest not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	var m HandoffManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "corrupt manifest"})
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (s *Server) handleHandoffStatus(w http.ResponseWriter, r *http.Request) {
	st := s.gov.Status(time.Now())
	circuit := "closed"
	var reopenAt any = nil
	if st.CircuitOpen {
		circuit = "open"
		reopenAt = st.ReopenAt.UTC().Format("2006-01-02T15:04:05.000Z")
	}
	activeOfflineCIDs := make([]string, 0)
	seen := map[string]bool{}
	if activeTasks, err := s.store.ListActiveOfflineTasks(r.Context()); err == nil {
		for _, t := range activeTasks {
			if t.Stage == "offline_poll" {
				if cid := strings.TrimSpace(t.TargetCID); cid != "" && cid != "0" && !seen[cid] {
					seen[cid] = true
					activeOfflineCIDs = append(activeOfflineCIDs, cid)
				}
			}
		}
	}
	activeExt, queuedExt := s.store.CountActiveExtractTasks(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"schema": handoffSchemaV1,
		"p115": map[string]any{
			"circuit":             circuit,
			"reopen_at":           reopenAt,
			"active_offline_cids": activeOfflineCIDs,
			"budget": map[string]any{
				"hour_used":  st.HourUsed,
				"hour_limit": st.HourLimit,
				"day_used":   st.DayUsed,
				"day_limit":  st.DayLimit,
			},
		},
		"extract": map[string]any{
			"active": activeExt,
			"queued": queuedExt,
		},
	})
}

func (s *Server) handleGetHandoffConfig(w http.ResponseWriter, r *http.Request) {
	cfg := s.loadHandoffConfig(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"config":      cfg,
		"handoff_dir": s.toAliasLocalRef(r.Context(), s.handoffDir(r.Context())),
	})
}

func (s *Server) handlePutHandoffConfig(w http.ResponseWriter, r *http.Request) {
	var req HandoffConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	if req.RetentionDays < 7 {
		req.RetentionDays = 7
	}
	if req.RetentionDays > 90 {
		req.RetentionDays = 90
	}
	if err := s.store.SetJSON(r.Context(), "handoff_config", req); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.store.AppendLog(r.Context(), "handoff", "info", fmt.Sprintf("已保存交接配置（启用=%v，保留 %d 天）", req.Enabled, req.RetentionDays))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": req})
}
