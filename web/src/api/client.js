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
      throw new Error(data.error || `请求失败（HTTP ${res.status}）`)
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
