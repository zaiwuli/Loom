package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/zaiwuli/Loom/internal/archive"
	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/links"
)

type tgBotReply struct {
	Text        string
	ReplyMarkup map[string]any
}

func telegramBotCommands() []map[string]string {
	return []map[string]string{
		{"command": "menu", "description": "打开快捷操作按钮面板"},
		{"command": "status", "description": "查看 115 连接、任务与系统状态"},
		{"command": "tasks", "description": "查看最近 10 条任务进度"},
		{"command": "add", "description": "提交磁力/电驴/下载链接离线"},
		{"command": "retry", "description": "一键重试所有失败/暂停任务"},
		{"command": "cancel", "description": "取消指定任务（/cancel 任务ID）"},
		{"command": "scan", "description": "扫描默认整理目录并统计待处理项"},
		{"command": "organize", "description": "执行安全自动归档（≤50项）"},
		{"command": "fold", "description": "立即执行一次日期目录自动折叠"},
		{"command": "bark", "description": "查看 Bark 联动触发状态与最近摘要"},
		{"command": "logs", "description": "查看最近运行日志（可带主题如 /logs bark）"},
		{"command": "clearcache", "description": "清理本地 7z 解压临时缓存"},
		{"command": "help", "description": "查看全部指令与直发链接说明"},
	}
}

func telegramQuickMenuMarkup() map[string]any {
	return map[string]any{
		"inline_keyboard": [][]map[string]string{
			{
				{"text": "📊 运行状态", "callback_data": "cmd:/status"},
				{"text": "📋 最近任务", "callback_data": "cmd:/tasks"},
			},
			{
				{"text": "🔄 重试失败", "callback_data": "cmd:/retry"},
				{"text": "🔍 扫描预览", "callback_data": "cmd:/scan"},
			},
			{
				{"text": "🗂️ 安全归档", "callback_data": "cmd:/organize"},
				{"text": "📁 日期折叠", "callback_data": "cmd:/fold"},
			},
			{
				{"text": "🔔 Bark 状态", "callback_data": "cmd:/bark"},
				{"text": "📜 最近日志", "callback_data": "cmd:/logs"},
			},
			{
				{"text": "🧹 清理缓存", "callback_data": "cmd:/clearcache"},
				{"text": "❓ 指令帮助", "callback_data": "cmd:/help"},
			},
		},
	}
}

func (s *Server) syncTelegramBotMenu(cfg TelegramConfig, token string) bool {
	defer func() { _ = recover() }()
	if token == "" {
		return false
	}
	payload, _ := json.Marshal(map[string]any{"commands": telegramBotCommands()})
	hc := buildProxyHTTPClient(cfg.ProxyURL, 12*time.Second)
	resp, err := hc.Post(telegramAPIEndpoint(cfg.APIBase, token, "setMyCommands"), "application/json", bytes.NewReader(payload))
	if err != nil {
		s.store.AppendLog(context.Background(), "notify", "warn", "同步 Telegram 快捷指令菜单失败："+scrubTelegramToken(err.Error(), token))
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		s.store.AppendLog(context.Background(), "notify", "warn", fmt.Sprintf("同步 Telegram 快捷指令菜单返回 HTTP %d", resp.StatusCode))
		return false
	}
	return true
}

func (s *Server) startTelegramBotPoller(ctx context.Context) {
	go func() {
		var offset int64
		var syncedToken string
		var lastMenuTry time.Time
		for {
			if ctx.Err() != nil {
				return
			}
			cfg, token := s.loadTelegramConfig(ctx)
			if !cfg.Enabled || !cfg.BotMenu || token == "" || strings.TrimSpace(cfg.ChatID) == "" {
				syncedToken = ""
				lastMenuTry = time.Time{}
				select {
				case <-ctx.Done():
					return
				case <-time.After(15 * time.Second):
				}
				continue
			}
			if syncedToken != token && time.Since(lastMenuTry) >= 60*time.Second {
				lastMenuTry = time.Now()
				if s.syncTelegramBotMenu(cfg, token) {
					syncedToken = token
				}
			}
			nextOffset, err := s.pollTelegramCommandsOnce(ctx, cfg, token, offset)
			if err != nil {
				select {
				case <-ctx.Done():
					return
				case <-time.After(10 * time.Second):
				}
				continue
			}
			offset = nextOffset
		}
	}()
}

func (s *Server) sendTelegramReply(cfg TelegramConfig, token, chatID string, reply tgBotReply) {
	if strings.TrimSpace(reply.Text) == "" {
		return
	}
	text := reply.Text
	if len([]rune(text)) > 3800 {
		text = string([]rune(text)[:3800]) + "\n…（内容过长已截断）"
	}
	body := map[string]any{
		"chat_id": chatID,
		"text":    text,
	}
	if reply.ReplyMarkup != nil {
		body["reply_markup"] = reply.ReplyMarkup
	}
	payload, _ := json.Marshal(body)
	if resp, err := buildProxyHTTPClient(cfg.ProxyURL, 15*time.Second).Post(telegramSendEndpoint(cfg.APIBase, token), "application/json", bytes.NewReader(payload)); err == nil {
		resp.Body.Close()
	}
}

func (s *Server) answerTelegramCallback(cfg TelegramConfig, token, callbackID string) {
	if callbackID == "" {
		return
	}
	payload, _ := json.Marshal(map[string]any{"callback_query_id": callbackID})
	if resp, err := buildProxyHTTPClient(cfg.ProxyURL, 8*time.Second).Post(telegramAPIEndpoint(cfg.APIBase, token, "answerCallbackQuery"), "application/json", bytes.NewReader(payload)); err == nil {
		resp.Body.Close()
	}
}

func (s *Server) pollTelegramCommandsOnce(ctx context.Context, cfg TelegramConfig, token string, offset int64) (int64, error) {
	u := fmt.Sprintf("%s?timeout=25&allowed_updates=%%5B%%22message%%22,%%22callback_query%%22%%5D", telegramAPIEndpoint(cfg.APIBase, token, "getUpdates"))
	if offset > 0 {
		u += fmt.Sprintf("&offset=%d", offset)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return offset, err
	}
	hc := buildProxyHTTPClient(cfg.ProxyURL, 35*time.Second)
	resp, err := hc.Do(req)
	if err != nil {
		return offset, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return offset, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var res struct {
		OK     bool `json:"ok"`
		Result []struct {
			UpdateID int64 `json:"update_id"`
			Message  *struct {
				Chat struct {
					ID json.Number `json:"id"`
				} `json:"chat"`
				Text string `json:"text"`
			} `json:"message"`
			CallbackQuery *struct {
				ID      string `json:"id"`
				Data    string `json:"data"`
				Message *struct {
					Chat struct {
						ID json.Number `json:"id"`
					} `json:"chat"`
				} `json:"message"`
			} `json:"callback_query"`
		} `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512*1024)).Decode(&res); err != nil {
		return offset, err
	}
	allowedChat := strings.TrimSpace(cfg.ChatID)
	nextOffset := offset
	for _, upd := range res.Result {
		if upd.UpdateID >= nextOffset {
			nextOffset = upd.UpdateID + 1
		}
		if upd.Message != nil && strings.TrimSpace(upd.Message.Chat.ID.String()) == allowedChat {
			reply := s.handleTelegramBotReply(ctx, upd.Message.Text)
			s.sendTelegramReply(cfg, token, allowedChat, reply)
			continue
		}
		if upd.CallbackQuery != nil && upd.CallbackQuery.Message != nil && strings.TrimSpace(upd.CallbackQuery.Message.Chat.ID.String()) == allowedChat {
			s.answerTelegramCallback(cfg, token, upd.CallbackQuery.ID)
			data := strings.TrimSpace(upd.CallbackQuery.Data)
			if strings.HasPrefix(data, "cmd:") {
				reply := s.handleTelegramBotReply(ctx, strings.TrimPrefix(data, "cmd:"))
				s.sendTelegramReply(cfg, token, allowedChat, reply)
			}
		}
	}
	return nextOffset, nil
}

func (s *Server) handleTelegramBotCommand(ctx context.Context, rawText string) string {
	return s.handleTelegramBotReply(ctx, rawText).Text
}

func (s *Server) handleTelegramBotReply(ctx context.Context, rawText string) tgBotReply {
	text := strings.TrimSpace(rawText)
	if text == "" {
		return tgBotReply{}
	}

	// Support sending magnet / ed2k links directly without typing /add.
	if !strings.HasPrefix(text, "/") {
		lower := strings.ToLower(text)
		if strings.Contains(lower, "magnet:?") || strings.Contains(lower, "ed2k://") {
			return tgBotReply{Text: s.telegramSubmitLinks(ctx, text)}
		}
		return tgBotReply{}
	}

	fields := strings.Fields(text)
	cmd := fields[0]
	if idx := strings.Index(cmd, "@"); idx > 0 {
		cmd = cmd[:idx]
	}
	argText := strings.TrimSpace(strings.TrimPrefix(text, fields[0]))

	switch strings.ToLower(cmd) {
	case "/start", "/menu":
		return tgBotReply{
			Text:        "织机快捷控制面板\n点击下方按钮执行常用操作，或直接发送 magnet / ed2k 链接提交 115 离线下载：",
			ReplyMarkup: telegramQuickMenuMarkup(),
		}
	case "/status":
		return tgBotReply{Text: s.telegramStatusText(ctx)}
	case "/tasks":
		return tgBotReply{Text: s.telegramTasksText(ctx)}
	case "/add":
		if argText == "" {
			return tgBotReply{Text: "用法：/add <磁力链 / ed2k / 下载链接>\n提示：也可以直接把链接发给机器人，无需加 /add。"}
		}
		return tgBotReply{Text: s.telegramSubmitLinks(ctx, argText)}
	case "/retry":
		retried, failed, _, err := s.retryFailedTasks(ctx)
		if err != nil {
			return tgBotReply{Text: "批量重试失败：" + err.Error()}
		}
		if retried == 0 && failed == 0 {
			return tgBotReply{Text: "当前没有可重试的失败或暂停任务。"}
		}
		return tgBotReply{Text: fmt.Sprintf("批量重试完成：重新提交 %d 条，仍失败 %d 条。", retried, failed)}
	case "/cancel":
		return tgBotReply{Text: s.telegramCancelTask(ctx, argText)}
	case "/scan":
		return tgBotReply{Text: s.telegramScanPreview(ctx)}
	case "/organize":
		return tgBotReply{Text: s.telegramSafeOrganize(ctx)}
	case "/fold":
		moved, err := s.executeDateFolding(ctx)
		if err != nil {
			return tgBotReply{Text: "日期目录折叠失败：" + err.Error()}
		}
		return tgBotReply{Text: fmt.Sprintf("日期目录折叠完成：共收纳 %d 个过期日期目录。", moved)}
	case "/bark":
		return tgBotReply{Text: s.telegramBarkStatusText(ctx)}
	case "/logs":
		return tgBotReply{Text: s.telegramLogsText(ctx, argText)}
	case "/clearcache":
		return tgBotReply{Text: s.telegramClearCache(ctx)}
	case "/help":
		return tgBotReply{
			Text: "织机机器人指令手册：\n" +
				"• /menu — 打开快捷按钮面板\n" +
				"• /status — 服务与 115 运行概览\n" +
				"• /tasks — 查看最近 10 条任务\n" +
				"• /add <链接> — 提交离线下载（也可直接发 magnet/ed2k 链接）\n" +
				"• /retry — 重试全部失败/暂停任务\n" +
				"• /cancel <ID> — 取消指定任务\n" +
				"• /scan — 扫描默认整理目录统计\n" +
				"• /organize — 安全自动归档（≤50项，跳过直删与待复核）\n" +
				"• /fold — 立即执行一次日期目录折叠\n" +
				"• /bark — 查看 Bark 联动状态与最近摘要\n" +
				"• /logs [主题] — 查看日志（如 /logs bark、/logs warn）\n" +
				"• /clearcache — 清理本地 7z 临时缓存",
			ReplyMarkup: telegramQuickMenuMarkup(),
		}
	default:
		return tgBotReply{}
	}
}

func (s *Server) telegramSubmitLinks(ctx context.Context, rawText string) string {
	extracted, _, err := links.Extract(rawText)
	if err != nil || len(extracted) == 0 {
		return "未识别到有效的磁力链、电驴或下载链接。"
	}
	res, err := s.submitOfflineLinks(ctx, rawText, "")
	if err != nil {
		return "离线提交失败：" + err.Error()
	}
	created, _ := res["created"].(int)
	submitted, _ := res["submitted"].(int)
	skipped, _ := res["skipped"].(int)
	return fmt.Sprintf("离线链接已受理：新增 %d 条，已提交 115 %d 条，重复跳过 %d 条。", created, submitted, skipped)
}

func (s *Server) telegramStatusText(ctx context.Context) string {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	s.mu.RLock()
	connected := s.client != nil
	s.mu.RUnlock()
	barkCfg := s.loadBarkTriggerConfig(ctx)
	active, _ := s.store.ListActiveOfflineTasks(ctx)
	var foldCfg FoldingConfig
	_, _ = s.store.GetJSON(ctx, "folding_config", &foldCfg)
	foldCfg = normalizeFoldingConfig(foldCfg)
	var scheds []archive.ScheduleConfig
	_, _ = s.store.GetJSON(ctx, "schedules_config", &scheds)
	enSched := 0
	for _, sc := range scheds {
		if sc.Enabled {
			enSched++
		}
	}

	connText := "未连接"
	if connected {
		connText = "已连接"
	}
	barkText := "未启用"
	if barkCfg.Enabled {
		barkText = fmt.Sprintf("已启用（%ds 窗口）", barkCfg.WindowSec)
	}
	foldText := "未启用"
	if foldCfg.Enabled {
		mode := "各自就地"
		if foldCfg.DestMode == "unified" {
			mode = "统一总目录"
		}
		foldText = fmt.Sprintf("保留近 %d 天 · %s（%d 目录）", foldCfg.KeepDays, mode, len(foldCfg.Targets))
	}
	szText := "不可用"
	if detectSevenZipBin() != "" {
		szText = "就绪"
	}
	return fmt.Sprintf(
		"织机运行状态\n• 115 网盘：%s\n• 运行时长：%d 分钟 | 内存：%.1f MB\n• 进行中任务：%d\n• Bark 联动：%s\n• 日期折叠：%s\n• 定时计划：%d 条启用\n• 本地 7zz：%s",
		connText,
		int(time.Since(s.startedAt).Minutes()),
		float64(m.Alloc)/(1024*1024),
		len(active),
		barkText,
		foldText,
		enSched,
		szText,
	)
}

func (s *Server) telegramTasksText(ctx context.Context) string {
	items, err := s.store.ListTasks(ctx, 10)
	if err != nil || len(items) == 0 {
		return "暂无任务记录。"
	}
	iconFor := func(st string) string {
		switch st {
		case "done":
			return "✅"
		case "running":
			return "⏳"
		case "failed":
			return "❌"
		case "paused":
			return "⏸"
		case "canceled":
			return "🚫"
		default:
			return "•"
		}
	}
	var b strings.Builder
	b.WriteString("最近任务（最多 10 条）：")
	for _, it := range items {
		b.WriteString(fmt.Sprintf("\n%s #%d [%s] %s", iconFor(it.Status), it.ID, it.Status, it.Title))
	}
	return b.String()
}

func (s *Server) telegramCancelTask(ctx context.Context, arg string) string {
	id, err := strconv.ParseInt(strings.TrimSpace(arg), 10, 64)
	if err != nil || id <= 0 {
		return "用法：/cancel <任务ID>（例如 /cancel 12）"
	}
	ok, err := s.store.TransitionTaskStatus(ctx, id, []string{"queued", "running", "paused", "failed"}, "canceled", "canceled", "Telegram 机器人取消")
	if err != nil {
		return "取消任务失败：" + err.Error()
	}
	if !ok {
		return fmt.Sprintf("任务 #%d 不存在或当前状态不允许取消。", id)
	}
	if fn, loaded := s.taskCancels.LoadAndDelete(id); loaded {
		if cancelFn, ok := fn.(context.CancelFunc); ok {
			cancelFn()
		}
	}
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "tasks", Message: fmt.Sprintf("任务 #%d 已通过 Telegram 取消", id)})
	return fmt.Sprintf("任务 #%d 已取消。", id)
}

func (s *Server) defaultOrganizeScanCID(ctx context.Context) string {
	unpackCfg := s.loadUnpackConfig(ctx)
	if c := strings.TrimSpace(unpackCfg.ExtractOutputCID); c != "" {
		return c
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if c := strings.TrimSpace(s.p115.OfflineCID); c != "" {
		return c
	}
	return strings.TrimSpace(s.p115.CloudRootCID)
}

func (s *Server) telegramScanPreview(ctx context.Context) string {
	scanCID := s.defaultOrganizeScanCID(ctx)
	items, err := s.scanWorkbenchItems(ctx, scanCID)
	if err != nil {
		return "扫描失败：" + err.Error()
	}
	if len(items) == 0 {
		return "扫描完成：当前待整理目录为空（0 项）。"
	}
	safe := filterSafeScheduleItems(items, 50)
	archives, trash, review := 0, 0, 0
	for _, it := range items {
		if it.BundleKind == archive.BundleArchive {
			archives++
		}
		if it.ActionType == "trash" {
			trash++
		}
		if it.ReviewRequired {
			review++
		}
	}
	return fmt.Sprintf(
		"扫描预览完成：共 %d 项\n• 可安全自动归档：%d 项\n• 压缩包：%d 项\n• 建议直删垃圾：%d 项\n• 需人工复核：%d 项\n发送 /organize 可直接执行安全归档。",
		len(items), len(safe), archives, trash, review,
	)
}

func (s *Server) telegramSafeOrganize(ctx context.Context) string {
	scanCID := s.defaultOrganizeScanCID(ctx)
	items, err := s.scanWorkbenchItems(ctx, scanCID)
	if err != nil {
		return "扫描目录失败：" + err.Error()
	}
	if len(items) == 0 {
		return "当前待整理目录为空，无需归档。"
	}
	safe := filterSafeScheduleItems(items, 50)
	if len(safe) == 0 {
		return fmt.Sprintf("共扫描到 %d 项，但没有满足安全自动归档条件的项目（可能均为压缩包、待复核或直删项，请到 Web 端确认）。", len(items))
	}
	res, _, execErr := s.executeWorkbenchPlan(ctx, workbenchExecuteRequest{
		SourceCID:    scanCID,
		ConfirmTrash: false,
		Items:        safe,
	})
	if execErr != nil {
		return "安全归档执行失败：" + execErr.Error()
	}
	succ, _ := res["succeeded"].(int)
	fail, _ := res["failed"].(int)
	skipped := len(items) - len(safe)
	return fmt.Sprintf("安全归档完成：成功 %d 项，失败 %d 项，跳过待复核/压缩包/超限 %d 项。", succ, fail, skipped)
}

func (s *Server) telegramBarkStatusText(ctx context.Context) string {
	cfg := s.loadBarkTriggerConfig(ctx)
	s.barkWin.mu.Lock()
	activeCnt := s.barkWin.activeCount
	lastAt := s.barkWin.lastSignalAt
	lastSummary := s.barkWin.lastSummary
	s.barkWin.mu.Unlock()

	state := "未启用"
	if cfg.Enabled {
		state = "已启用"
	}
	lastTime := "暂无"
	if lastAt > 0 {
		lastTime = time.Unix(lastAt, 0).Format("01-02 15:04:05")
	}
	strip := cfg.StripPrefix
	if strip == "" {
		strip = "（未设，根目录自动容错）"
	}
	filter := cfg.BarkPrefix
	if filter == "" {
		filter = "（全部路径）"
	}
	if lastSummary == "" {
		lastSummary = "暂无触发记录"
	}
	return fmt.Sprintf(
		"Bark 联动状态\n• 开关：%s | 合并窗口：%d 秒 | 自动云解压：%v\n• 剥离前缀：%s\n• 过滤前缀：%s\n• 当前窗口缓冲：%d 条 | 最近信号：%s\n• 最近汇总：%s",
		state, cfg.WindowSec, cfg.AutoExtract, strip, filter, activeCnt, lastTime, lastSummary,
	)
}

func (s *Server) telegramLogsText(ctx context.Context, filterArg string) string {
	items, err := s.store.ListLogs(ctx, 40)
	if err != nil || len(items) == 0 {
		return "暂无运行日志。"
	}
	f := strings.ToLower(strings.TrimSpace(filterArg))
	matched := make([]string, 0, 10)
	for _, it := range items {
		if f != "" {
			if f == "warn" || f == "error" {
				if !strings.EqualFold(it.Level, f) && !(f == "warn" && strings.EqualFold(it.Level, "error")) {
					continue
				}
			} else if !strings.Contains(strings.ToLower(it.Topic), f) && !strings.Contains(strings.ToLower(it.Message), f) {
				continue
			}
		}
		matched = append(matched, fmt.Sprintf("• [%s/%s] %s", it.Topic, it.Level, it.Message))
		if len(matched) >= 10 {
			break
		}
	}
	if len(matched) == 0 {
		return fmt.Sprintf("未找到匹配「%s」的最近日志。", filterArg)
	}
	header := "最近运行日志（最多 10 条）："
	if f != "" {
		header = fmt.Sprintf("筛选「%s」日志（最多 10 条）：", filterArg)
	}
	return header + "\n" + strings.Join(matched, "\n")
}

func (s *Server) telegramClearCache(ctx context.Context) string {
	if !s.localExtractMu.TryLock() {
		return "当前有本地解压任务正在使用缓存，请稍后再清理。"
	}
	defer s.localExtractMu.Unlock()
	dir := s.cacheDir()
	entries, err := os.ReadDir(dir)
	removed := 0
	if err == nil {
		for _, e := range entries {
			if os.RemoveAll(filepath.Join(dir, e.Name())) == nil {
				removed++
			}
		}
	}
	msg := fmt.Sprintf("已清理本地解压临时缓存（%d 项）。", removed)
	s.store.AppendLog(ctx, "extract", "info", msg)
	return msg
}
