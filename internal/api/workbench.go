package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/zaiwuli/Loom/internal/archive"
	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/extract"
	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/storage"
)

const maxFolderPeeks = 30

type UnpackConfig struct {
	SplitPhotoSet       bool     `json:"split_photo_set"`
	KeepOriginalArchive bool     `json:"keep_original_archive"`
	Passwords           []string `json:"passwords"`
	PasswordsSealed     string   `json:"passwords_sealed,omitempty"`
}

type WorkbenchPlanItem struct {
	FID          string             `json:"fid"`
	CID          string             `json:"cid"`
	SourceCID    string             `json:"source_cid"`
	IsDir        bool               `json:"is_dir"`
	OriginalName string             `json:"original_name"`
	ProposedName string             `json:"proposed_name"`
	Size         int64              `json:"size"`
	Pickcode     string             `json:"pickcode,omitempty"`
	BundleKind   archive.BundleKind `json:"bundle_kind"`
	Atomic       bool               `json:"atomic"`
	Category     string             `json:"category"`
	TargetSubdir string             `json:"target_subdir"`
	Reason       string             `json:"reason"`
	ExtractRoute extract.RouteKind  `json:"extract_route,omitempty"`
	Selected     bool               `json:"selected"`
}

func (s *Server) loadUnpackConfig(ctx context.Context) UnpackConfig {
	cfg := UnpackConfig{KeepOriginalArchive: true, Passwords: []string{}}
	_, _ = s.store.GetJSON(ctx, "unpack_config", &cfg)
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
	return cfg
}

func (s *Server) handleGetUnpack(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.loadUnpackConfig(r.Context()))
}

func (s *Server) handlePutUnpack(w http.ResponseWriter, r *http.Request) {
	var req UnpackConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	cleaned := make([]string, 0, len(req.Passwords))
	seen := make(map[string]bool, len(req.Passwords))
	for _, p := range req.Passwords {
		p = strings.TrimSpace(p)
		if p != "" && !seen[p] {
			seen[p] = true
			cleaned = append(cleaned, p)
		}
	}
	req.Passwords = cleaned
	rawPwds, _ := json.Marshal(cleaned)
	sealedPwds, sealErr := s.store.SealString(string(rawPwds))
	if sealErr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": sealErr.Error()})
		return
	}
	persisted := UnpackConfig{
		SplitPhotoSet:       req.SplitPhotoSet,
		KeepOriginalArchive: req.KeepOriginalArchive,
		PasswordsSealed:     sealedPwds,
	}
	if err := s.store.SetJSON(r.Context(), "unpack_config", persisted); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.store.AppendLog(r.Context(), "extract", "info", "已保存解压策略与密码本配置")
	s.bus.Publish(events.Event{Type: "unpack_updated", Topic: "extract", Message: "已保存解压策略与密码本配置"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "unpack": req})
}

func matchCategory(name string, cfg archive.RuleConfig) (string, string) {
	lower := strings.ToLower(name)
	for _, cat := range cfg.Categories {
		if !cat.Enabled || cat.Mode == "fallback" || cat.Mode == "junk" {
			continue
		}
		for _, kw := range cat.Keywords {
			kw = strings.TrimSpace(strings.ToLower(kw))
			if kw != "" && strings.Contains(lower, kw) {
				return cat.Name, strings.Trim(cat.TargetPath, "/")
			}
		}
		ext := strings.ToLower(filepath.Ext(name))
		for _, e := range cat.Extensions {
			if ext != "" && strings.EqualFold(strings.TrimSpace(e), ext) {
				return cat.Name, strings.Trim(cat.TargetPath, "/")
			}
		}
	}
	return "默认归档", ""
}

func (s *Server) handleWorkbenchScan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CID string `json:"cid"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}

	s.mu.RLock()
	client := s.client
	rootCID := s.p115.CloudRootCID
	s.mu.RUnlock()
	if client == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置 115 Cookie"})
		return
	}

	scanCID := strings.TrimSpace(req.CID)
	if scanCID == "" {
		scanCID = strings.TrimSpace(rootCID)
	}
	if scanCID == "" {
		scanCID = "0"
	}

	rulesCfg, err := s.store.LoadRules(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	unpackCfg := s.loadUnpackConfig(r.Context())

	var files []p115.CloudFile
	offset := 0
	for pageNum := 0; pageNum < 5; pageNum++ {
		if r.Context().Err() != nil {
			return
		}
		if err := s.gateway.Acquire(r.Context(), p115.P0Interactive); err != nil {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
			return
		}
		page, err := client.Files(r.Context(), scanCID, offset)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		files = append(files, page.Files...)
		if page.NextOffset == nil || *page.NextOffset <= offset {
			break
		}
		offset = *page.NextOffset
	}

	items := make([]WorkbenchPlanItem, 0, len(files))
	peeks := 0
	for _, f := range files {
		if r.Context().Err() != nil {
			return
		}
		cleanName := archive.CleanNameWithOptions(f.Name, f.IsDir, "", rulesCfg.StripPrefixes, rulesCfg.CleanOptions)
		if cleanName == "" {
			cleanName = f.Name
		}
		cleanName = archive.SafeTruncateFilename(cleanName, archive.DefaultMaxFilenameBytes)
		catName, targetSub := matchCategory(f.Name, rulesCfg)

		// Note: p115.Client.Files returns f.FID as the item's own ID (including folder CID) and f.CID as parent CID.
		item := WorkbenchPlanItem{
			FID:          f.FID,
			CID:          f.FID,
			SourceCID:    scanCID,
			IsDir:        f.IsDir,
			OriginalName: f.Name,
			ProposedName: cleanName,
			Size:         f.Size,
			Pickcode:     f.Pickcode,
			Category:     catName,
			TargetSubdir: targetSub,
			Selected:     true,
		}

		if f.IsDir && f.FID != "" {
			if peeks >= maxFolderPeeks {
				item.BundleKind = archive.BundleMixed
				item.Atomic = true
				item.Reason = "子目录数量超过单次探测上限（30），已保守按整目录保留"
			} else {
				peeks++
				var subEntries []archive.BundleEntry
				if err := s.gateway.Acquire(r.Context(), p115.P0Interactive); err == nil {
					if subPage, err := client.Files(r.Context(), f.FID, 0); err == nil {
						for _, sf := range subPage.Files {
							subEntries = append(subEntries, archive.BundleEntry{
								RelPath: sf.Name,
								Size:    sf.Size,
								IsDir:   sf.IsDir,
							})
						}
					}
				}
				plan := archive.ClassifyBundle(subEntries, archive.ClassifyOptions{SplitPhotoSet: unpackCfg.SplitPhotoSet})
				item.BundleKind = plan.Kind
				item.Atomic = plan.Atomic
				item.Reason = plan.Reason
			}
		} else {
			plan := archive.ClassifyBundle([]archive.BundleEntry{{RelPath: f.Name, Size: f.Size, IsDir: false}}, archive.ClassifyOptions{SplitPhotoSet: unpackCfg.SplitPhotoSet})
			item.BundleKind = plan.Kind
			item.Atomic = plan.Atomic
			item.Reason = plan.Reason
			if plan.Kind == archive.BundleArchive {
				dec := extract.DecideRoute(extract.RouteInput{
					Filename:           f.Name,
					SizeBytes:          f.Size,
					PasswordCandidates: len(unpackCfg.Passwords),
				})
				item.ExtractRoute = dec.Route
				item.Reason = dec.Reason
			}
		}

		items = append(items, item)
	}

	s.store.AppendLog(r.Context(), "workbench", "info", fmt.Sprintf("扫描目录 CID %s 完成，共 %d 项待预览", scanCID, len(items)))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"source_cid": scanCID,
		"items":      items,
	})
}

func (s *Server) handleWorkbenchExecute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SourceCID string              `json:"source_cid"`
		OutputCID string              `json:"output_cid"`
		Items     []WorkbenchPlanItem `json:"items"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}

	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置 115 Cookie"})
		return
	}

	if !s.workbenchExecMu.TryLock() {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "当前已有归档任务在执行中，请等待完成后再提交"})
		return
	}
	defer s.workbenchExecMu.Unlock()

	rulesCfg, _ := s.store.LoadRules(r.Context())
	outputRoot := strings.TrimSpace(req.OutputCID)
	if outputRoot == "" {
		outputRoot = strings.TrimSpace(rulesCfg.DefaultOutputRootCID)
	}

	succeeded := 0
	failed := 0
	var errs []string
	folderCache := make(map[string]string)

	for _, it := range req.Items {
		if !it.Selected {
			continue
		}
		// Both files and directories use FID as their own 115 identifier.
		itemID := strings.TrimSpace(it.FID)
		if itemID == "" {
			failed++
			errs = append(errs, it.OriginalName+": 缺少文件/目录 ID")
			continue
		}

		srcCID := it.SourceCID
		if srcCID == "" {
			srcCID = req.SourceCID
		}

		// Step 1: Rename if proposed name differs.
		newName := archive.SafeTruncateFilename(strings.TrimSpace(it.ProposedName), archive.DefaultMaxFilenameBytes)
		if newName != "" && newName != it.OriginalName {
			if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
				failed++
				errs = append(errs, it.OriginalName+": "+err.Error())
				continue
			}
			if err := client.BatchRename(r.Context(), srcCID, map[string]string{itemID: newName}); err != nil {
				failed++
				errs = append(errs, it.OriginalName+" 重命名失败: "+err.Error())
				continue
			}
		}

		// Step 2: Move to output root / category subfolder if configured.
		if outputRoot != "" {
			destCID := outputRoot
			if sub := strings.Trim(it.TargetSubdir, "/"); sub != "" {
				for _, seg := range strings.Split(sub, "/") {
					seg = strings.TrimSpace(seg)
					if seg == "" {
						continue
					}
					cacheKey := destCID + "/" + seg
					if cached, ok := folderCache[cacheKey]; ok {
						destCID = cached
						continue
					}
					if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
						errs = append(errs, it.OriginalName+": "+err.Error())
						destCID = ""
						break
					}
					nextCID, err := client.EnsureFolder(r.Context(), destCID, seg)
					if err != nil {
						errs = append(errs, it.OriginalName+" 创建目标目录失败: "+err.Error())
						destCID = ""
						break
					}
					folderCache[cacheKey] = nextCID
					destCID = nextCID
				}
			}
			if destCID == "" {
				failed++
				continue
			}
			if destCID == itemID {
				failed++
				errs = append(errs, it.OriginalName+": 目标目录不能是文件夹自身")
				continue
			}
			if destCID != srcCID {
				if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
					failed++
					errs = append(errs, it.OriginalName+": "+err.Error())
					continue
				}
				if err := client.BatchMove(r.Context(), srcCID, []string{itemID}, destCID); err != nil {
					failed++
					errs = append(errs, it.OriginalName+" 移动失败: "+err.Error())
					continue
				}
			}
		}
		succeeded++
	}

	for _, e := range errs {
		s.store.AppendLog(r.Context(), "workbench", "error", e)
	}
	msg := fmt.Sprintf("整理执行完成：成功 %d 项，失败 %d 项", succeeded, failed)
	s.store.AppendLog(r.Context(), "workbench", "info", msg)
	s.bus.Publish(events.Event{Type: "workbench_done", Topic: "workbench", Message: msg})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        failed == 0,
		"succeeded": succeeded,
		"failed":    failed,
		"errors":    errs,
	})
}

func (s *Server) handleCloudExtract(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pickcode  string `json:"pickcode"`
		OutputCID string `json:"output_cid"`
		Password  string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	req.Pickcode = strings.TrimSpace(req.Pickcode)
	req.OutputCID = strings.TrimSpace(req.OutputCID)
	if req.Pickcode == "" || req.OutputCID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "pickcode 和 output_cid 不能为空"})
		return
	}

	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "请先配置 115 Cookie"})
		return
	}

	if !s.cloudExtractMu.TryLock() {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "当前已有云端解压任务在排队执行，请等待完成后再提交"})
		return
	}
	defer s.cloudExtractMu.Unlock()

	// Build password attempts: explicit password first, else empty + up to 3 saved passwords.
	attempts := []string{req.Password}
	if req.Password == "" {
		unpackCfg := s.loadUnpackConfig(r.Context())
		for i, p := range unpackCfg.Passwords {
			if i >= extract.Cloud115MaxPasswordTries {
				break
			}
			attempts = append(attempts, p)
		}
	}

	var st string
	var err error
	for _, pwd := range attempts {
		if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
			return
		}
		st, err = client.PrepareExtract(r.Context(), req.Pickcode, pwd)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "提交云解压预处理失败：" + err.Error()})
			return
		}
		if st != "password" {
			break
		}
	}
	if st == "password" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "压缩包需要密码或密码错误", "status": st})
		return
	}
	if st == "failed" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "115 云端解压预处理失败（格式不支持或包已损坏）", "status": st})
		return
	}

	// Backoff wait for 115 server-side manifest indexing: 2s -> 4s -> 8s.
	for _, wait := range []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second} {
		if st == "success" {
			break
		}
		select {
		case <-r.Context().Done():
			writeJSON(w, http.StatusRequestTimeout, map[string]any{"error": "请求已取消"})
			return
		case <-time.After(wait):
		}
		if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
			return
		}
		st, err = client.InspectExtract(r.Context(), req.Pickcode)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "查询云解压预处理状态失败：" + err.Error()})
			return
		}
		if st == "password" {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "压缩包需要密码或密码错误", "status": st})
			return
		}
		if st == "failed" {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "115 云端解压预处理失败", "status": st})
			return
		}
	}

	if st != "success" {
		writeJSON(w, http.StatusGatewayTimeout, map[string]any{"error": "115 云端索引准备超时，请稍后重试或改用本地 7zzs", "status": st})
		return
	}

	if err := s.gateway.Acquire(r.Context(), p115.P1ActiveTask); err != nil {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
		return
	}
	extractID, err := client.StartExtract(r.Context(), req.Pickcode, req.OutputCID)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "启动云端解压失败：" + err.Error()})
		return
	}

	_, _ = s.store.CreateTask(r.Context(), storage.Task{
		Kind:      "extract",
		SourceURI: req.Pickcode,
		Identity:  extractID,
		Title:     fmt.Sprintf("云端解压（%s）", req.Pickcode),
		Status:    "running",
		Stage:     "extract_poll",
		Detail:    "115 云端解压进行中，后台将自动同步完成状态",
		TargetCID: req.OutputCID,
	})
	s.store.AppendLog(r.Context(), "extract", "info", fmt.Sprintf("已提交 115 云端解压任务（extract_id=%s）", extractID))
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "extract", Message: "已提交 115 云端解压任务，后台自动追踪进度"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "extract_id": extractID})
}
