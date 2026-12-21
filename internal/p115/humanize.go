package p115

import (
	"context"
	"errors"
	"io/fs"
	"regexp"
	"strings"
	"unicode"
)

// HumanizeError converts a backend error (AdapterError, context, OS or plain
// English error) into a user-facing Chinese explanation. The original code /
// raw text is kept as a bracket supplement so troubleshooting info is not lost.
// Internal error values and JSON contracts are unchanged — this only affects
// display strings (task detail, API "error", notifications).
func HumanizeError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) {
		return "已取消"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "请求超时，请稍后重试"
	}
	if errors.Is(err, ErrCooldownActive) {
		return "115 正在风控冷却中，请稍后重试"
	}
	if errors.Is(err, fs.ErrNotExist) {
		return "文件或目录不存在，请确认后重试"
	}
	if errors.Is(err, fs.ErrPermission) {
		return "没有访问权限，请检查目录权限"
	}
	var aErr *AdapterError
	if errors.As(err, &aErr) {
		main, ok := friendlyCode(aErr.Code)
		if !ok {
			main = "115 处理失败"
		}
		var parts []string
		if aErr.Step != "" && !strings.Contains(main, aErr.Step) {
			// Step often carries 115's own (Chinese) hint, e.g. busy / auth.
			if aErr.RemoteCode == "51012" || strings.Contains(aErr.Step, "已有文件正在解压") {
				main = "115 云端已有文件正在解压中，请稍后重试"
			} else if hasHan(aErr.Step) {
				parts = append(parts, "115 提示："+aErr.Step)
			}
		}
		if aErr.RemoteCode != "" {
			parts = append(parts, "代码："+aErr.RemoteCode)
		}
		if len(parts) > 0 {
			return main + "（" + strings.Join(parts, "；") + "）"
		}
		return main
	}
	return HumanizeText(err.Error())
}

var exitStatusRe = regexp.MustCompile(`(?i)exit status (\d+)`)
var httpCodeRe = regexp.MustCompile(`(?i)HTTP (\d{3})`)
var remoteCodeRe = regexp.MustCompile(`(?i)remote=([A-Za-z0-9_]+)`)

func hasHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func hasRawToken(s string) bool {
	low := strings.ToLower(s)
	return strings.Contains(low, "remote=") || strings.Contains(low, "exit status") ||
		strings.Contains(low, "unexpected eof") || strings.Contains(low, "context ") ||
		strings.Contains(low, "http ") || strings.Contains(s, "51012") ||
		strings.Contains(s, "_") && strings.Contains(low, "remote_") ||
		regexp.MustCompile(`\b[A-Z][A-Z0-9_]{3,}\b`).MatchString(s)
}

func friendlyCode(code string) (string, bool) {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "COOKIE_REQUIRED", "P115_NOT_CONNECTED":
		return "请先配置 115 Cookie", true
	case "AUTH_OR_CHALLENGE_REQUIRED":
		return "115 登录已失效或需要验证，请重新绑定 Cookie / 完成验证", true
	case "REMOTE_CIRCUIT_OPEN", "REMOTE_COOLDOWN":
		return "115 风控冷却中，请稍后重试", true
	case "REMOTE_RATE_LIMIT":
		return "115 接口请求过于频繁（限流中），请稍后重试", true
	case "REQUEST_BUDGET_EXCEEDED":
		return "115 请求额度已用完，请稍后再试", true
	case "REMOTE_BUSY":
		return "115 正在处理上一个操作，请稍后重试", true
	case "REMOTE_UNAVAILABLE":
		return "115 服务器暂时不可用，请稍后重试", true
	case "REMOTE_RESPONSE_INVALID":
		return "115 返回数据异常，请稍后重试", true
	case "REMOTE_REJECTED":
		return "115 拒绝了本次请求", true
	case "REQUEST_BUILD_FAILED":
		return "请求构造失败，请稍后重试", true
	case "PARTIAL_CONTEXT_ABORTED", "PARTIAL_BATCH_FAILURE":
		return "操作可能已部分完成，请刷新确认", true
	case "SUBMIT_BATCH_LIMIT_10":
		return "单批提交最多 10 条", true
	case "EXTRACTOR_UNAVAILABLE":
		return "未找到 7zz 解压程序，请确认容器已安装 7zz", true
	case "ARCHIVE_SPECIAL_FILE_REJECTED":
		return "压缩包内含特殊文件（符号链接等），已为安全起见拒绝解压", true
	case "UNSAFE_ARCHIVE_PATH":
		return "压缩包内含不安全路径，已为安全起见拒绝解压", true
	case "DUPLICATE_ARCHIVE_ENTRY":
		return "压缩包内存在重复文件，已拒绝解压", true
	case "ARCHIVE_FILE_LIMIT":
		return "压缩包内文件数量超过上限，已拒绝解压", true
	case "ARCHIVE_SIZE_LIMIT":
		return "压缩包解压后体积超过上限，已拒绝解压", true
	case "ARCHIVE_DEPTH_LIMIT":
		return "压缩包嵌套层级过深，已拒绝解压", true
	case "ARCHIVE_HAS_NO_FILES":
		return "压缩包内没有可解压的文件", true
	case "PASSWORD_OR_CORRUPT_ARCHIVE":
		return "密码错误、压缩包损坏或格式不支持，请检查密码后重试", true
	case "ARCHIVE_DICT_EXCEEDS_MEMORY_LIMIT":
		return "压缩包字典内存需求过大，已拒绝解压", true
	case "NO_LINKS":
		return "未识别到有效的磁力链、电驴或下载链接", true
	case "IMPORT_LIMIT_1000":
		return "一次最多导入 1000 条链接", true
	case "INVALID_LINK":
		return "链接格式不正确", true
	case "INVALID_ED2K":
		return "电驴链接格式不正确", true
	case "INVALID_BTIH", "INVALID_MAGNET":
		return "磁力链标识不正确", true
	case "UNSUPPORTED_LINK":
		return "暂不支持该链接类型", true
	case "IDEMPOTENCY_KEY_REUSED_WITH_DIFFERENT_REQUEST":
		return "同一提交标识已用于不同内容，请重新提交", true
	case "IDEMPOTENCY_CAPACITY_REACHED":
		return "提交处理中请求过多，请稍后重试", true
	case "IDEMPOTENCY_CACHE_READ_FAILED":
		return "读取提交状态失败，请稍后重试", true
	case "IDEMPOTENCY_REQUEST_STILL_IN_PROGRESS":
		return "请求处理中，请稍后用相同标识重试", true
	case "IDEMPOTENCY_STORE_FAILED":
		return "保存提交状态失败，请稍后重试", true
	case "IDEMPOTENCY_RESULT_UNCERTAIN":
		return "请求结果不确定，请刷新确认后重试", true
	case "INVALID_JSON":
		return "请求数据格式不正确，请检查后重试", true
	case "INVALID_TASK_ID", "INVALID_TASK":
		return "任务编号无效", true
	case "TASK_NOT_FOUND":
		return "任务不存在", true
	case "REQUEST_TIMEOUT":
		return "请求超时，请稍后重试", true
	case "LINK_DISABLED":
		return "整理工具联动未启用", true
	case "INVALID_LINK_SECRET":
		return "配对码校验失败", true
	case "INVALID_CONTENT_TYPE":
		return "请求格式不正确，仅接受 JSON", true
	case "P115_OP_FAILED":
		return "115 操作失败", true
	}
	return "", false
}

// HumanizeText converts a raw error/detail string into Chinese-first text,
// keeping the original as a supplement when it carries useful detail.
// Chinese text without raw codes is returned unchanged.
func HumanizeText(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	// Chinese prefix + raw suffix, e.g. "115 离线提交失败：REMOTE_RATE_LIMIT (remote=429)"
	// or "提交云解压预处理失败：context deadline exceeded".
	for _, sep := range []string{"：", ": "} {
		if idx := strings.Index(s, sep); idx > 0 {
			prefix, suffix := strings.TrimSpace(s[:idx]), strings.TrimSpace(s[idx+len(sep):])
			if prefix != "" && suffix != "" && hasHan(prefix) && (hasRawToken(suffix) || !hasHan(suffix)) {
				return prefix + sep + HumanizeText(suffix)
			}
		}
	}
	if hasHan(s) && !hasRawToken(s) {
		return s
	}
	low := strings.ToLower(s)
	if strings.Contains(s, "51012") || strings.Contains(s, "已有文件正在解压中") {
		return "115 云端已有文件正在解压中，请稍后重试（限流码 51012）"
	}
	if strings.Contains(low, "context canceled") || strings.Contains(low, "context cancelled") {
		return "已取消"
	}
	if strings.Contains(low, "context deadline exceeded") || strings.Contains(low, "deadline exceeded") ||
		strings.Contains(low, "client.timeout") || strings.Contains(low, "i/o timeout") ||
		strings.Contains(low, "timed out") || strings.Contains(low, "timeout") {
		return "请求超时，请稍后重试（原始：" + s + "）"
	}
	if strings.Contains(low, "unexpected eof") || strings.Contains(low, "eof") && strings.Contains(low, "unexpected") {
		return "连接中断，数据未完整传输，请稍后重试（原始：" + s + "）"
	}
	if strings.Contains(low, "connection reset") || strings.Contains(low, "broken pipe") ||
		strings.Contains(low, "connection refused") || strings.Contains(low, "network is unreachable") ||
		strings.Contains(low, "no route to host") || strings.Contains(low, "connection aborted") {
		return "网络连接中断，请检查网络后重试（原始：" + s + "）"
	}
	if strings.Contains(low, "no such file or directory") || strings.Contains(low, "file does not exist") ||
		strings.Contains(low, "not exist") && !strings.Contains(low, "does not") {
		return "文件或目录不存在，请确认后重试（原始：" + s + "）"
	}
	if strings.Contains(low, "permission denied") || strings.Contains(low, "access is denied") ||
		strings.Contains(low, "operation not permitted") {
		return "没有访问权限，请检查目录权限（原始：" + s + "）"
	}
	if strings.Contains(low, "no space left") || strings.Contains(low, "not enough space") || strings.Contains(low, "disk full") {
		return "磁盘空间不足，请清理空间后重试"
	}
	if strings.Contains(low, "invalid json") || strings.Contains(low, "invalid character") ||
		strings.Contains(low, "unexpected end of json") || strings.Contains(low, "json:") {
		return "请求数据格式不正确，请检查后重试（原始：" + s + "）"
	}
	if m := exitStatusRe.FindStringSubmatch(s); m != nil {
		return "7zz 解压失败（退出码 " + m[1] + "），请检查密码或压缩包完整性（原始：" + s + "）"
	}
	if strings.Contains(low, "exec:") || strings.Contains(low, "executable file not found") || strings.Contains(low, "lookpath") {
		return "未找到 7zz 解压程序，请确认容器已安装 7zz"
	}
	if strings.Contains(low, "wrong password") || strings.Contains(low, "incorrect password") ||
		strings.Contains(low, "password incorrect") || strings.Contains(low, "wrong password") {
		return "密码错误或压缩包需要密码，请检查密码后重试"
	}
	if strings.Contains(low, "already exists") {
		return "已存在，请勿重复提交（原始：" + s + "）"
	}
	if strings.Contains(low, "invalid bencode") || strings.Contains(low, "unterminated bencode") ||
		strings.Contains(low, "unexpected bencode") || strings.Contains(low, "bencode") {
		return "种子文件格式损坏，请重新上传"
	}
	if m := remoteCodeRe.FindStringSubmatch(s); m != nil {
		switch m[1] {
		case "99", "401", "911", "990001", "40101012", "40101017", "403", "405":
			return "115 登录已失效或需要验证，请重新绑定 Cookie / 完成验证（代码：" + m[1] + "）"
		case "990009":
			return "115 正在处理上一个操作，请稍后重试（代码：990009）"
		case "429", "10001", "10008", "50038":
			return "115 接口请求过于频繁（限流中），请稍后重试（代码：" + m[1] + "）"
		}
	}
	if m := httpCodeRe.FindStringSubmatch(s); m != nil {
		switch m[1] {
		case "401", "403":
			return "未授权：请重新绑定 115 Cookie 或检查登录状态（HTTP " + m[1] + "）"
		case "404":
			return "未找到目标，请确认后重试（HTTP 404）"
		case "409":
			return "内容重复或状态冲突，请勿重复提交（HTTP 409）"
		case "429":
			return "请求过于频繁，请稍后重试（HTTP 429）"
		case "408", "504":
			return "请求超时，请稍后重试（HTTP " + m[1] + "）"
		case "500", "502", "503":
			return "服务暂时不可用，请稍后重试（HTTP " + m[1] + "）"
		}
	}
	// Bare known codes (often the whole string).
	if main, ok := friendlyCode(strings.ToUpper(s)); ok {
		return main
	}
	for _, token := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '(' || r == ')' || r == ',' || r == ':' || r == ';'
	}) {
		if main, ok := friendlyCode(token); ok {
			if hasHan(s) {
				return main + "（原始：" + s + "）"
			}
			return main
		}
	}
	if strings.Contains(low, "unauthorized") || strings.Contains(low, "forbidden") {
		return "未授权或无权限，请重新绑定 115 Cookie（原始：" + s + "）"
	}
	if strings.Contains(low, "too many requests") || strings.Contains(low, "rate limit") {
		return "请求过于频繁，请稍后重试（原始：" + s + "）"
	}
	if strings.Contains(low, "p115 gateway in risk-control cooldown") {
		return "115 正在风控冷却中，请稍后重试"
	}
	if strings.Contains(low, "task not found") {
		return "任务不存在"
	}
	if strings.Contains(low, "invalid task id") {
		return "任务编号无效"
	}
	if strings.Contains(low, "api route not found") {
		return "接口地址不存在"
	}
	if strings.Contains(low, "manifest not found") {
		return "交接清单不存在"
	}
	if strings.Contains(low, "corrupt manifest") {
		return "交接清单损坏，请重新生成"
	}
	if strings.Contains(low, "invalid manifest_id") {
		return "清单编号无效"
	}
	if strings.Contains(low, "duplicate") {
		return "内容重复，请勿重复提交（原始：" + s + "）"
	}
	if hasHan(s) {
		return s
	}
	return "处理失败：" + s
}
