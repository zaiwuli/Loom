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
import WorkbenchView from './components/WorkbenchView.vue'
import PluginHubView from './components/PluginHubView.vue'
import LogsView from './components/LogsView.vue'

const TAB_TITLES = {
  tasks: '任务中心',
  extract: '解压中心',
  workbench: '整理中心',
  plugins: '插件中心',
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
  version: 'v0.1.0',
  memory_mb: '--',
  p115_connected: false,
  cloud_root_cid: '',
  ocr_enabled: false,
  cookie_decrypt_error: false
})
const plugins = ref([])
const pluginStatuses = ref({})
const activePluginId = ref('')
const rules = ref(null)
const tasks = ref([])
const logs = ref([])

const p115Form = ref({
  cookie: '',
  has_cookie: false,
  cloud_root_cid: '',
  cloud_root_name: '',
  offline_cid: '',
  offline_name: '',
  scan_depth: 3
})
const localMediaRoot = ref('/media')
const ocrForm = ref({ enabled: false, endpoint: 'http://loom-ocr:8080' })
const ocrPingStatus = ref('')
const unpackForm = ref({
  auto_extract_offline: true,
  output_date_dir: true,
  squash_root: true,
  original_action: 'archive',
  extract_output_cid: '',
  extract_output_name: '',
  passwords: []
})
const passwordLines = ref('')
const stripPrefixLines = ref('')
const gitPlanCfg = ref({
  repo: 'zaiwuli/loom-plans',
  branch: 'main',
  plans_dir: 'plans',
  trees_dir: 'trees',
  proxy_url: '',
  effective_proxy_url: '',
  auto_clean_after_exec: false,
  token: '',
  has_token: false
})

// Secondary metadata
const undoRuns = ref([])
const outputIdxStats = ref({ indexed_count: 0, updated_at: 0 })
const outputIdxSyncing = ref(false)
const cacheStatus = ref({ sevenzip_available: false, cache_mb: '0.0', cache_files: 0 })
const cacheClearing = ref(false)
const initDirsBusy = ref(false)

// Overlays & child refs
const importDrawerOpen = ref(false)
const detailTask = ref(null)
const busyTaskIds = ref({})
const organizingTaskIds = ref({})
const pickerOpen = ref(false)
const pickerTarget = ref(null)
const pickerOpts = ref({ mode: 'cloud_115', allowSwitch: true, initialCid: '', initialPath: '' })

const workbenchRef = ref(null)
const pluginHubRef = ref(null)

let sse = null
let sseRetryTimer = null
let sseBackoffMs = 1500
let localLogSeq = 1
let taskReqSeq = 0
let taskRefreshTimer = null
let toastTimer = null

const readyPluginsCount = computed(() => plugins.value.filter((p) => p.ready).length)
const activeTaskCount = computed(() => tasks.value.filter((t) => t.status === 'running' || t.status === 'queued').length)
const activePluginObj = computed(() => plugins.value.find((p) => p.id === activePluginId.value) || null)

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
  ocrPingStatus.value = ''
  try {
    history.replaceState(null, '', p ? `#plugin/${p.id}` : '#plugins')
  } catch {}
}

function openPluginById(id) {
  const found = plugins.value.find((p) => p.id === id && p.ready)
  tab.value = 'plugins'
  activePluginId.value = found ? found.id : id
  ocrPingStatus.value = ''
  try {
    history.replaceState(null, '', `#plugin/${activePluginId.value}`)
  } catch {}
}

function syncFromHash() {
  const h = location.hash
  const pm = h.match(/^#plugin\/([a-z0-9_]+)$/i)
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
  const tm = h.match(/^#(tasks|extract|workbench|plugins|logs)$/i)
  if (tm) {
    tab.value = tm[1].toLowerCase()
    if (tab.value !== 'plugins') activePluginId.value = ''
  }
}

async function loadAll(includeLogs = true) {
  loadError.value = ''
  const reqs = [
    api('/api/v1/health'),
    api('/api/v1/plugins'),
    api('/api/v1/rules'),
    api('/api/v1/settings/p115'),
    api('/api/v1/settings/ocr'),
    api('/api/v1/settings/unpack'),
    api('/api/v1/tasks'),
    api('/api/v1/settings/gitplan')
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
    rules.value = results[2].value.rules
    stripPrefixLines.value = (rules.value?.strip_prefixes || []).join('\n')
  }
  if (results[3].status === 'fulfilled') {
    const p115 = results[3].value
    p115Form.value = {
      cookie: '',
      has_cookie: !!p115.has_cookie,
      cloud_root_cid: p115.cloud_root_cid || '',
      cloud_root_name: p115.cloud_root_name || '',
      offline_cid: p115.offline_cid || '',
      offline_name: p115.offline_name || '',
      scan_depth: p115.scan_depth || 3
    }
    if (p115.cloud_root_cid && p115.cloud_root_name) rememberCIDName(p115.cloud_root_cid, p115.cloud_root_name)
    if (p115.offline_cid && p115.offline_name) rememberCIDName(p115.offline_cid, p115.offline_name)
  }
  if (results[4].status === 'fulfilled') {
    const ocr = results[4].value
    ocrForm.value = { enabled: !!ocr.enabled, endpoint: ocr.endpoint || 'http://loom-ocr:8080' }
  }
  if (results[5].status === 'fulfilled') {
    const u = results[5].value
    unpackForm.value = {
      auto_extract_offline: u.auto_extract_offline !== false,
      output_date_dir: u.output_date_dir !== false,
      squash_root: u.squash_root !== false,
      original_action: u.original_action || 'archive',
      extract_output_cid: u.extract_output_cid || '',
      extract_output_name: u.extract_output_name || '',
      passwords: u.passwords || []
    }
    passwordLines.value = (unpackForm.value.passwords || []).join('\n')
  }
  if (results[6].status === 'fulfilled') tasks.value = results[6].value.items || []
  if (results[7]?.status === 'fulfilled') gitPlanCfg.value = { ...results[7].value, token: '' }
  if (includeLogs && results[8]?.status === 'fulfilled') logs.value = results[8].value.items || []

  if (failed.length) {
    loadError.value = failed[0].reason?.message || '部分数据加载失败，请点击重试'
  }
  loadV2Meta()
  syncFromHash()
}

async function loadV2Meta() {
  try {
    const [uRes, iRes, cRes, pRes] = await Promise.allSettled([
      api('/api/v1/workbench/undo-runs'),
      api('/api/v1/output-index/stats'),
      api('/api/v1/maintenance/cache'),
      api('/api/v1/settings/paths')
    ])
    if (pRes.status === 'fulfilled' && pRes.value?.local?.media_root) localMediaRoot.value = pRes.value.local.media_root
    if (uRes.status === 'fulfilled') undoRuns.value = uRes.value.items || []
    if (iRes.status === 'fulfilled') outputIdxStats.value = iRes.value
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

async function organizeTaskFolder(t) {
  const cid = String(t?.target_cid || '').trim()
  if (!/^[1-9]\d*$/.test(cid) || organizingTaskIds.value[t.id] || t?.stage === 'archived') return
  organizingTaskIds.value = { ...organizingTaskIds.value, [t.id]: true }
  try {
    const scanRes = await api('/api/v1/workbench/scan', { method: 'POST', body: { cid }, timeoutMs: 180000 })
    const allSelected = (scanRes.items || []).filter((it) => it.selected && it.fid)
    const items = allSelected.filter((it) => it.action_type !== 'trash')
    const skippedTrash = allSelected.length - items.length
    if (!items.length) {
      if (skippedTrash === 0 && !scanRes.truncated) {
        await api(`/api/v1/tasks/${t.id}/mark-organized`, { method: 'POST', body: { archived_count: 0 } }).catch(() => {})
        await refreshTasks()
      }
      showToast(skippedTrash > 0 ? `该目录仅含 ${skippedTrash} 项待清理垃圾文件，请到「整理工作台」确认删除` : '该目录暂无需要整理的待处理文件，已标记为已整理')
      return
    }
    const outCid = rules.value?.default_output_root_cid || ''
    let okCnt = 0
    let failCnt = 0
    for (let i = 0; i < items.length; i += 25) {
      const chunk = items.slice(i, i + 25)
      const execRes = await api('/api/v1/workbench/execute', {
        method: 'POST',
        body: { source_cid: cid, output_cid: outCid, canary: false, confirm_trash: false, items: chunk },
        timeoutMs: 240000
      })
      okCnt += execRes.succeeded || 0
      failCnt += execRes.failed || 0
    }
    if (failCnt === 0 && okCnt > 0 && !scanRes.truncated) {
      await api(`/api/v1/tasks/${t.id}/mark-organized`, { method: 'POST', body: { archived_count: okCnt } }).catch(() => {})
    }
    const trashHint = skippedTrash > 0 ? `（另有 ${skippedTrash} 项垃圾文件未自动删除，可在工作台确认）` : ''
    const moreHint = scanRes.truncated ? '（大目录已先整理本批，可再次点整理继续剩余批次）' : ''
    showToast(failCnt > 0 ? `目录整理部分完成: 成功 ${okCnt} 项，失败 ${failCnt} 项${trashHint}` : `已直接整理该目录: 共归档 ${okCnt} 项${trashHint}${moreHint}`)
    if (detailTask.value?.id === t.id) detailTask.value = null
    await refreshTasks()
  } catch (e) {
    showToast(e.message || '目录整理失败')
  } finally {
    const next = { ...organizingTaskIds.value }
    delete next[t.id]
    organizingTaskIds.value = next
  }
}

function jumpToWorkbench(targetCid = '', openAi = false) {
  switchTab('workbench')
  setTimeout(() => {
    if (targetCid) workbenchRef.value?.scan?.(targetCid)
    if (openAi) workbenchRef.value?.openAiTools?.()
  }, 50)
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
    await api('/api/v1/settings/p115', { method: 'PUT', body: p115Form.value })
    showToast('115 网盘连接已保存')
    await loadAll(false)
  } catch (e) {
    showToast(e.message)
  }
}

async function saveOCR() {
  try {
    const res = await api('/api/v1/settings/ocr', { method: 'PUT', body: ocrForm.value })
    ocrForm.value = res.ocr || ocrForm.value
    showToast('OCR 服务配置已保存')
    await loadAll(false)
  } catch (e) {
    showToast(e.message)
  }
}

async function pingOCR() {
  ocrPingStatus.value = '正在检测连通性...'
  try {
    const res = await api('/api/v1/ocr/ping', { method: 'POST', body: { endpoint: ocrForm.value.endpoint } })
    ocrPingStatus.value = res.ok
      ? `连接正常（模型状态: ${res.model_loaded ? '已加载' : '待机按需加载'}）`
      : '返回异常'
  } catch (e) {
    ocrPingStatus.value = '连接失败: ' + e.message
  }
}

async function saveUnpack() {
  try {
    const pwds = passwordLines.value.split(/\r?\n/).map((x) => x.trim()).filter(Boolean)
    const body = { ...unpackForm.value, passwords: pwds }
    const res = await api('/api/v1/settings/unpack', { method: 'PUT', body })
    unpackForm.value = res.unpack || body
    passwordLines.value = (unpackForm.value.passwords || []).join('\n')
    showToast('解压与密码本配置已加密保存')
  } catch (e) {
    showToast(e.message)
  }
}

async function saveRules(pluginId = '') {
  try {
    if (pluginId === 'naming' && rules.value) {
      rules.value.strip_prefixes = stripPrefixLines.value.split(/\r?\n/).map((x) => x.trim()).filter(Boolean)
    }
    const res = await api('/api/v1/rules', { method: 'PUT', body: rules.value })
    rules.value = res.rules
    showToast('规则配置已保存')
  } catch (e) {
    showToast(e.message)
  }
}

async function saveRulesPayload(nextRules, okMsg = '规则已保存') {
  try {
    const res = await api('/api/v1/rules', { method: 'PUT', body: nextRules })
    rules.value = res.rules || nextRules
    showToast(okMsg)
  } catch (e) {
    showToast(e.message)
  }
}

async function saveGitPlanCfg() {
  try {
    const res = await api('/api/v1/settings/gitplan', { method: 'PUT', body: gitPlanCfg.value })
    if (res.config) gitPlanCfg.value = { ...res.config, token: '' }
    else gitPlanCfg.value.token = ''
    showToast('Git 仓库配置已保存')
  } catch (e) {
    showToast(e.message)
  }
}

async function initCloudDirs() {
  if (initDirsBusy.value) return
  initDirsBusy.value = true
  try {
    const res = await api('/api/v1/p115/init-dirs', {
      method: 'POST',
      body: { root_cid: p115Form.value.cloud_root_cid || '' },
      timeoutMs: 30000
    })
    if (res.offline_cid) rememberCIDName(res.offline_cid, '离线下载')
    if (res.extract_cid) rememberCIDName(res.extract_cid, '解压输出')
    if (res.archive_cid) rememberCIDName(res.archive_cid, '归档区')
    await loadAll(false)
    pluginHubRef.value?.refreshPathCenter?.()
    showToast('已创建「离线下载 / 解压输出 / 归档区」，解压输出与日期折叠已自动关联')
  } catch (e) {
    showToast(e.message)
  } finally {
    initDirsBusy.value = false
  }
}

async function syncOutputIndex() {
  if (outputIdxSyncing.value) return
  outputIdxSyncing.value = true
  try {
    const res = await api('/api/v1/output-index/sync', { method: 'POST', timeoutMs: 120000 })
    outputIdxStats.value = res
    showToast(`归档分类库指纹索引同步完成（已收录 ${res.indexed_count || 0} 条 SHA1）`)
  } catch (e) {
    showToast(e.message)
  } finally {
    outputIdxSyncing.value = false
  }
}

async function clearLocalCache() {
  if (cacheClearing.value) return
  cacheClearing.value = true
  try {
    const res = await api('/api/v1/maintenance/cache/clear', { method: 'POST' })
    showToast(`已清理本地临时缓存（${res.removed || 0} 项）`)
    await loadV2Meta()
  } catch (e) {
    showToast(e.message)
  } finally {
    cacheClearing.value = false
  }
}

async function onPathsCenterSaved(savedPaths) {
  if (savedPaths?.archive?.default_output_root_cid) {
    workbenchRef.value?.setOutputRoot?.(savedPaths.archive.default_output_root_cid, '')
  }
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
  }
  es.onmessage = (ev) => {
    try {
      const data = JSON.parse(ev.data)
      if (data.type === 'task_updated') scheduleRefreshTasks()
      else if (data.type === 'rules_updated') refreshRules()
      else if (data.type === 'workbench_done' || data.type === 'folding_done') loadV2Meta()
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
  loadAll(true)
  connectSSE()
  window.addEventListener('keydown', onGlobalKeydown)
  window.addEventListener('popstate', syncFromHash)
  document.addEventListener('visibilitychange', onVisibilityChange)
})

onUnmounted(() => {
  window.removeEventListener('keydown', onGlobalKeydown)
  window.removeEventListener('popstate', syncFromHash)
  document.removeEventListener('visibilitychange', onVisibilityChange)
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
      <!-- Brand Header -->
      <div class="flex items-center gap-3 px-2.5">
        <LoomMark :size="40" />
        <div class="flex items-baseline gap-2 min-w-0">
          <span class="font-bold text-xl tracking-tight text-ink">云锦</span>
          <span class="text-xs font-mono num-tabular text-ink-muted">{{ health.version }}</span>
        </div>
      </div>

      <!-- 5 Focused Navigation Workspaces -->
      <nav aria-label="主导航" class="space-y-5 flex-1 overflow-y-auto loom-scroll">
        <div
          v-for="grp in [
            {
              title: '工作台',
              items: [
                { id: 'tasks', label: '任务中心', icon: 'tasks' },
                { id: 'extract', label: '解压中心', icon: 'extract' },
                { id: 'workbench', label: '整理中心', icon: 'workbench' }
              ]
            },
            {
              title: '配置',
              items: [{ id: 'plugins', label: '插件中心', icon: 'plugins' }]
            },
            {
              title: '系统',
              items: [{ id: 'logs', label: '运行日志', icon: 'logs' }]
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
            <span
              v-if="item.badge > 0"
              class="px-2 py-0.5 rounded-full text-xs font-mono num-tabular"
              :class="tab === item.id ? 'bg-accent/15 text-accent font-semibold' : 'bg-subtle text-ink-muted'"
            >
              {{ item.badge }}
            </span>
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
          <div v-if="tab === 'plugins' && activePluginObj" class="flex items-center gap-2 min-w-0 text-sm">
            <button
              type="button"
              class="text-ink-muted hover:text-ink inline-flex items-center gap-1 shrink-0 transition-colors"
              @click="selectPlugin(null)"
            >
              <PluginIcon icon="arrowLeft" class="w-3.5 h-3.5" />
              <span>插件中心</span>
            </button>
            <span class="text-ink-muted">/</span>
            <h1 class="font-semibold text-xl text-ink truncate">{{ activePluginObj.name }}</h1>
          </div>
          <h1 v-else class="font-semibold text-xl text-ink truncate">{{ TAB_TITLES[tab] }}</h1>
        </div>

        <div class="flex items-center gap-2 shrink-0">
          <span
            v-if="sseStatus !== 'connected'"
            class="hidden sm:inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-xs border border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300 whitespace-nowrap"
            title="正在重新连接服务"
          >
            <span class="w-1.5 h-1.5 rounded-full bg-amber-500 animate-pulse" />
            <span>重新连接中</span>
          </span>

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
          {{ health.cookie_decrypt_error ? '115 登录已失效，请重新绑定。' : '尚未连接 115 网盘，绑定后即可开始离线与整理。' }}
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
          :organizing-task-ids="organizingTaskIds"
          @open-import="importDrawerOpen = true"
          @select-task="(t) => (detailTask = t)"
          @refresh="refreshTasks"
          @retry-failed="retryAllFailedTasks"
          @clear-tasks="clearTasks"
          @resume-task="resumeTask"
          @cancel-task="cancelTask"
          @organize-task="organizeTaskFolder"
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

        <KeepAlive>
          <WorkbenchView
            v-if="tab === 'workbench'"
            ref="workbenchRef"
            v-model:git-plan-cfg="gitPlanCfg"
            :rules="rules"
            :p115-root-cid="p115Form.cloud_root_cid"
            :default-scan-cid="unpackForm.extract_output_cid"
            :default-scan-name="unpackForm.extract_output_name || (unpackForm.extract_output_cid ? '解压输出' : '')"
            :undo-runs="undoRuns"
            @open-picker="openPicker"
            @toast="showToast"
            @refresh-tasks="scheduleRefreshTasks"
            @reload-meta="loadV2Meta"
          />
        </KeepAlive>

        <PluginHubView
          v-if="tab === 'plugins'"
          ref="pluginHubRef"
          v-model:password-lines="passwordLines"
          v-model:strip-prefix-lines="stripPrefixLines"
          :plugins="plugins"
          :plugin-statuses="pluginStatuses"
          :active-plugin-id="activePluginId"
          :health="health"
          :rules="rules"
          :p115-form="p115Form"
          :ocr-form="ocrForm"
          :ocr-ping-status="ocrPingStatus"
          :unpack-form="unpackForm"
          :git-plan-cfg="gitPlanCfg"
          :init-dirs-busy="initDirsBusy"
          :output-idx-stats="outputIdxStats"
          :output-idx-syncing="outputIdxSyncing"
          :cache-status="cacheStatus"
          :cache-clearing="cacheClearing"
          @select-plugin="selectPlugin"
          @open-picker="openPicker"
          @toast="showToast"
          @save-p115="saveP115"
          @save-ocr="saveOCR"
          @ping-ocr="pingOCR"
          @save-unpack="saveUnpack"
          @save-rules="saveRules"
          @save-rules-payload="saveRulesPayload"
          @save-git="saveGitPlanCfg"
          @init-dirs="initCloudDirs"
          @sync-index="syncOutputIndex"
          @clear-cache="clearLocalCache"
          @paths-saved="onPathsCenterSaved"
          @reload-all="loadAll(false)"
          @jump-workbench="(openAi) => jumpToWorkbench('', openAi)"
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

    <!-- Mobile 5-Tab Bottom Navigation Bar -->
    <nav
      aria-label="移动端主导航"
      class="md:hidden fixed bottom-0 inset-x-0 z-30 bg-surface/95 backdrop-blur-md border-t border-subtle grid grid-cols-5 pt-1 pb-[calc(0.35rem+env(safe-area-inset-bottom))]"
    >
      <button
        v-for="m in [
          { id: 'tasks', label: '任务', icon: 'tasks' },
          { id: 'extract', label: '解压', icon: 'extract' },
          { id: 'workbench', label: '整理', icon: 'workbench' },
          { id: 'plugins', label: '插件', icon: 'plugins' },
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
      @close="importDrawerOpen = false"
      @submitted="refreshTasks"
      @open-picker="openPicker"
      @toast="showToast"
    />

    <!-- Non-Blocking Task Detail Drawer -->
    <TaskDetailDrawer
      :task="detailTask"
      :busy="!!(detailTask && busyTaskIds[detailTask.id])"
      :organizing="!!(detailTask && organizingTaskIds[detailTask.id])"
      @close="detailTask = null"
      @jump-workbench="(cid) => jumpToWorkbench(cid, false)"
      @organize="organizeTaskFolder"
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
