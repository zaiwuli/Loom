import { friendlyDetail } from '../utils/format'

// API error may be a string, a nested object ({code,message,step,remote_code})
// or missing; never surface raw JSON / [object Object] to the user.
export function apiErrorMessage(data, status) {
  const raw = data?.error
  let text = ''
  if (typeof raw === 'string' && raw.trim()) text = raw.trim()
  else if (raw && typeof raw === 'object') {
    const parts = [raw.message, raw.step].filter((v) => typeof v === 'string' && v.trim())
    text = parts.join('；')
    if (!text && raw.code) text = String(raw.code)
    if (raw.remote_code && !text.includes(String(raw.remote_code))) text = text ? `${text}（代码：${raw.remote_code}）` : `115 返回代码：${raw.remote_code}`
  } else if (typeof data?.message === 'string' && data.message.trim()) text = data.message.trim()
  if (!text) return `请求失败（HTTP ${status}）`
  return friendlyDetail(text)
}

export async function api(path, opts = {}) {
  const controller = new AbortController()
  const timeoutMs = opts.timeoutMs || 25000
  const timer = setTimeout(() => controller.abort(), timeoutMs)
  try {
    const isForm = typeof FormData !== 'undefined' && opts.body instanceof FormData
    const res = await fetch(path, {
      method: opts.method || 'GET',
      headers: opts.body && !isForm ? { 'Content-Type': 'application/json' } : undefined,
      body: opts.body ? (isForm ? opts.body : JSON.stringify(opts.body)) : undefined,
      signal: controller.signal
    })
    const data = await res.json().catch(() => ({}))
    if (!res.ok) {
      throw new Error(apiErrorMessage(data, res.status))
    }
    return data
  } catch (e) {
    if (e?.name === 'AbortError') {
      throw new Error('请求超时，请稍后重试或检查 NAS 网络状态')
    }
    if (e instanceof TypeError) {
      throw new Error('无法连接 Loom 服务，请检查网络或容器运行状态')
    }
    throw e
  } finally {
    clearTimeout(timer)
  }
}
