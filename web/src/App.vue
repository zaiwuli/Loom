<script setup>
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { api } from './api/client'
import { rememberCIDName, setP115Connected } from './api/cidNames'
import LoomMark from './components/LoomMark.vue'
import PluginIcon from './components/PluginIcon.vue'
import FolderPickerModal from './components/FolderPickerModal.vue'
import TaskCenterView from './components/TaskCenterView.vue'
import QuickImportDrawer from './components/QuickImportDrawer.vue'
import TaskDetailDrawer from './components/TaskDetailDrawer.vue'
import ExtractCenterView from './components/ExtractCenterView.vue'
import PluginHubView from './components/PluginHubView.vue'
import LogsView from './components/LogsView.vue'

const TAB_TITLES = {
  tasks: '任务中心',
  extract: '解压中心',
  plugins: '设置',
  logs: '运行日志'
}

const tab = ref('tasks')
const theme = ref('light')
const initialLoading = ref(true)
const loadError = ref('')
const sseStatus = ref('connecting') // connected | reconnecting | offline
const toastMsg = ref('')

// Core server state
const health = ref({
  version: 'v2.0.0',
  memory_mb: '--',
  p115_connected: false,
  cloud_root_cid: '',
  cookie_decrypt_error: false,
  p115_risk: { circuit_open: false, hour_used: 0, hour_limit: 400, day_used: 0, day_limit: 2800 },
  sorter_linked: false,
  sorter_url: ''
})
const plugins = ref([])
const pluginStatuses = ref({})
const activePluginId = ref('')
const tasks = ref([])
const logs = ref([])

const p115Form = ref({
  cookie: '',
  has_cookie: false,
  cloud_root_cid: '',
  cloud_root_name: '',
  offline_cid: '',
  offline_name: '',
  offline_date_dir: true,
  scan_depth: 3
})
const localMediaRoot = ref('/media')
const unpackForm = ref({
  auto_extract_offline: true,
  output_date_dir: true,
  squash_root: true,
  original_action: 'archive',
  extract_output_cid: '',
  extract_output_name: '',
  original_archive_cid: '',
  passwords: [],
  has_passwords: false,
  password_count: 0
})
const savedPasswords = ref([])
const passwordLines = ref('')
const cacheStatus = ref({ sevenzip_available: false, cache_mb: '0.0', cache_files: 0 })
const cacheClearing = ref(false)
const initDirsBusy = ref(false)

// Overlays & child refs
const importDrawerOpen = ref(false)
const detailTaskId = ref(null)
const detailTask = computed(() => tasks.value.find((t) => t.id === detailTaskId.value) || null)

function closeImportDrawer() {
  importDrawerOpen.value = false
  if (location.hash === '#import') {
    history.replaceState(null, '', location.pathname + location.search)
  }
}
const busyTaskIds = ref({})
const pickerOpen = ref(false)
const pickerTarget = ref(null)
const pickerOpts = ref({ mode: 'cloud_115', allowSwitch: true, initialCid: '', initialPath: '' })

const pluginHubRef = ref(null)

let sse = null
let sseRetryTimer = null
let sseBackoffMs = 1500
let localLogSeq = 1
let taskReqSeq = 0
let taskRefreshTimer = null
let toastTimer = null
let healthTimer = null

const activePluginObj = computed(() => plugins.value.find((p) => p.id === activePluginId.value) || null)

const riskAlert = computed(() => {
  const r = health.value?.p115_risk
  if (!r) return null
  if (r.circuit_open) {
    return { level: 'danger', text: '115 风控冷却中' }
  }
  const hourPct = r.hour_limit > 0 ? r.hour_used / r.hour_limit : 0
  const dayPct = r.day_limit > 0 ? r.day_used / r.day_limit : 0
  if (hourPct >= 0.8 || dayPct >= 0.8) {
    return { level: 'warn', text: `115 预算 ${r.hour_used}/${r.hour_limit}` }
  }
  return null
})

function showToast(msg) {
  toastMsg.value = msg
  if (toastTimer) clearTimeout(toastTimer)
  toastTimer = setTimeout(() => {
    toastMsg.value = ''
    toastTimer = null
  }, 3200)
}

function updateThemeColorMeta(t) {
  const meta = document.querySelector('meta[name="theme-color"]')
  if (meta) meta.setAttribute('content', t === 'dark' ? '#0B0F17' : '#F8FAFC')
}

function toggleTheme() {
  theme.value = theme.value === 'dark' ? 'light' : 'dark'
  document.documentElement.setAttribute('data-theme', theme.value)
  updateThemeColorMeta(theme.value)
  try {
    localStorage.setItem('loom_theme', theme.value)
  } catch {}
}

function switchTab(next) {
  tab.value = next
  activePluginId.value = ''
  try {
    history.replaceState(null, '', `#${next}`)
  } catch {}
}

function selectPlugin(p) {
  activePluginId.value = p ? p.id : ''
  try {
    history.replaceState(null, '', p ? `#settings/${p.id}` : '#plugins')
  } catch {}
}

function openPluginById(id) {
  const found = plugins.value.find((p) => p.id === id && p.ready)
  tab.value = 'plugins'
  activePluginId.value = found ? found.id : id
  try {
    history.replaceState(null, '', `#settings/${activePluginId.value}`)
  } catch {}
}

function syncFromHash() {
  const h = location.hash
  const pm = h.match(/^#(?:plugin|settings)\/([a-z0-9_]+)$/i)
  if (pm) {
    const found = plugins.value.find((x) => x.id === pm[1] && x.ready)
    if (found) {
      tab.value = 'plugins'
      activePluginId.value = found.id
      return
    }
  }
  if (/^#import$/i.test(h)) {
    tab.value = 'tasks'
    importDrawerOpen.value = true
    return
  }
  const tm = h.match(/^#(tasks|extract|plugins|settings|logs)$/i)
  if (tm) {
    const t = tm[1].toLowerCase()
    tab.value = t === 'settings' ? 'plugins' : t
    if (tab.value !== 'plugins') activePluginId.value = ''
  }
}

async function loadAll(includeLogs = true) {
  loadError.value = ''
  const reqs = [
    api('/api/v1/health'),
    api('/api/v1/plugins'),
    api('/api/v1/settings/p115'),
    api('/api/v1/settings/unpack'),
    api('/api/v1/tasks')
  ]
  if (includeLogs) reqs.push(api('/api/v1/logs'))

  const results = await Promise.allSettled(reqs)
  initialLoading.value = false
  const failed = results.filter((r) => r.status === 'rejected')

  if (results[0].status === 'fulfilled') {
    health.value = results[0].value
    setP115Connected(!!health.value.p115_connected)
  }
  if (results[1].status === 'fulfilled') {
    plugins.value = results[1].value.plugins || []
    pluginStatuses.value = results[1].value.statuses || {}
  }
  if (results[2].status === 'fulfilled') {
    const p115 = results[2].value
    p115Form.value = {
      cookie: '',
      has_cookie: !!p115.has_cookie,
      cloud_root_cid: p115.cloud_root_cid || '',
      cloud_root_name: p115.cloud_root_name || '',
      offline_cid: p115.offline_cid || '',
      offline_name: p115.offline_name || '',
      offline_date_dir: p115.offline_date_dir !== false,
      scan_depth: p115.scan_depth || 3
    }
    if (p115.cloud_root_cid && p115.cloud_root_name) rememberCIDName(p115.cloud_root_cid, p115.cloud_root_name)
    if (p115.offline_cid && p115.offline_name) rememberCIDName(p115.offline_cid, p115.offline_name)
  }
  if (results[3].status === 'fulfilled') {
    const u = results[3].value
    const loadedPwds = Array.isArray(u.passwords) ? [...u.passwords] : []
    unpackForm.value = {
      auto_extract_offline: u.auto_extract_offline !== false,
      output_date_dir: u.output_date_dir !== false,
      squash_root: u.squash_root !== false,
      original_action: u.original_action || 'archive',
      extract_output_cid: u.extract_output_cid || '',
      extract_output_name: u.extract_output_name || '',
      original_archive_cid: u.original_archive_cid || '',
      passwords: loadedPwds,
      has_passwords: !!u.has_passwords,
      password_count: u.password_count || loadedPwds.length
    }
    savedPasswords.value = [...loadedPwds]
  }
  if (results[4].status === 'fulfilled') tasks.value = results[4].value.items || []
  if (includeLogs && results[5]?.status === 'fulfilled') logs.value = results[5].value.items || []

  if (failed.length) {
    loadError.value = failed[0].reason?.message || '部分数据加载失败，请点击重试'
  }
  loadAuxMeta()
}

async function loadAuxMeta() {
  try {
    const [cRes, pRes] = await Promise.allSettled([
      api('/api/v1/maintenance/cache'),
      api('/api/v1/settings/paths')
    ])
    if (pRes.status === 'fulfilled' && pRes.value?.local?.media_root) localMediaRoot.value = pRes.value.local.media_root
    if (cRes.status === 'fulfilled') cacheStatus.value = cRes.value
  } catch {}
}

// Task handlers
async function refreshTasks() {
  const seq = ++taskReqSeq
  try {
    const res = await api('/api/v1/tasks')
    if (seq === taskReqSeq) tasks.value = res.items || []
  } catch {}
}

function scheduleRefreshTasks() {
  if (taskRefreshTimer) clearTimeout(taskRefreshTimer)
  taskRefreshTimer = setTimeout(() => {
    taskRefreshTimer = null
    refreshTasks()
  }, 200)
}

async function retryAllFailedTasks() {
  try {
    const res = await api('/api/v1/tasks/retry-failed', { method: 'POST', timeoutMs: 60000 })
    showToast(`重试完成: 重新提交 ${res.retried || 0} 条，仍失败 ${res.failed || 0} 条`)
    await refreshTasks()
  } catch (e) {
    showToast(e.message)
  }
}

async function clearTasks(scope) {
  try {
    const res = await api('/api/v1/tasks/clear', { method: 'POST', body: { scope } })
    showToast(`已清理 ${res.deleted || 0} 条任务记录`)
    await refreshTasks()
  } catch (e) {
    showToast(e.message)
  }
}

async function resumeTask(id) {
  if (busyTaskIds.value[id]) return
  busyTaskIds.value = { ...busyTaskIds.value, [id]: true }
  try {
    await api(`/api/v1/tasks/${id}/resume`, { method: 'POST' })
    showToast(`任务 #${id} 已续跑提交`)
    await refreshTasks()
  } catch (e) {
    showToast(e.message)
  } finally {
    const next = { ...busyTaskIds.value }
    delete next[id]
    busyTaskIds.value = next
  }
}

async function cancelTask(id) {
  if (busyTaskIds.value[id]) return
  busyTaskIds.value = { ...busyTaskIds.value, [id]: true }
  try {
    await api(`/api/v1/tasks/${id}/cancel`, { method: 'POST' })
    showToast(`任务 #${id} 已取消`)
    await refreshTasks()
  } catch (e) {
    showToast(e.message)
  } finally {
    const next = { ...busyTaskIds.value }
    delete next[id]
    busyTaskIds.value = next
  }
}

// Logs handlers
async function refreshLogs() {
  try {
    const res = await api('/api/v1/logs')
    logs.value = res.items || []
  } catch (e) {
    showToast(e.message)
  }
}

async function clearServerLogs() {
  try {
    await api('/api/v1/logs/clear', { method: 'POST' })
    logs.value = []
    showToast('已清空运行日志')
  } catch (e) {
    showToast(e.message)
  }
}

// Settings save handlers
async function saveP115() {
  try {
    await api('/api/v1/settings/p115', { method: 'PUT', body: { cookie: p115Form.value.cookie } })
    showToast('115 网盘连接已保存')
    await loadAll(false)
  } catch (e) {
    showToast(e.message)
  }
}

function mergePasswordList(existing, rawText) {
  const out = []
  const seen = new Set()
  for (const item of Array.isArray(existing) ? existing : []) {
    const p = String(item || '').trim()
    if (p && !seen.has(p)) {
      seen.add(p)
      out.push(p)
    }
  }
  for (const line of String(rawText || '').split(/\r?\n/)) {
    const p = line.trim()
    if (p && !seen.has(p)) {
      seen.add(p)
      out.push(p)
    }
  }
  return out
}

async function saveUnpack(opts = {}) {
  try {
    const body = { ...unpackForm.value }
    if (opts.clearPasswords) {
      body.clear_passwords = true
      body.passwords = []
    } else if (opts.mode === 'passwords') {
      const merged = mergePasswordList(unpackForm.value.passwords, passwordLines.value)
      body.passwords = merged
      body.clear_passwords = merged.length === 0
    } else {
      delete body.passwords
      delete body.clear_passwords
    }
    const res = await api('/api/v1/settings/unpack', { method: 'PUT', body })
    if (res.unpack) {
      const nextPasswords = Array.isArray(res.unpack.passwords) ? [...res.unpack.passwords] : []
      unpackForm.value = {
        ...unpackForm.value,
        ...res.unpack,
        passwords: nextPasswords
      }
      savedPasswords.value = [...nextPasswords]
    }
    if (opts.clearPasswords || opts.mode === 'passwords') {
      passwordLines.value = ''
    }
    showToast(opts.clearPasswords ? '密码本已清空' : (opts.mode === 'passwords' ? '密码本已加密保存' : '解压策略已保存'))
  } catch (e) {
    showToast(e.message)
  }
}

async function initCloudDirs(payload = {}) {
  if (initDirsBusy.value) return
  initDirsBusy.value = true
  try {
    // The path center passes its in-edit root so a freshly picked directory
    // takes effect without requiring a separate save first.
    const fromPathCenter = payload && Object.prototype.hasOwnProperty.call(payload, 'root_cid')
    const rootCID = String(fromPathCenter ? payload.root_cid : p115Form.value.cloud_root_cid || '').trim()
    const rootName = String(fromPathCenter ? payload.root_name || '' : '').trim()
    const res = await api('/api/v1/p115/init-dirs', {
      method: 'POST',
      body: { root_cid: rootCID, root_name: rootName },
      timeoutMs: 30000
    })
    if (res.offline_cid) rememberCIDName(res.offline_cid, '离线下载')
    if (res.extract_cid) rememberCIDName(res.extract_cid, '解压输出')
    if (res.original_archive_cid) rememberCIDName(res.original_archive_cid, '原包留存')
    await loadAll(false)
    pluginHubRef.value?.refreshPathCenter?.()
    showToast('已初始化 115 目录：离线下载 / 解压输出 / 原包留存')
  } catch (e) {
    showToast(e.message)
  } finally {
    initDirsBusy.value = false
  }
}

async function clearLocalCache() {
  if (cacheClearing.value) return
  cacheClearing.value = true
  try {
    const res = await api('/api/v1/maintenance/cache/clear', { method: 'POST' })
    showToast(`已清理本地临时缓存（${res.removed || 0} 项）`)
    await loadAuxMeta()
  } catch (e) {
    showToast(e.message)
  } finally {
    cacheClearing.value = false
  }
}

async function onPathsCenterSaved(savedPaths) {
  if (savedPaths?.local?.media_root) localMediaRoot.value = savedPaths.local.media_root
  await loadAll(false)
}

// Folder Picker
function openPicker(cbOrOpts) {
  if (typeof cbOrOpts === 'function') {
    pickerTarget.value = cbOrOpts
    pickerOpts.value = { mode: 'cloud_115', allowSwitch: false, initialCid: p115Form.value.cloud_root_cid || '0', initialPath: '' }
  } else if (cbOrOpts && typeof cbOrOpts === 'object') {
    pickerTarget.value = cbOrOpts.onSelect || null
    pickerOpts.value = {
      mode: cbOrOpts.mode === 'local' ? 'local' : 'cloud_115',
      allowSwitch: cbOrOpts.allowSwitch !== false,
      initialCid: cbOrOpts.initialCid || p115Form.value.cloud_root_cid || '0',
      initialPath: cbOrOpts.initialPath || ''
    }
  }
  pickerOpen.value = true
}

function onPicked(folder) {
  if (folder?.cid && folder?.name) rememberCIDName(folder.cid, folder.name)
  if (typeof pickerTarget.value === 'function') pickerTarget.value(folder)
}

// SSE live event stream
function connectSSE() {
  if (sse) {
    sse.close()
    sse = null
  }
  sseStatus.value = 'connecting'
  const es = new EventSource('/api/v1/events')
  sse = es
  es.onopen = () => {
    sseStatus.value = 'connected'
    sseBackoffMs = 1500
    refreshTasks()
  }
  es.onmessage = (ev) => {
    try {
      const data = JSON.parse(ev.data)
      if (data.type === 'task_updated' || data.type === 'extract.task.updated' || data.type === 'handoff.ready') {
        scheduleRefreshTasks()
      }
      if (data.type === 'config_updated' || data.type === 'p115_updated' || data.type === 'unpack_updated' || data.type === 'paths_updated') {
        loadAll(false)
      }
      if (data.message) {
        logs.value.unshift({
          id: `sse-${Date.now()}-${localLogSeq++}`,
          topic: data.topic || 'event',
          level: data.level || 'info',
          message: data.message,
          created_at: data.at
        })
        if (logs.value.length > 200) logs.value.length = 200
      }
    } catch {}
  }
  es.onerror = () => {
    es.close()
    if (sse === es) sse = null
    sseStatus.value = 'reconnecting'
    if (sseRetryTimer) clearTimeout(sseRetryTimer)
    sseRetryTimer = setTimeout(() => {
      sseRetryTimer = null
      connectSSE()
    }, sseBackoffMs)
    sseBackoffMs = Math.min(sseBackoffMs * 2, 15000)
  }
}

function onVisibilityChange() {
  if (document.visibilityState === 'visible') {
    if (!sse || sse.readyState === EventSource.CLOSED) connectSSE()
    refreshTasks()
  }
}

function onGlobalKeydown(e) {
  const tag = (document.activeElement?.tagName || '').toLowerCase()
  const isTyping = tag === 'input' || tag === 'textarea' || tag === 'select' || document.activeElement?.isContentEditable
  if (!isTyping && !e.ctrlKey && !e.metaKey && !e.altKey && e.key.toLowerCase() === 'n') {
    if (!pickerOpen.value && !detailTask.value && !importDrawerOpen.value && !document.querySelector('[role="dialog"]')) {
      e.preventDefault()
      importDrawerOpen.value = true
    }
  }
}

onMounted(() => {
  try {
    const saved = localStorage.getItem('loom_theme')
    if (saved === 'dark' || saved === 'light') {
      theme.value = saved
      document.documentElement.setAttribute('data-theme', saved)
      updateThemeColorMeta(saved)
    } else {
      const domTheme = document.documentElement.getAttribute('data-theme')
      if (domTheme === 'dark' || domTheme === 'light') {
        theme.value = domTheme
        updateThemeColorMeta(domTheme)
      }
    }
  } catch {}
  loadAll(true).then(() => syncFromHash())
  connectSSE()
  healthTimer = setInterval(() => {
    if (document.visibilityState === 'visible') {
      api('/api/v1/health').then((h) => { health.value = { ...health.value, ...h } }).catch(() => {})
    }
  }, 60000)
  window.addEventListener('keydown', onGlobalKeydown)
  window.addEventListener('popstate', syncFromHash)
  document.addEventListener('visibilitychange', onVisibilityChange)
})

onUnmounted(() => {
  window.removeEventListener('keydown', onGlobalKeydown)
  window.removeEventListener('popstate', syncFromHash)
  document.removeEventListener('visibilitychange', onVisibilityChange)
  if (healthTimer) clearInterval(healthTimer)
  if (taskRefreshTimer) clearTimeout(taskRefreshTimer)
  if (sseRetryTimer) clearTimeout(sseRetryTimer)
  if (toastTimer) clearTimeout(toastTimer)
  if (sse) sse.close()
})
</script>

<template>
  <div class="min-h-[100dvh] md:h-[100dvh] md:overflow-hidden flex bg-canvas text-ink">
    <!-- Desktop 256px Left Navigation Rail -->
    <aside class="hidden md:flex flex-col w-64 shrink-0 bg-canvas px-3.5 py-5 gap-6 sticky top-0 h-[100dvh] select-none">
      <div class="flex items-center gap-3 px-2.5">
        <LoomMark :size="40" />
        <div class="flex items-baseline gap-2 min-w-0">
          <span class="font-bold text-xl tracking-tight text-ink">云锦</span>
          <span class="text-xs font-mono num-tabular text-ink-muted">{{ health.version }}</span>
        </div>
      </div>

      <!-- 4 Focused Navigation Workspaces -->
      <nav aria-label="主导航" class="space-y-5 flex-1 overflow-y-auto loom-scroll">
        <div
          v-for="grp in [
            {
              title: '解压与离线',
              items: [
                { id: 'tasks', label: '任务中心', icon: 'tasks' },
                { id: 'extract', label: '解压中心', icon: 'extract' }
              ]
            },
            {
              title: '系统',
              items: [
                { id: 'plugins', label: '设置', icon: 'plugins' },
                { id: 'logs', label: '运行日志', icon: 'logs' }
              ]
            }
          ]"
          :key="grp.title"
          class="space-y-1"
        >
          <div class="px-3 pb-1 text-xs font-semibold text-ink-muted tracking-wide">{{ grp.title }}</div>
          <button
            v-for="item in grp.items"
            :key="item.id"
            type="button"
            :aria-current="tab === item.id ? 'page' : undefined"
            class="group w-full h-11 flex items-center gap-3 px-3.5 rounded-xl text-[15px] transition-colors duration-150"
            :class="
              tab === item.id
                ? 'bg-accent/10 text-accent font-semibold'
                : 'text-ink-secondary hover:bg-subtle hover:text-ink font-medium'
            "
            @click="switchTab(item.id)"
          >
            <PluginIcon
              :icon="item.icon"
              class="w-5 h-5 shrink-0"
              :class="tab === item.id ? 'text-accent' : 'text-ink-muted group-hover:text-ink-secondary'"
            />
            <span class="flex-1 text-left truncate">{{ item.label }}</span>
          </button>
        </div>
      </nav>

      <!-- Pinned Telemetry Footer -->
      <div class="rounded-xl border border-subtle bg-surface px-3.5 py-2.5 flex items-center justify-between gap-2.5 text-sm">
        <div class="min-w-0 space-y-0.5">
          <div class="inline-flex items-center gap-2 text-ink font-medium">
            <span
              class="w-2 h-2 rounded-full shrink-0"
              :class="health.p115_connected ? 'bg-emerald-500' : 'bg-amber-500'"
            />
            <span class="truncate">{{ health.p115_connected ? '115 在线' : '115 未连接' }}</span>
          </div>
        </div>
        <button
          type="button"
          title="切换浅色/暗夜主题"
          aria-label="切换浅色或暗夜主题"
          class="w-8 h-8 rounded-lg border border-subtle bg-subtle/50 hover:border-strong flex items-center justify-center text-ink-secondary hover:text-ink shrink-0 transition-colors"
          @click="toggleTheme"
        >
          <PluginIcon :icon="theme === 'dark' ? 'sun' : 'moon'" class="w-4 h-4" />
        </button>
      </div>
    </aside>

    <!-- Main Inset Workspace Surface -->
    <div class="flex-1 min-w-0 flex flex-col md:my-2 md:mr-2 md:rounded-xl md:border md:border-subtle md:bg-surface md:overflow-hidden pb-[calc(4.4rem+env(safe-area-inset-bottom))] md:pb-0">
      <!-- Sticky 56px Top Header -->
      <header class="h-14 px-4 sm:px-6 bg-surface/90 backdrop-blur-md border-b border-subtle sticky top-0 z-20 flex items-center justify-between gap-3 shrink-0">
        <div class="flex items-center gap-2.5 min-w-0">
          <LoomMark :size="30" class="md:hidden" />
          <span class="md:hidden font-bold text-base text-ink shrink-0">云锦</span>
          <div v-if="tab === 'plugins' && activePluginObj" class="flex items-center gap-2 min-w-0 text-sm">
            <button
              type="button"
              class="text-ink-muted hover:text-ink inline-flex items-center gap-1 shrink-0 transition-colors"
              @click="selectPlugin(null)"
            >
              <PluginIcon icon="arrowLeft" class="w-3.5 h-3.5" />
              <span>设置</span>
            </button>
            <span class="text-ink-muted">/</span>
            <h1 class="font-semibold text-xl text-ink truncate">{{ activePluginObj.name }}</h1>
          </div>
          <h1 v-else class="font-semibold text-xl text-ink truncate">{{ TAB_TITLES[tab] }}</h1>
        </div>

        <div class="flex items-center gap-2 shrink-0">
          <span
            v-if="riskAlert"
            class="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-xs font-medium border whitespace-nowrap"
            :class="
              riskAlert.level === 'danger'
                ? 'border-red-500/30 bg-red-500/10 text-red-700 dark:text-red-300'
                : 'border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300'
            "
          >
            <span class="w-1.5 h-1.5 rounded-full" :class="riskAlert.level === 'danger' ? 'bg-red-500' : 'bg-amber-500'" />
            <span>{{ riskAlert.text }}</span>
          </span>

          <span
            v-if="sseStatus !== 'connected'"
            class="hidden sm:inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-xs border border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300 whitespace-nowrap"
            title="正在重新连接服务"
          >
            <span class="w-1.5 h-1.5 rounded-full bg-amber-500 animate-pulse" />
            <span>重新连接中</span>
          </span>

          <a
            v-if="health.sorter_linked && health.sorter_url"
            :href="health.sorter_url"
            target="_blank"
            rel="noopener noreferrer"
            class="h-8 px-2.5 sm:px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-ink-secondary hover:text-ink text-xs font-medium inline-flex items-center gap-1.5 whitespace-nowrap transition-colors"
            title="打开已联动的云锦整理"
          >
            <PluginIcon icon="externalLink" class="w-3.5 h-3.5 text-accent" />
            <span class="hidden sm:inline">云锦整理</span>
          </a>

          <button
            type="button"
            class="h-8 px-3 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold inline-flex items-center gap-1.5 whitespace-nowrap transition-colors"
            @click="importDrawerOpen = true"
          >
            <PluginIcon icon="plus" class="w-3.5 h-3.5" />
            <span>新建离线</span>
          </button>

          <button
            type="button"
            title="切换浅色/暗夜主题"
            aria-label="切换浅色或暗夜主题"
            class="md:hidden w-8 h-8 rounded-lg border border-subtle bg-surface hover:border-strong flex items-center justify-center text-ink-secondary"
            @click="toggleTheme"
          >
            <PluginIcon :icon="theme === 'dark' ? 'sun' : 'moon'" class="w-4 h-4" />
          </button>
        </div>
      </header>

      <!-- Persistent Global Alert Banners -->
      <div
        v-if="loadError"
        role="alert"
        class="mx-4 sm:mx-6 mt-3 rounded-lg bg-red-500/10 border border-red-500/25 px-3.5 py-2 flex items-center justify-between gap-3 text-xs text-red-700 dark:text-red-300"
      >
        <span>{{ loadError }}</span>
        <button type="button" class="shrink-0 h-7 px-2.5 rounded-md bg-red-600 text-white font-semibold" @click="loadAll(true)">
          重试
        </button>
      </div>
      <div
        v-else-if="!health.p115_connected && !(tab === 'plugins' && activePluginId === 'cloud115')"
        class="mx-4 sm:mx-6 mt-3 rounded-lg bg-amber-500/10 border border-amber-500/25 px-3.5 py-2 flex items-center justify-between gap-3 text-xs text-amber-800 dark:text-amber-300"
      >
        <span>
          {{ health.cookie_decrypt_error ? '115 登录已失效，请重新绑定 Cookie。' : '尚未连接 115 网盘，绑定后即可使用离线下载与云端解压（本地 7zz 解压可直接使用）。' }}
        </span>
        <button type="button" class="shrink-0 h-7 px-2.5 rounded-md bg-accent text-accent-fg font-semibold whitespace-nowrap" @click="openPluginById('cloud115')">
          去配置
        </button>
      </div>

      <!-- Workspace Content Area -->
      <main class="flex-1 overflow-y-auto loom-scroll p-4 sm:p-5 bg-canvas/50 dark:bg-canvas/30">
        <TaskCenterView
          v-if="tab === 'tasks'"
          :tasks="tasks"
          :initial-loading="initialLoading"
          :busy-task-ids="busyTaskIds"
          :sorter-url="health.sorter_linked ? health.sorter_url : ''"
          @open-import="importDrawerOpen = true"
          @select-task="(t) => (detailTaskId = t?.id ?? null)"
          @refresh="refreshTasks"
          @retry-failed="retryAllFailedTasks"
          @clear-tasks="clearTasks"
          @resume-task="resumeTask"
          @cancel-task="cancelTask"
        />

        <KeepAlive>
          <ExtractCenterView
            v-if="tab === 'extract'"
            :default-cloud-cid="p115Form.offline_cid || p115Form.cloud_root_cid || ''"
            :default-cloud-name="p115Form.offline_name || p115Form.cloud_root_name || ''"
            :default-local-root="localMediaRoot"
            @open-picker="openPicker"
            @jump-tasks="switchTab('tasks')"
            @toast="showToast"
          />
        </KeepAlive>

        <PluginHubView
          v-if="tab === 'plugins'"
          ref="pluginHubRef"
          v-model:password-lines="passwordLines"
          :plugins="plugins"
          :plugin-statuses="pluginStatuses"
          :active-plugin-id="activePluginId"
          :health="health"
          :p115-form="p115Form"
          :unpack-form="unpackForm"
          :saved-passwords="savedPasswords"
          :init-dirs-busy="initDirsBusy"
          :cache-status="cacheStatus"
          :cache-clearing="cacheClearing"
          @select-plugin="selectPlugin"
          @open-picker="openPicker"
          @toast="showToast"
          @save-p115="saveP115"
          @save-unpack="saveUnpack"
          @init-dirs="initCloudDirs"
          @clear-cache="clearLocalCache"
          @paths-saved="onPathsCenterSaved"
          @reload-all="loadAll(false)"
        />

        <LogsView
          v-if="tab === 'logs'"
          :logs="logs"
          :initial-loading="initialLoading"
          :sse-status="sseStatus"
          @refresh="refreshLogs"
          @clear="clearServerLogs"
        />
      </main>
    </div>

    <!-- Mobile 4-Tab Bottom Navigation Bar -->
    <nav
      aria-label="移动端主导航"
      class="md:hidden fixed bottom-0 inset-x-0 z-30 bg-surface/95 backdrop-blur-md border-t border-subtle grid grid-cols-4 pt-1 pb-[calc(0.35rem+env(safe-area-inset-bottom))]"
    >
      <button
        v-for="m in [
          { id: 'tasks', label: '任务', icon: 'tasks' },
          { id: 'extract', label: '解压', icon: 'extract' },
          { id: 'plugins', label: '设置', icon: 'plugins' },
          { id: 'logs', label: '日志', icon: 'logs' }
        ]"
        :key="m.id"
        type="button"
        class="min-h-[44px] flex flex-col items-center justify-center gap-0.5 text-[11px] font-medium transition-colors"
        :class="tab === m.id ? 'text-accent font-semibold' : 'text-ink-muted'"
        @click="switchTab(m.id)"
      >
        <PluginIcon :icon="m.icon" class="w-[18px] h-[18px]" />
        <span>{{ m.label }}</span>
      </button>
    </nav>

    <!-- Global Quick Offline Import Drawer -->
    <QuickImportDrawer
      :open="importDrawerOpen"
      :default-cid="p115Form.offline_cid"
      :default-name="p115Form.offline_name"
      :offline-date-dir="p115Form.offline_date_dir !== false"
      @close="closeImportDrawer"
      @submitted="refreshTasks"
      @open-picker="openPicker"
      @toast="showToast"
    />

    <!-- Non-Blocking Task Detail Drawer -->
    <TaskDetailDrawer
      :task="detailTask"
      :busy="!!(detailTask && busyTaskIds[detailTask.id])"
      :sorter-url="health.sorter_linked ? health.sorter_url : ''"
      @close="detailTaskId = null"
      @resume="resumeTask"
      @cancel="cancelTask"
    />

    <!-- Unified 115 Cloud & NAS Local Folder Picker Modal -->
    <FolderPickerModal
      :open="pickerOpen"
      :initial-mode="pickerOpts.mode"
      :allow-switch="pickerOpts.allowSwitch"
      :initial-cid="pickerOpts.initialCid || p115Form.cloud_root_cid || '0'"
      :initial-path="pickerOpts.initialPath"
      @close="pickerOpen = false"
      @select="onPicked"
    />

    <!-- Global Toast Notification -->
    <div
      v-if="toastMsg"
      role="status"
      aria-live="polite"
      class="loom-toast fixed top-14 md:top-auto md:bottom-5 inset-x-4 md:inset-x-auto md:right-5 z-50 px-4 py-2.5 rounded-lg bg-slate-900 dark:bg-slate-100 text-white dark:text-slate-900 text-xs font-medium text-center md:text-left"
    >
      {{ toastMsg }}
    </div>
  </div>
</template>
