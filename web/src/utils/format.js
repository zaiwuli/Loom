export const STATUS_LABELS = {
  queued: '排队中',
  running: '进行中',
  paused: '暂缓',
  done: '已完成',
  failed: '失败',
  canceled: '已取消',
  cancelled: '已取消',
  pending: '等待中',
  success: '已完成',
  error: '失败'
}

export const STAGE_LABELS = {
  offline_submit: '离线提交',
  offline_poll: '离线下载中',
  cloud_extract_queue: '115 云解压排队',
  extract_poll: '115 云解压中',
  local_extract: '本地 7zz 解压',
  done: '已完成',
  canceled: '已取消',
  cancelled: '已取消',
  archived: '已归档',
  pending: '等待中',
  queued: '排队中'
}

export function statusLabel(status) {
  if (!status) return '--'
  return STATUS_LABELS[status] || `未知状态（原值 ${status}）`
}

export function stageLabel(stage) {
  if (!stage) return '--'
  return STAGE_LABELS[stage] || `未知阶段（原值 ${stage}）`
}

const CODE_LABELS = {
  COOKIE_REQUIRED: '请先配置 115 Cookie',
  AUTH_OR_CHALLENGE_REQUIRED: '115 登录已失效或需要验证，请重新绑定 Cookie / 完成验证',
  REMOTE_CIRCUIT_OPEN: '115 风控冷却中，请稍后重试',
  REMOTE_RATE_LIMIT: '115 接口请求过于频繁（限流中），请稍后重试',
  REQUEST_BUDGET_EXCEEDED: '115 请求额度已用完，请稍后再试',
  REMOTE_BUSY: '115 正在处理上一个操作，请稍后重试',
  REMOTE_UNAVAILABLE: '115 服务器暂时不可用，请稍后重试',
  REMOTE_RESPONSE_INVALID: '115 返回数据异常，请稍后重试',
  REMOTE_REJECTED: '115 拒绝了本次请求',
  PARTIAL_BATCH_FAILURE: '操作可能已部分完成，请刷新确认',
  EXTRACTOR_UNAVAILABLE: '未找到 7zz 解压程序，请确认容器已安装 7zz',
  PASSWORD_OR_CORRUPT_ARCHIVE: '密码错误、压缩包损坏或格式不支持，请检查密码后重试',
  ARCHIVE_HAS_NO_FILES: '压缩包内没有可解压的文件',
  ARCHIVE_SIZE_LIMIT: '压缩包解压后体积超过上限，已拒绝解压',
  ARCHIVE_FILE_LIMIT: '压缩包内文件数量超过上限，已拒绝解压',
  UNSAFE_ARCHIVE_PATH: '压缩包内含不安全路径，已为安全起见拒绝解压',
  DUPLICATE_ARCHIVE_ENTRY: '压缩包内存在重复文件，已拒绝解压',
  ARCHIVE_SPECIAL_FILE_REJECTED: '压缩包内含特殊文件（符号链接等），已为安全起见拒绝解压',
  NO_LINKS: '未识别到有效的磁力链、电驴或下载链接',
  INVALID_LINK: '链接格式不正确',
  UNSUPPORTED_LINK: '暂不支持该链接类型',
  INVALID_JSON: '请求数据格式不正确，请检查后重试'
}

const hasHan = (s) => /[\u4e00-\u9fff]/.test(s || '')
const hasRawToken = (s) => /51012|remote=|exit status|unexpected eof|context |HTTP \d{3}|\b[A-Z][A-Z0-9_]{3,}\b/i.test(s || '')

// friendlyDetail is a frontend fallback for task.detail / API error text.
// The backend already humanizes most details; this only translates leftover
// raw English codes so no bare code ever reaches the user.
export function friendlyDetail(detail) {
  const s = String(detail || '').trim()
  if (!s) return ''
  for (const sep of ['：', ': ']) {
    const idx = s.indexOf(sep)
    if (idx > 0) {
      const prefix = s.slice(0, idx).trim()
      const suffix = s.slice(idx + sep.length).trim()
      if (prefix && suffix && hasHan(prefix) && (hasRawToken(suffix) || !hasHan(suffix))) {
        return prefix + sep + friendlyDetail(suffix)
      }
    }
  }
  if (hasHan(s) && !hasRawToken(s)) return s
  const low = s.toLowerCase()
  if (s.includes('51012') || s.includes('已有文件正在解压中')) return '115 云端已有文件正在解压中，请稍后重试（限流码 51012）'
  if (low.includes('context canceled') || low.includes('context cancelled')) return '已取消'
  if (/deadline exceeded|client\.timeout|i\/o timeout|timed? ?out|timeout/.test(low)) return `请求超时，请稍后重试（原始：${s}）`
  if (low.includes('unexpected eof')) return `连接中断，数据未完整传输，请稍后重试（原始：${s}）`
  if (/connection reset|broken pipe|connection refused|network is unreachable/.test(low)) return `网络连接中断，请检查网络后重试（原始：${s}）`
  if (low.includes('no such file or directory')) return `文件或目录不存在，请确认后重试（原始：${s}）`
  if (low.includes('permission denied') || low.includes('access is denied')) return `没有访问权限，请检查目录权限（原始：${s}）`
  if (low.includes('no space left') || low.includes('not enough space')) return '磁盘空间不足，请清理空间后重试'
  if (low.includes('invalid json') || low.includes('invalid character')) return `请求数据格式不正确，请检查后重试（原始：${s}）`
  const exit = s.match(/exit status (\d+)/i)
  if (exit) return `7zz 解压失败（退出码 ${exit[1]}），请检查密码或压缩包完整性（原始：${s}）`
  if (low.includes('exec:') || low.includes('executable file not found')) return '未找到 7zz 解压程序，请确认容器已安装 7zz'
  if (/wrong password|incorrect password|password incorrect/.test(low)) return '密码错误或压缩包需要密码，请检查密码后重试'
  if (low.includes('already exists')) return `已存在，请勿重复提交（原始：${s}）`
  if (low.includes('bencode')) return '种子文件格式损坏，请重新上传'
  const http = s.match(/HTTP (\d{3})/i)
  if (http) {
    const map = { 401: '未授权：请重新绑定 115 Cookie 或检查登录状态', 403: '未授权：请重新绑定 115 Cookie 或检查登录状态', 404: '未找到目标，请确认后重试', 409: '内容重复或状态冲突，请勿重复提交', 429: '请求过于频繁，请稍后重试', 504: '请求超时，请稍后重试' }
    if (map[http[1]]) return `${map[http[1]]}（HTTP ${http[1]}）`
    if (http[1].startsWith('5')) return `服务暂时不可用，请稍后重试（HTTP ${http[1]}）`
  }
  for (const [code, label] of Object.entries(CODE_LABELS)) {
    if (low.includes(code.toLowerCase())) return hasHan(s) ? `${label}（原始：${s}）` : label
  }
  if (low.includes('unauthorized') || low.includes('forbidden')) return `未授权或无权限，请重新绑定 115 Cookie（原始：${s}）`
  if (low.includes('too many requests') || low.includes('rate limit')) return `请求过于频繁，请稍后重试（原始：${s}）`
  if (hasHan(s)) return s
  return `处理失败：${s}`
}

export function taskKindLabel(t) {
  return t?.kind === 'extract' ? '解压任务' : '离线任务'
}

export function formatTimeShort(ts) {
  if (!ts) return '--'
  const d = new Date(ts * 1000)
  return d.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
}

export function sorterTaskHref(sorterUrl, t) {
  if (!sorterUrl || !t?.id) return ''
  return `${sorterUrl.replace(/\/$/, '')}/?sort_task=${t.id}`
}
