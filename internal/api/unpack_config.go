package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/zaiwuli/Loom/internal/events"
)

type UnpackConfig struct {
	AutoExtractOffline   *bool    `json:"auto_extract_offline"`
	OutputDateDir        *bool    `json:"output_date_dir"`
	SquashRoot           *bool    `json:"squash_root"`
	OriginalAction       string   `json:"original_action"` // archive | keep | delete
	ExtractOutputCID     string   `json:"extract_output_cid"`
	ExtractOutputName    string   `json:"extract_output_name,omitempty"`
	OriginalArchiveCID   string   `json:"original_archive_cid,omitempty"`
	ClearOriginalArchive bool     `json:"clear_original_archive,omitempty"`
	Passwords            []string `json:"passwords"`
	PasswordsSealed      string   `json:"passwords_sealed,omitempty"`
	HasPasswords         bool     `json:"has_passwords"`
	PasswordCount        int      `json:"password_count"`
	ClearPasswords       bool     `json:"clear_passwords,omitempty"`
}

func boolPtr(v bool) *bool { return &v }

func (s *Server) loadUnpackConfig(ctx context.Context) UnpackConfig {
	cfg := UnpackConfig{
		AutoExtractOffline: boolPtr(true),
		OutputDateDir:      boolPtr(true),
		SquashRoot:         boolPtr(true),
		OriginalAction:     "archive",
		Passwords:          []string{},
	}
	_, _ = s.store.GetJSON(ctx, "unpack_config", &cfg)
	if cfg.AutoExtractOffline == nil {
		cfg.AutoExtractOffline = boolPtr(true)
	}
	if cfg.OutputDateDir == nil {
		cfg.OutputDateDir = boolPtr(true)
	}
	if cfg.SquashRoot == nil {
		cfg.SquashRoot = boolPtr(true)
	}
	switch cfg.OriginalAction {
	case "archive", "keep", "delete":
	default:
		cfg.OriginalAction = "archive"
	}
	if cfg.PasswordsSealed != "" {
		if raw, err := s.store.OpenString(cfg.PasswordsSealed); err == nil {
			var list []string
			if json.Unmarshal([]byte(raw), &list) == nil {
				cfg.Passwords = list
			}
		}
	}
	cfg.PasswordsSealed = ""
	if cfg.Passwords == nil {
		cfg.Passwords = []string{}
	}
	cfg.PasswordCount = len(cfg.Passwords)
	cfg.HasPasswords = cfg.PasswordCount > 0
	return cfg
}

func (s *Server) saveUnpackConfig(ctx context.Context, req UnpackConfig) error {
	existing := s.loadUnpackConfig(ctx)
	var pwdsIn []string
	switch {
	case req.ClearPasswords:
		pwdsIn = []string{}
	case req.Passwords != nil:
		pwdsIn = req.Passwords
	default:
		pwdsIn = existing.Passwords
	}
	cleaned := make([]string, 0, len(pwdsIn))
	seen := make(map[string]bool, len(pwdsIn))
	for _, p := range pwdsIn {
		p = strings.TrimSpace(p)
		if p != "" && !seen[p] {
			seen[p] = true
			cleaned = append(cleaned, p)
		}
	}
	rawPwds, _ := json.Marshal(cleaned)
	sealedPwds, sealErr := s.store.SealString(string(rawPwds))
	if sealErr != nil {
		return sealErr
	}
	origArchCID := strings.TrimSpace(req.OriginalArchiveCID)
	if origArchCID == "" && !req.ClearOriginalArchive {
		origArchCID = existing.OriginalArchiveCID
	}
	if req.AutoExtractOffline == nil {
		req.AutoExtractOffline = existing.AutoExtractOffline
	}
	if req.AutoExtractOffline == nil {
		req.AutoExtractOffline = boolPtr(true)
	}
	if req.OutputDateDir == nil {
		req.OutputDateDir = existing.OutputDateDir
	}
	if req.OutputDateDir == nil {
		req.OutputDateDir = boolPtr(true)
	}
	if req.SquashRoot == nil {
		req.SquashRoot = existing.SquashRoot
	}
	if req.SquashRoot == nil {
		req.SquashRoot = boolPtr(true)
	}
	switch req.OriginalAction {
	case "archive", "keep", "delete":
	default:
		req.OriginalAction = "archive"
	}

	persisted := struct {
		AutoExtractOffline *bool  `json:"auto_extract_offline"`
		OutputDateDir      *bool  `json:"output_date_dir"`
		SquashRoot         *bool  `json:"squash_root"`
		OriginalAction     string `json:"original_action"`
		ExtractOutputCID   string `json:"extract_output_cid"`
		ExtractOutputName  string `json:"extract_output_name,omitempty"`
		OriginalArchiveCID string `json:"original_archive_cid,omitempty"`
		PasswordsSealed    string `json:"passwords_sealed,omitempty"`
		HasPasswords       bool   `json:"has_passwords"`
		PasswordCount      int    `json:"password_count"`
	}{
		AutoExtractOffline: req.AutoExtractOffline,
		OutputDateDir:      req.OutputDateDir,
		SquashRoot:         req.SquashRoot,
		OriginalAction:     req.OriginalAction,
		ExtractOutputCID:   strings.TrimSpace(req.ExtractOutputCID),
		ExtractOutputName:  strings.TrimSpace(req.ExtractOutputName),
		OriginalArchiveCID: origArchCID,
		PasswordsSealed:    sealedPwds,
		HasPasswords:       len(cleaned) > 0,
		PasswordCount:      len(cleaned),
	}
	return s.store.SetJSON(ctx, "unpack_config", persisted)
}

func formatUnpackForAPI(cfg UnpackConfig) UnpackConfig {
	if cfg.Passwords == nil {
		cfg.Passwords = []string{}
	}
	cfg.PasswordsSealed = ""
	cfg.ClearPasswords = false
	cfg.PasswordCount = len(cfg.Passwords)
	cfg.HasPasswords = cfg.PasswordCount > 0
	return cfg
}

func (s *Server) handleGetUnpack(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, formatUnpackForAPI(s.loadUnpackConfig(r.Context())))
}

func (s *Server) handlePutUnpack(w http.ResponseWriter, r *http.Request) {
	var req UnpackConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求数据格式不正确"})
		return
	}
	if err := s.saveUnpackConfig(r.Context(), req); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": humanizeError(err)})
		return
	}
	saved := formatUnpackForAPI(s.loadUnpackConfig(r.Context()))
	s.store.AppendLog(r.Context(), "extract", "info", "已保存解压策略与密码本配置")
	s.bus.Publish(events.Event{Type: "unpack_updated", Topic: "extract", Message: "已保存解压策略与密码本配置"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "unpack": saved})
}
