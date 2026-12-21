package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const currentExtractSchemaVersion = 2

// runExtractOnlyMigration idempotently exports legacy non-secret organizing configs for Sorter,
// purges organizing kv keys, migrates legacy task stages, and seals any plaintext Telegram BotToken.
func (s *Server) runExtractOnlyMigration(ctx context.Context) {
	var meta struct {
		Version    int    `json:"version"`
		ExportFile string `json:"export_file,omitempty"`
	}
	_, _ = s.store.GetJSON(ctx, "loom_schema_meta", &meta)
	if meta.Version >= currentExtractSchemaVersion {
		return
	}

	// 1. Collect legacy organizing configs (strictly stripping secrets) for one-time export.
	exportPayload := map[string]any{}
	legacyExportKeys := []string{
		"archiver_rules",
		"junk_sha1_blacklist",
		"folding_config",
		"schedules_config",
		"git_plan_config",
	}
	for _, k := range legacyExportKeys {
		var raw json.RawMessage
		if ok, err := s.store.GetJSON(ctx, k, &raw); err == nil && ok && len(raw) > 0 {
			if k == "git_plan_config" {
				var m map[string]any
				if json.Unmarshal(raw, &m) == nil {
					delete(m, "token")
					delete(m, "token_sealed")
					m["has_token"] = false
					exportPayload[k] = m
				}
			} else {
				exportPayload[k] = raw
			}
		}
	}

	exportPath := ""
	if len(exportPayload) > 0 {
		migDir := filepath.Join(s.cfg.DataDir, "migration")
		if err := os.MkdirAll(migDir, 0o755); err == nil {
			fname := fmt.Sprintf("legacy-organize-export-%s.json", time.Now().UTC().Format("20060102T150405Z"))
			full := filepath.Join(migDir, fname)
			doc := map[string]any{
				"schema":      "loom.legacy-export/v1",
				"exported_at": time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
				"data":        exportPayload,
			}
			if encoded, err := json.MarshalIndent(doc, "", "  "); err == nil {
				if os.WriteFile(full, encoded, 0o600) == nil {
					exportPath = fname
				}
			}
		}
	}

	// 2. Purge all legacy organizing kv keys.
	purgeKeys := []string{
		"archiver_rules",
		"junk_sha1_blacklist",
		"folding_config",
		"schedules_config",
		"git_plan_config",
		"workbench_last_snapshot",
		"workbench_undo_runs",
		"output_sha1_index",
		"ocr_config",
	}
	for _, k := range purgeKeys {
		_ = s.store.DeleteKey(ctx, k)
	}
	_ = s.store.DeleteKeysByPrefix(ctx, "plan_path_index_")

	// 3. Clean legacy fields in unpack_config, telegram_config (also sealing plaintext token), webhook_config.
	var unpackRaw map[string]any
	if ok, err := s.store.GetJSON(ctx, "unpack_config", &unpackRaw); err == nil && ok {
		delete(unpackRaw, "split_photo_set")
		delete(unpackRaw, "keep_original_archive")
		_ = s.store.SetJSON(ctx, "unpack_config", unpackRaw)
	}

	var tgRaw map[string]any
	if ok, err := s.store.GetJSON(ctx, "telegram_config", &tgRaw); err == nil && ok {
		delete(tgRaw, "notify_archive")
		if plain, _ := tgRaw["bot_token"].(string); strings.TrimSpace(plain) != "" {
			if sealed, err := s.store.SealString(strings.TrimSpace(plain)); err == nil {
				tgRaw["bot_token_sealed"] = sealed
				tgRaw["bot_token"] = ""
				tgRaw["has_token"] = true
			}
		}
		_ = s.store.SetJSON(ctx, "telegram_config", tgRaw)
	}

	var whRaw map[string]any
	if ok, err := s.store.GetJSON(ctx, "webhook_config", &whRaw); err == nil && ok {
		delete(whRaw, "notify_archive")
		_ = s.store.SetJSON(ctx, "webhook_config", whRaw)
	}

	// 4. Migrate tasks stage 'archived' -> 'done'.
	_, _ = s.store.MigrateArchivedTaskStages(ctx)

	meta.Version = currentExtractSchemaVersion
	if exportPath != "" {
		meta.ExportFile = exportPath
	}
	_ = s.store.SetJSON(ctx, "loom_schema_meta", meta)
	if exportPath != "" {
		s.store.AppendLog(ctx, "system", "info", fmt.Sprintf("数据库已完成解压专精迁移，旧配置已无密钥导出至 migration/%s", exportPath))
	}
}

func (s *Server) handleGetLegacyExport(w http.ResponseWriter, r *http.Request) {
	migDir := filepath.Join(s.cfg.DataDir, "migration")
	entries, err := os.ReadDir(migDir)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"available": false, "error": "无旧版迁移导出文件"})
		return
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "legacy-organize-export-") && strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		writeJSON(w, http.StatusNotFound, map[string]any{"available": false, "error": "无旧版迁移导出文件"})
		return
	}
	sort.Strings(names)
	latest := names[len(names)-1]
	if r.URL.Query().Get("download") == "1" {
		raw, err := os.ReadFile(filepath.Join(migDir, latest))
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": humanizeError(err)})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", latest))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"available": true, "file": latest})
}
