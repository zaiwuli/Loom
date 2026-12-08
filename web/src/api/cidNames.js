import { ref } from 'vue'
import { api } from './client'

const cidNameMap = ref((() => {
  try { return JSON.parse(localStorage.getItem('loom_cid_names') || '{}') } catch { return {} }
})())
const resolving = new Set()
let p115Ready = true

export function setP115Connected(ok) {
  p115Ready = !!ok
}

export function rememberCIDName(cid, name) {
  const k = String(cid || '').trim()
  const v = String(name || '').trim()
  if (!k || !v || k === v) return
  if (cidNameMap.value[k] === v) return
  cidNameMap.value = { ...cidNameMap.value, [k]: v }
  try { localStorage.setItem('loom_cid_names', JSON.stringify(cidNameMap.value)) } catch {}
}

function resolveLazy(cid) {
  const k = String(cid || '').trim()
  if (!k || k === '0' || cidNameMap.value[k] || resolving.has(k) || !p115Ready) return
  if (!/^[1-9]\d*$/.test(k)) return
  resolving.add(k)
  api(`/api/v1/p115/folders?cid=${encodeURIComponent(k)}`)
    .then((res) => {
      const segs = Array.isArray(res?.path) && res.path.length
        ? res.path
        : (Array.isArray(res?.breadcrumbs) ? res.breadcrumbs.filter((b) => b.cid !== '0').map((b) => b.name) : [])
      if (segs.length) rememberCIDName(k, segs[segs.length - 1])
    })
    .catch(() => {})
    .finally(() => { resolving.delete(k) })
}

export function displayCIDName(cid, explicitName = '', fallback = '115 根目录') {
  const exp = String(explicitName || '').trim()
  const k = String(cid || '').trim()
  if (exp) {
    if (k) rememberCIDName(k, exp)
    return exp
  }
  if (!k) return fallback
  if (k === '0') return '115 根目录'
  if (cidNameMap.value[k]) return cidNameMap.value[k]
  resolveLazy(k)
  return `目录 #${k}`
}
