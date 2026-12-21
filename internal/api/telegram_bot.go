package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/extract"
	"github.com/zaiwuli/Loom/internal/links"
	"github.com/zaiwuli/Loom/internal/p115"
)

type tgBotReply struct {
	Text        string
	HTML        bool // true when Text is already safe Telegram HTML; otherwise escaped by sendTelegramReply
	ReplyMarkup map[string]any
}

func telegramBotCommands() []map[string]string {
	return []map[string]string{
		{"command": "menu", "description": "🎛 打开快捷操作按钮面板"},
		{"command": "status", "description": "📊 查看 115 连接、风控、任务与系统状态"},
		{"command": "tasks", "description": "📋 查看最近 10 条离线与解压任务进度"},
		{"command": "add", "description": "📥 提交磁力/电驴/下载链接离线"},
		{"command": "retry", "description": "🔄 一键重试所有失败/暂停离线任务"},
		{"command": "cancel", "description": "🚫 取消指定任务（/cancel 任务ID）"},
		{"command": "scan", "description": "📦 扫描默认目录统计待解压压缩包"},
		{"command": "bark", "description": "🔔 查看 Bark 联动触发状态与最近摘要"},
		{"command": "logs", "description": "📜 查看最近运行日志（可带主题如 /logs bark）"},
		{"command": "clearcache", "description": "🧹 清理本地 7z 解压临时缓存"},
		{"command": "help", "description": "❓ 查看全部指令与直发链接说明"},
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
				{"text": "📦 解压扫描", "callback_data": "cmd:/scan"},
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
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("loom syncTelegramBotMenu panic: %v\n%s", rec, string(debug.Stack()))
			s.store.AppendLog(context.Background(), "notify", "error", fmt.Sprintf("同步 Telegram 菜单异常：%v", rec))
		}
	}()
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
	s.safeGo("telegram_bot_poller", func() {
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
	})
}

func (s *Server) sendTelegramReply(ctx context.Context, cfg TelegramConfig, token, chatID string, reply tgBotReply) {
	if strings.TrimSpace(reply.Text) == "" {
		return
	}
	text := reply.Text
	if !reply.HTML {
		if len([]rune(text)) > 3000 {
			text = string([]rune(text)[:3000]) + "\n…（内容过长已截断）"
		}
		text = tgEscape(text)
	}
	body := map[string]any{
		"chat_id":    chatID,
		"text":       text,
		"parse_mode": "HTML",
	}
	if reply.ReplyMarkup != nil {
		body["reply_markup"] = reply.ReplyMarkup
	}
	payload, _ := json.Marshal(body)
	req, rerr := http.NewRequestWithContext(ctx, http.MethodPost, telegramSendEndpoint(cfg.APIBase, token), bytes.NewReader(payload))
	if rerr != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if resp, err := buildProxyHTTPClient(cfg.ProxyURL, 15*time.Second).Do(req); err == nil {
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
			s.sendTelegramReply(ctx, cfg, token, allowedChat, reply)
			continue
		}
		if upd.CallbackQuery != nil && upd.CallbackQuery.Message != nil && strings.TrimSpace(upd.CallbackQuery.Message.Chat.ID.String()) == allowedChat {
			s.answerTelegramCallback(cfg, token, upd.CallbackQuery.ID)
			data := strings.TrimSpace(upd.CallbackQuery.Data)
			if strings.HasPrefix(data, "cmd:") {
				reply := s.handleTelegramBotReply(ctx, strings.TrimPrefix(data, "cmd:"))
				s.sendTelegramReply(ctx, cfg, token, allowedChat, reply)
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
			Text: "🎛 <b>云锦解压快捷控制面板</b>\n\n" +
				"点击下方按钮执行常用操作，或直接发送 <code>magnet</code> / <code>ed2k</code> 链接提交 115 离线下载。",
			HTML:        true,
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
			return tgBotReply{Text: humanizeErrorText("批量重试失败：" + err.Error())}
		}
		if retried == 0 && failed == 0 {
			return tgBotReply{Text: "当前没有可重试的失败或暂停离线任务。"}
		}
		return tgBotReply{Text: fmt.Sprintf("批量重试完成：重新提交 %d 条，仍失败 %d 条。", retried, failed)}
	case "/cancel":
		return tgBotReply{Text: s.telegramCancelTask(ctx, argText)}
	case "/scan":
		return tgBotReply{Text: s.telegramExtractScanSummary(ctx)}
	case "/bark":
		return tgBotReply{Text: s.telegramBarkStatusText(ctx)}
	case "/logs":
		return tgBotReply{Text: s.telegramLogsText(ctx, argText)}
	case "/clearcache":
		return tgBotReply{Text: s.telegramClearCache(ctx)}
	case "/help":
		return tgBotReply{
			Text: "云锦解压机器人指令手册：\n" +
				"• /menu — 打开快捷按钮面板\n" +
				"• /status — 服务、115 连接与风控概览\n" +
				"• /tasks — 查看最近 10 条任务\n" +
				"• /add <链接> — 提交离线下载（也可直接发 magnet/ed2k 链接）\n" +
				"• /retry — 重试全部失败/暂停离线任务\n" +
				"• /cancel <ID> — 取消指定任务\n" +
				"• /scan — 扫描默认来源统计待解压压缩包\n" +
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
		return humanizeErrorText("离线提交失败：" + err.Error())
	}
	created, _ := res["created"].(int)
	submitted, _ := res["submitted"].(int)
	skipped, _ := res["skipped"].(int)
	dateDir, _ := res["date_dir"].(string)
	if dateDir != "" && submitted > 0 {
		return fmt.Sprintf("离线链接已受理（%s 日期目录）：新增 %d 条，已提交 115 %d 条，重复跳过 %d 条。", dateDir, created, submitted, skipped)
	}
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
	activeExt, queuedExt := s.store.CountActiveExtractTasks(ctx)

	connText := "未连接"
	if connected {
		connText = "已连接"
	}
	barkText := "未启用"
	if barkCfg.Enabled {
		barkText = fmt.Sprintf("已启用（%ds 窗口）", barkCfg.WindowSec)
	}
	szText := "不可用"
	if detectSevenZipBin() != "" {
		szText = "就绪"
	}
	riskText := "正常"
	if s.gov != nil {
		st := s.gov.Status(time.Now())
		if st.CircuitOpen {
			riskText = fmt.Sprintf("熔断冷却中（%s 恢复）", st.ReopenAt.Local().Format("15:04"))
		} else {
			riskText = fmt.Sprintf("正常（时 %d/%d · 日 %d/%d）", st.HourUsed, st.HourLimit, st.DayUsed, st.DayLimit)
		}
	}
	return fmt.Sprintf(
		"云锦运行状态\n• 115 网盘：%s | 风控：%s\n• 运行时长：%d 分钟 | 内存：%.1f MB\n• 活跃任务：%d（解压运行 %d / 排队 %d）\n• Bark 联动：%s\n• 本地 7zz：%s",
		connText,
		riskText,
		int(time.Since(s.startedAt).Minutes()),
		float64(m.Alloc)/(1024*1024),
		len(active),
		activeExt,
		queuedExt,
		barkText,
		szText,
	)
}

func telegramTaskStatusLabel(st string) string {
	switch st {
	case "queued":
		return "排队中"
	case "running":
		return "进行中"
	case "paused":
		return "暂缓"
	case "done":
		return "已完成"
	case "failed":
		return "失败"
	case "canceled", "cancelled":
		return "已取消"
	default:
		if st == "" {
			return "未知"
		}
		return "未知（" + st + "）"
	}
}

func telegramLogTopicLabel(topic string) string {
	switch strings.ToLower(strings.TrimSpace(topic)) {
	case "system":
		return "系统"
	case "tasks":
		return "任务"
	case "extract":
		return "解压"
	case "notify":
		return "通知"
	case "bark":
		return "Bark"
	case "p115":
		return "115"
	case "handoff":
		return "交接"
	case "plugins", "settings", "idempotency":
		return "设置"
	default:
		return topic
	}
}

func telegramLogLevelLabel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "error":
		return "错误"
	case "warn", "warning":
		return "告警"
	default:
		return "正常"
	}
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
		b.WriteString(fmt.Sprintf("\n%s #%d [%s] %s", iconFor(it.Status), it.ID, telegramTaskStatusLabel(it.Status), it.Title))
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
		return humanizeErrorText("取消任务失败：" + err.Error())
	}
	if !ok {
		return fmt.Sprintf("任务 #%d 不存在或当前状态不允许取消。", id)
	}
	if fn, loaded := s.taskCancels.LoadAndDelete(id); loaded {
		if cancelFn, ok := fn.(context.CancelFunc); ok {
			cancelFn()
		}
	}
	s.cloudExtractParams.Delete(id)
	s.cloudExtractRetries.Delete(id)
	s.clearCloudExtractBackoff()
	s.wakeCloudExtractQueue()
	s.bus.Publish(events.Event{Type: "task_updated", Topic: "tasks", Message: fmt.Sprintf("任务 #%d 已通过 Telegram 取消", id)})
	return fmt.Sprintf("任务 #%d 已取消。", id)
}

func (s *Server) telegramExtractScanSummary(ctx context.Context) string {
	ops := s.getLinkP115Ops()
	s.mu.RLock()
	scanCID := strings.TrimSpace(s.p115.OfflineCID)
	if scanCID == "" {
		scanCID = strings.TrimSpace(s.p115.CloudRootCID)
	}
	s.mu.RUnlock()

	if ops != nil && scanCID != "" && scanCID != "0" {
		cands, _, err := s.scanCloudArchivesShallow(ctx, scanCID, p115.P1ActiveTask, 3, 24)
		if err != nil {
			return humanizeErrorText("扫描 115 压缩包失败：" + err.Error())
		}
		cloudCnt, localCnt, missCnt := 0, 0, 0
		for _, c := range cands {
			switch c.Route {
			case extract.RouteCloud115, extract.RouteZipRangePeek:
				cloudCnt++
			case extract.RouteLocal7zz:
				localCnt++
			case extract.RouteSkipMissingVolume:
				missCnt++
			}
		}
		if len(cands) == 0 {
			return "扫描完成：默认 115 目录当前没有待解压压缩包。"
		}
		return fmt.Sprintf(
			"115 解压扫描完成：共 %d 个压缩包\n• 可云解压/ZIP 预检：%d 个\n• 需本地 7zz：%d 个\n• 分卷缺失：%d 个\n请前往 Web 端「解压中心」查看并提交。",
			len(cands), cloudCnt, localCnt, missCnt,
		)
	}

	// Fallback to enabled local_dir sources when 115 is not configured.
	var srcCfg SourcesConfig
	_, _ = s.store.GetJSON(ctx, "sources_config", &srcCfg)
	roots := s.allowedLocalRoots(ctx)
	localTotal, missCnt := 0, 0
	for _, src := range srcCfg.Items {
		if !src.Enabled || src.Kind != "local_dir" {
			continue
		}
		realDir, matchedRoot, rootReal, err := resolveSafeLocalDir(src.Target, roots)
		if err != nil {
			continue
		}
		items, _ := scanLocalArchives(ctx, realDir, matchedRoot.Path, rootReal, 3)
		for _, it := range items {
			localTotal++
			if it.Route == extract.RouteSkipMissingVolume {
				missCnt++
			}
		}
	}
	if localTotal == 0 {
		return "扫描完成：未发现待解压压缩包（请先配置 115 连接或本地监控目录）。"
	}
	return fmt.Sprintf("本地解压扫描完成：共发现 %d 个压缩包（其中分卷缺失 %d 个），请前往 Web 端「解压中心」操作。", localTotal, missCnt)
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
		matched = append(matched, fmt.Sprintf("• [%s/%s] %s", telegramLogTopicLabel(it.Topic), telegramLogLevelLabel(it.Level), humanizeErrorText(it.Message)))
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
