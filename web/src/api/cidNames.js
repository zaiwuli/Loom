import { ref } from 'vue'
import { api } from './client'

const cidNameMap = ref((() => {
  try { return JSON.parse(localStorage.getItem('loom_cid_names') || '{}') } catch { return {} }
})())
const resolving = new Set()
const failedAt = new Map()
const pendingQueue = []
let activeCount = 0
const MAX_CONCURRENT = 2
const MAX_CACHED_CIDS = 300
const FAIL_COOLDOWN_MS = 5 * 60 * 1000
const p115Ready = ref(false)

export function setP115Connected(ok) {
  p115Ready.value = !!ok
  if (p115Ready.value) drainQueue()
}

export function rememberCIDName(cid, name) {
  const k = String(cid || '').trim()
  const v = String(name || '').trim()
  if (!k || !v || k === v) return
  failedAt.delete(k)
  if (cidNameMap.value[k] === v) return
  const next = { ...cidNameMap.value, [k]: v }
  const keys = Object.keys(next)
  if (keys.length > MAX_CACHED_CIDS) {
    for (const oldKey of keys.slice(0, keys.length - MAX_CACHED_CIDS)) {
      delete next[oldKey]
    }
  }
  cidNameMap.value = next
  try { localStorage.setItem('loom_cid_names', JSON.stringify(next)) } catch {}
}

export function prefetchCIDNames(cids) {
  if (!Array.isArray(cids)) return
  for (const cid of cids) {
    resolveLazy(cid)
  }
}

function drainQueue() {
  while (activeCount < MAX_CONCURRENT && pendingQueue.length > 0) {
    const k = pendingQueue.shift()
    if (!k || cidNameMap.value[k]) {
      resolving.delete(k)
      continue
    }
    activeCount++
    api(`/api/v1/p115/folders?cid=${encodeURIComponent(k)}&meta_only=1`)
      .then((res) => {
        const segs = Array.isArray(res?.path) && res.path.length
          ? res.path
          : (Array.isArray(res?.breadcrumbs) ? res.breadcrumbs.filter((b) => b.cid !== '0').map((b) => b.name) : [])
        if (segs.length) {
          rememberCIDName(k, segs[segs.length - 1])
        } else {
          failedAt.set(k, Date.now())
        }
      })
      .catch(() => {
        failedAt.set(k, Date.now())
      })
      .finally(() => {
        resolving.delete(k)
        activeCount--
        drainQueue()
      })
  }
}

function resolveLazy(cid) {
  const k = String(cid || '').trim()
  if (!k || k === '0' || cidNameMap.value[k] || resolving.has(k) || !p115Ready.value) return
  if (!/^[1-9]\d*$/.test(k)) return
  const prevFail = failedAt.get(k)
  if (prevFail && Date.now() - prevFail < FAIL_COOLDOWN_MS) return
  resolving.add(k)
  pendingQueue.push(k)
  drainQueue()
}

export function displayCIDName(cid, explicitName = '', fallback = '115 根目录') {
  const exp = String(explicitName || '').trim()
  const k = String(cid || '').trim()
  if (exp) {
    if (k && cidNameMap.value[k] !== exp) {
      queueMicrotask(() => rememberCIDName(k, exp))
    }
    return exp
  }
  if (!k) return fallback
  if (k === '0') return '115 根目录'
  if (cidNameMap.value[k]) return cidNameMap.value[k]
  // Keep render pure: schedule lazy resolution outside the current render cycle.
  if (p115Ready.value) {
    queueMicrotask(() => resolveLazy(k))
  }
  return `目录 #${k}`
}
