export async function api(path, options = {}) {
  const headers = Object.assign({ 'Content-Type': 'application/json' }, options.headers || {})
  const body = options.body !== undefined && typeof options.body !== 'string'
    ? JSON.stringify(options.body)
    : options.body
  const resp = await fetch(path, { method: options.method || 'GET', headers, body })
  const data = await resp.json().catch(() => ({}))
  if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`)
  return data
}
