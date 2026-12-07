<script setup>
import { ref, computed, watch, onMounted, onUnmounted } from 'vue'
import { api } from './api/client'
import FolderPickerModal from './components/FolderPickerModal.vue'
import DualTreePreview from './components/DualTreePreview.vue'
import PluginFormsExtra from './components/PluginFormsExtra.vue'
import PathCenterView from './components/PathCenterView.vue'
import ExtractCenterView from './components/ExtractCenterView.vue'
import { getPluginComponent } from './plugins/registry'
import PluginIcon from './components/PluginIcon.vue'
import ToggleSwitch from './components/ToggleSwitch.vue'

const TAB_TITLES = { tasks: '任务中心', import: '离线导入', extract: '解压中心', workbench: '整理工作台', plugins: '插件中心', logs: '运行日志' }
const CATEGORY_LABELS = { storage: '存储与连接', ingest: '采集与监控', extract: '压缩与解压', archive: '整理与归档', notify: '通知与接入' }
const STATUS_LABELS = { queued: '排队中', running: '进行中', paused: '待处理', done: '已完成', failed: '失败', canceled: '已取消' }
const BUNDLE_LABELS = {
  single_video: '单视频',
  multi_video: '多视频合集',
  optical_disc: '蓝光/DVD 原盘',
  gallery: '纯图集',
  photo_set: '写真套包',
  archive: '压缩包',
  mixed: '混合目录'
}

const tab = ref('tasks')
const theme = ref('light')
const health = ref({ version: 'v0.1.0', memory_mb: '--', p115_connected: false, cloud_root_cid: '', ocr_enabled: false, cookie_decrypt_error: false })
const loadError = ref('')
const initialLoading = ref(true)
const sseStatus = ref('connecting') // connected | reconnecting | offline
const plugins = ref([])
const pluginStatuses = ref({})
const extraFormRef = ref(null)
const pathCenterRef = ref(null)
const customPluginRef = ref(null)
const wbSessionKey = ref(0)
const pluginFilter = ref('all')
const pluginQuery = ref('')
const activePlugin = ref(null)
const rules = ref(null)
const p115Form = ref({ cookie: '', has_cookie: false, cloud_root_cid: '', cloud_root_name: '', offline_cid: '', offline_name: '', scan_depth: 3 })
const localMediaRoot = ref('/media')
const ocrForm = ref({ enabled: false, endpoint: 'http://loom-ocr:8080' })
const ocrPingStatus = ref('')
const previewInput = ref('')
const previewOutput = ref('')
const logs = ref([])
const logLevelFilter = ref('all') // all | archive | bark | extract_offline | warn_err
const logQuery = ref('')
const detailTask = ref(null)
const organizingTaskIds = ref({})
const tasks = ref([])
const magnetText = ref('')
const magnetTargetCid = ref('')
const magnetTargetName = ref('')
const submittingMagnet = ref(false)
const importDropOver = ref(false)
const importFileName = ref('')
const taskKindFilter = ref('') // '' | extract | offline
const taskStatFilter = ref('') // '' | active | attention | failed | completed
const taskQuery = ref('')
const taskPage = ref(1)
const taskPageSize = ref(20)
const confirmClearTasksOpen = ref(false)
const busyTaskIds = ref({})
const unpackForm = ref({ auto_extract_offline: true, output_date_dir: true, squash_root: true, original_action: 'archive', extract_output_cid: '', passwords: [] })
const passwordLines = ref('')
const stripPrefixLines = ref('')
const wbScanCid = ref('')
const wbScanName = ref('')
const wbOutputCid = ref('')
const wbOutputName = ref('')
const wbItems = ref([])
const wbOriginalSnapshot = ref([])
const dualTreeRef = ref(null)
const wbCanaryMode = ref(true)
const wbCanaryLimit = ref(10)
const wbCanaryPausedCount = ref(0)
const wbCanaryHadFailed = ref(false)
const wbPlanSummary = ref('')
const wbTruncateWarn = ref('')
const wbFailedIds = ref([])
const wbRollbackPlan = ref('')
const wbExecProgress = ref({ done: 0, total: 0 })
const exportDepth = ref(0)
const aiMenuOpen = ref(false)
const showRawCidInput = ref(false)
const gitPlanCfg = ref({ repo: 'zaiwuli/loom-plans', branch: 'main', plans_dir: 'plans', token: '', has_token: false })
const gitPlanFiles = ref([])
const gitModalOpen = ref(false)
const gitLoading = ref(false)
const gitPulling = ref(false)
let wbUidSeq = 1
function tagWbItems(list) {
  return (list || []).map((it) => ({ ...it, _uid: it._uid || `wb_${wbUidSeq++}` }))
}
const exportBusy = ref(false)
const wbErrors = ref([])
const wbScanning = ref(false)
const wbExecuting = ref(false)
const confirmExecOpen = ref(false)
const wbConfirmTrash = ref(false)
const wbRecomputing = ref(false)
const undoRuns = ref([])
const undoModalOpen = ref(false)
const undoBusyId = ref('')
const outputIdxStats = ref({ indexed_count: 0, updated_at: 0 })
const outputIdxSyncing = ref(false)
const cacheStatus = ref({ sevenzip_available: false, cache_mb: '0.0', cache_files: 0 })
const cacheClearing = ref(false)
const extractingPickcode = ref('')
const pwdModalItem = ref(null)
const pwdModalInput = ref('')
const cidNameMap = ref((() => {
  try { return JSON.parse(localStorage.getItem('loom_cid_names') || '{}') } catch { return {} }
})())
const cidResolving = new Set()

function rememberCIDName(cid, name) {
  const k = String(cid || '').trim()
  const v = String(name || '').trim()
  if (!k || !v) return
  if (cidNameMap.value[k] === v) return
  cidNameMap.value = { ...cidNameMap.value, [k]: v }
  try { localStorage.setItem('loom_cid_names', JSON.stringify(cidNameMap.value)) } catch {}
}

function resolveCIDNameLazy(cid) {
  const k = String(cid || '').trim()
  if (!k || k === '0' || cidNameMap.value[k] || cidResolving.has(k) || !health.value.p115_connected) return
  if (!/^[1-9]\d*$/.test(k)) return
  cidResolving.add(k)
  api(`/api/v1/p115/folders?cid=${encodeURIComponent(k)}`)
    .then((res) => {
      const segs = Array.isArray(res?.path) && res.path.length
        ? res.path
        : (Array.isArray(res?.breadcrumbs) ? res.breadcrumbs.filter((b) => b.cid !== '0').map((b) => b.name) : [])
      if (segs.length) rememberCIDName(k, segs[segs.length - 1])
    })
    .catch(() => {})
    .finally(() => { cidResolving.delete(k) })
}

function displayCIDName(cid, explicitName = '', fallback = '根目录（默认）') {
  const exp = String(explicitName || '').trim()
  const k = String(cid || '').trim()
  if (exp) {
    if (k) rememberCIDName(k, exp)
    return exp
  }
  if (!k) return fallback
  if (k === '0') return '115 根目录'
  if (cidNameMap.value[k]) return cidNameMap.value[k]
  resolveCIDNameLazy(k)
  return `目录 #${k}`
}

const toastMsg = ref('')
const iconMissing = ref(false)
const pickerOpen = ref(false)
const pickerTarget = ref(null)
const pickerOpts = ref({ mode: 'cloud_115', allowSwitch: true, initialCid: '', initialPath: '' })

let sse = null
let sseRetryTimer = null
let sseBackoffMs = 1500
let localLogSeq = 1
let taskReqSeq = 0
let taskRefreshTimer = null

let toastTimer = null
function showToast(msg) {
  toastMsg.value = msg
  if (toastTimer) clearTimeout(toastTimer)
  toastTimer = setTimeout(() => { toastMsg.value = ''; toastTimer = null }, 3200)
}

function updateThemeColorMeta(t) {
  const meta = document.querySelector('meta[name="theme-color"]')
  if (meta) meta.setAttribute('content', t === 'dark' ? '#0D1117' : '#F4F6FA')
}

function toggleTheme() {
  theme.value = theme.value === 'dark' ? 'light' : 'dark'
  document.documentElement.setAttribute('data-theme', theme.value)
  updateThemeColorMeta(theme.value)
  try { localStorage.setItem('loom_theme', theme.value) } catch {}
}

function switchTab(next) {
  tab.value = next
  activePlugin.value = null
  try { history.replaceState(null, '', `#${next}`) } catch {}
}

async function copyText(text, okMsg = '已复制命令') {
  try {
    await navigator.clipboard.writeText(text)
    showToast(okMsg)
  } catch {
    showToast('复制失败，请手动长按复制')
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
  if (results[0].status === 'fulfilled') health.value = results[0].value
  if (results[1].status === 'fulfilled') { plugins.value = results[1].value.plugins || []; pluginStatuses.value = results[1].value.statuses || {} }
  if (results[2].status === 'fulfilled') {
    rules.value = results[2].value.rules
    stripPrefixLines.value = (rules.value?.strip_prefixes || []).join('\n')
  }
  if (results[3].status === 'fulfilled') {
    const p115 = results[3].value
    p115Form.value = { cookie: '', has_cookie: !!p115.has_cookie, cloud_root_cid: p115.cloud_root_cid || '', cloud_root_name: p115.cloud_root_name || '', offline_cid: p115.offline_cid || '', offline_name: p115.offline_name || '', scan_depth: p115.scan_depth || 3 }
    if (p115.cloud_root_cid && p115.cloud_root_name) rememberCIDName(p115.cloud_root_cid, p115.cloud_root_name)
    if (p115.offline_cid && p115.offline_name) rememberCIDName(p115.offline_cid, p115.offline_name)
    if (p115.offline_cid && !magnetTargetCid.value) { magnetTargetCid.value = p115.offline_cid; magnetTargetName.value = p115.offline_name || '离线下载' }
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
      passwords: u.passwords || []
    }
    passwordLines.value = (unpackForm.value.passwords || []).join('\n')
    if (u.extract_output_cid && !wbScanCid.value) {
      wbScanCid.value = u.extract_output_cid
      wbScanName.value = '解压输出'
    }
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
    if (!wbItems.value.length) {
      const sRes = await api('/api/v1/workbench/snapshot')
      if (sRes.has_snapshot && Array.isArray(sRes.items) && sRes.items.length) {
        wbItems.value = tagWbItems(sRes.items)
        wbOriginalSnapshot.value = JSON.parse(JSON.stringify(wbItems.value))
        wbSessionKey.value++
      }
    }
  } catch {}
}

async function recomputeWorkbench() {
  if (wbRecomputing.value) return
  wbRecomputing.value = true
  try {
    const res = await api('/api/v1/workbench/recompute', { method: 'POST' })
    wbItems.value = tagWbItems(res.items)
    wbOriginalSnapshot.value = JSON.parse(JSON.stringify(wbItems.value))
    wbSessionKey.value++
    showToast(`零请求重算完成（共 ${wbItems.value.length} 项）`)
  } catch (e) { showToast(e.message) }
  finally { wbRecomputing.value = false }
}

async function rollbackUndoRun(id) {
  if (undoBusyId.value) return
  undoBusyId.value = id
  try {
    const res = await api(`/api/v1/workbench/undo-runs/${id}/rollback`, { method: 'POST', timeoutMs: 120000 })
    showToast(`撤回完成：已还原 ${res.restored || 0} 项，失败 ${res.failed || 0} 项`)
    await loadV2Meta()
  } catch (e) { showToast(e.message) }
  finally { undoBusyId.value = '' }
}

async function syncOutputIndex() {
  if (outputIdxSyncing.value) return
  outputIdxSyncing.value = true
  try {
    const res = await api('/api/v1/output-index/sync', { method: 'POST', timeoutMs: 120000 })
    outputIdxStats.value = res
    showToast(`归档分类库指纹索引同步完成（已收录 ${res.indexed_count || 0} 条 SHA1）`)
  } catch (e) { showToast(e.message) }
  finally { outputIdxSyncing.value = false }
}

async function clearLocalCache() {
  if (cacheClearing.value) return
  cacheClearing.value = true
  try {
    const res = await api('/api/v1/maintenance/cache/clear', { method: 'POST' })
    showToast(`已清理本地临时缓存（${res.removed || 0} 项）`)
    await loadV2Meta()
  } catch (e) { showToast(e.message) }
  finally { cacheClearing.value = false }
}

async function triggerLocalExtract(item) {
  if (!item.pickcode) return
  try {
    await api('/api/v1/extract/local', {
      method: 'POST',
      body: { pickcode: item.pickcode, file_name: item.original_name || '' }
    })
    showToast(`已启动本地 7z 流式兜底解压，可在「任务中心」查看进度`)
    scheduleRefreshTasks()
  } catch (e) { showToast(e.message) }
}

function syncFromHash() {
  const h = location.hash
  const pm = h.match(/^#plugin\/([a-z0-9_]+)$/i)
  if (pm) {
    const found = plugins.value.find((x) => x.id === pm[1] && x.ready)
    if (found) {
      tab.value = 'plugins'
      activePlugin.value = found
      return
    }
  }
  const tm = h.match(/^#(tasks|import|extract|workbench|plugins|logs)$/i)
  if (tm) {
    tab.value = tm[1].toLowerCase()
    activePlugin.value = null
  }
}

const readyPlugins = computed(() => {
  const q = pluginQuery.value.trim().toLowerCase()
  return plugins.value.filter((p) => {
    if (!p.ready) return false
    if (pluginFilter.value === 'core' && !p.core) return false
    if (!['all', 'core'].includes(pluginFilter.value) && p.category !== pluginFilter.value) return false
    return !q || p.name.toLowerCase().includes(q) || p.desc.toLowerCase().includes(q)
  })
})

const LOG_TOPIC_LABELS = {
  bark: 'Bark 联动',
  archive: '目录整理',
  workbench: '目录整理',
  folding: '日期折叠',
  extract: '解压任务',
  local: '本地解压',
  offline: '离线任务',
  tasks: '任务调度',
  p115: '115 网盘',
  settings: '系统设置',
  plugins: '插件配置'
}

function logTopicLabel(topic) {
  return LOG_TOPIC_LABELS[String(topic || '').toLowerCase()] || topic || '系统事件'
}

function logTopicBadgeClass(topic) {
  const t = String(topic || '').toLowerCase()
  if (t === 'bark') return 'bg-indigo-500/10 text-indigo-700 dark:text-indigo-300'
  if (t === 'archive' || t === 'workbench' || t === 'folding') return 'bg-blue-500/10 text-blue-700 dark:text-blue-300'
  if (t === 'extract' || t === 'local') return 'bg-violet-500/10 text-violet-700 dark:text-violet-300'
  if (t === 'offline' || t === 'tasks') return 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'
  return 'bg-subtle text-ink-secondary'
}

const filteredLogs = computed(() => {
  const q = logQuery.value.trim().toLowerCase()
  const f = logLevelFilter.value
  return logs.value.filter((l) => {
    const topic = String(l.topic || '').toLowerCase()
    if (f === 'warn_err' && l.level !== 'error' && l.level !== 'warn') return false
    if (f === 'archive' && !['archive', 'workbench', 'folding'].includes(topic)) return false
    if (f === 'bark' && topic !== 'bark') return false
    if (f === 'extract_offline' && !['extract', 'local', 'offline', 'tasks', 'p115'].includes(topic)) return false
    if (!q) return true
    return (l.message || '').toLowerCase().includes(q) || topic.includes(q)
  })
})

const readyPluginsCount = computed(() => plugins.value.filter((p) => p.ready).length)
function pluginCategoryCount(cat) {
  if (cat === 'all') return readyPluginsCount.value
  return plugins.value.filter((p) => p.ready && p.category === cat).length
}

const taskStats = computed(() => {
  let active = 0, attention = 0, failed = 0, completed = 0
  for (const t of tasks.value) {
    if (t.status === 'running' || t.status === 'queued') active++
    else if (t.status === 'paused') attention++
    else if (t.status === 'failed') failed++
    else if (t.status === 'done') completed++
  }
  return { active, attention, failed, completed }
})

const filteredTasks = computed(() => {
  const q = taskQuery.value.trim().toLowerCase()
  return tasks.value.filter((t) => {
    if (taskKindFilter.value === 'extract' && t.kind !== 'extract') return false
    if (taskKindFilter.value === 'offline' && (t.kind === 'extract' || t.kind === 'archive')) return false
    if (taskStatFilter.value === 'active' && t.status !== 'running' && t.status !== 'queued') return false
    if (taskStatFilter.value === 'attention' && t.status !== 'paused') return false
    if (taskStatFilter.value === 'failed' && t.status !== 'failed') return false
    if (taskStatFilter.value === 'completed' && t.status !== 'done') return false
    if (q) {
      const hit = (t.title || '').toLowerCase().includes(q) || (t.detail || '').toLowerCase().includes(q)
      if (!hit) return false
    }
    return true
  })
})

const taskTotalPages = computed(() => Math.max(1, Math.ceil(filteredTasks.value.length / (Number(taskPageSize.value) || 20))))
watch(taskTotalPages, (tp) => { if (taskPage.value > tp) taskPage.value = tp })
const pagedTasks = computed(() => {
  const size = Number(taskPageSize.value) || 20
  const page = Math.min(Math.max(1, taskPage.value), taskTotalPages.value)
  return filteredTasks.value.slice((page - 1) * size, page * size)
})

function setTaskStatFilter(val) {
  taskStatFilter.value = taskStatFilter.value === val ? '' : val
  taskPage.value = 1
}

function formatTimeShort(ts) {
  if (!ts) return '--'
  const d = new Date(ts * 1000)
  return d.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
}

async function retryAllFailedTasks() {
  try {
    const res = await api('/api/v1/tasks/retry-failed', { method: 'POST', timeoutMs: 60000 })
    showToast(`重试完成：重新提交 ${res.retried || 0} 条，仍失败 ${res.failed || 0} 条`)
    await refreshTasks()
  } catch (e) { showToast(e.message) }
}

async function clearTasks(scope) {
  confirmClearTasksOpen.value = false
  try {
    const res = await api('/api/v1/tasks/clear', { method: 'POST', body: { scope } })
    showToast(`已清理 ${res.deleted || 0} 条任务记录`)
    await refreshTasks()
  } catch (e) { showToast(e.message) }
}

async function clearServerLogs() {
  try {
    await api('/api/v1/logs/clear', { method: 'POST' })
    logs.value = []
    showToast('已清空运行日志')
  } catch (e) { showToast(e.message) }
}

async function handleImportFile(file) {
  if (!file) return
  const lower = file.name.toLowerCase()
  importFileName.value = file.name
  try {
    if (lower.endsWith('.torrent')) {
      const fd = new FormData()
      fd.append('file', file)
      const resp = await fetch('/api/v1/tasks/torrent', { method: 'POST', body: fd })
      const data = await resp.json()
      if (!resp.ok) throw new Error(data.error || '解析种子失败')
      magnetText.value = magnetText.value.trim() ? `${magnetText.value.trim()}\n${data.magnet}` : data.magnet
      showToast(`种子已转为磁链：${data.name || data.info_hash}`)
    } else {
      const txt = await file.text()
      magnetText.value = magnetText.value.trim() ? `${magnetText.value.trim()}\n${txt.trim()}` : txt.trim()
      showToast(`已载入文本文件：${file.name}`)
    }
  } catch (e) {
    showToast(e.message)
  }
}

function onImportFileChange(ev) {
  const f = ev.target.files?.[0]
  ev.target.value = ''
  if (f) handleImportFile(f)
}

function onImportDragLeave(ev) {
  if (!ev.currentTarget.contains(ev.relatedTarget)) importDropOver.value = false
}

function onImportDrop(ev) {
  importDropOver.value = false
  const f = ev.dataTransfer?.files?.[0]
  if (f) handleImportFile(f)
}

async function saveRulesPayload(nextRules, okMsg = '规则已保存') {
  try {
    const res = await api('/api/v1/rules', { method: 'PUT', body: nextRules })
    rules.value = res.rules || nextRules
    showToast(okMsg)
  } catch (e) { showToast(e.message) }
}

const initDirsBusy = ref(false)
async function onPathsCenterSaved(savedPaths) {
  if (savedPaths?.p115?.offline_cid) {
    magnetTargetCid.value = savedPaths.p115.offline_cid
    magnetTargetName.value = savedPaths.p115.offline_name || ''
  }
  if (savedPaths?.unpack?.extract_output_cid) {
    wbScanCid.value = savedPaths.unpack.extract_output_cid
    wbScanName.value = savedPaths.unpack.extract_output_name || ''
  }
  if (savedPaths?.archive?.default_output_root_cid) {
    wbOutputCid.value = savedPaths.archive.default_output_root_cid
    wbOutputName.value = ''
  }
  if (savedPaths?.local?.media_root) {
    localMediaRoot.value = savedPaths.local.media_root
  }
  await loadAll(false)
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
    if (res.offline_cid) {
      rememberCIDName(res.offline_cid, '离线下载')
      if (!magnetTargetCid.value) {
        magnetTargetCid.value = res.offline_cid
        magnetTargetName.value = '离线下载'
      }
    }
    if (res.extract_cid) {
      rememberCIDName(res.extract_cid, '解压输出')
      if (!unpackForm.value.extract_output_cid) unpackForm.value.extract_output_cid = res.extract_cid
      if (!wbScanCid.value) {
        wbScanCid.value = res.extract_cid
        wbScanName.value = '解压输出'
      }
    }
    if (res.archive_cid) rememberCIDName(res.archive_cid, '归档区')
    await loadAll(false)
    pathCenterRef.value?.refresh?.()
    showToast('已创建「离线下载 / 解压输出 / 归档区」，解压输出与日期折叠已自动关联')
  } catch (e) { showToast(e.message) }
  finally { initDirsBusy.value = false }
}

const PLUGIN_STATUS_STYLES = {
  active: { pill: 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 ring-emerald-500/30 font-semibold', dot: 'bg-emerald-500' },
  idle:   { pill: 'bg-accent/12 text-accent ring-accent/25 font-medium', dot: 'bg-accent' },
  warn:   { pill: 'bg-amber-500/15 text-amber-700 dark:text-amber-300 ring-amber-500/30 font-semibold', dot: 'bg-amber-500' },
  off:    { pill: 'bg-slate-500/10 text-ink-muted ring-slate-500/20 font-medium', dot: 'bg-slate-400' }
}

function getPluginStatus(pl) {
  const id = pl?.id || ''
  if (id === 'cloud115') {
    if (health.value.cookie_decrypt_error) return { state: 'warn', label: 'Cookie 解密失败' }
    return health.value.p115_connected ? { state: 'active', label: '115 已连接' } : { state: 'warn', label: '未连接' }
  }
  if (id === 'storage') {
    return rules.value?.default_output_root_cid ? { state: 'active', label: '已设分类库' } : { state: 'idle', label: '待选分类库' }
  }
  if (id === 'unpack') {
    return unpackForm.value.output_date_dir ? { state: 'active', label: '按日期输出' } : { state: 'idle', label: '直接输出' }
  }
  if (id === 'passwords') {
    const n = (unpackForm.value.passwords || []).length
    return n > 0 ? { state: 'active', label: `${n} 条密码` } : { state: 'off', label: '暂无密码' }
  }
  if (id === 'ocr') {
    return ocrForm.value.enabled ? { state: 'active', label: '已启用' } : { state: 'off', label: '未启用' }
  }
  if (id === 'categories') {
    const n = (rules.value?.categories || []).filter((c) => c.enabled).length
    return { state: 'active', label: `已启 ${n} 条` }
  }
  if (id === 'naming') {
    const n = (rules.value?.strip_prefixes || []).length
    return { state: 'active', label: `${n} 个词条` }
  }
  if (id === 'regex_rules') {
    const n = (rules.value?.clean_options?.regex_rules || []).filter((r) => r.enabled).length
    return { state: 'active', label: `${n} 条启用` }
  }
  if (id === 'year_rules') {
    return { state: 'idle', label: `早于 ${rules.value?.delete_before_year || 2020}` }
  }
  if (id === 'junk') {
    return { state: 'active', label: `<${rules.value?.small_video_mb ?? 100}MB` }
  }
  if (id === 'ai') {
    return gitPlanCfg.value.repo ? { state: 'active', label: gitPlanCfg.value.repo.split('/').pop() } : { state: 'idle', label: 'LOOM1 就绪' }
  }
  if (id === 'media_exts') {
    const me = rules.value?.media_extensions || {}
    const cnt = (me.video?.length || 0) + (me.image?.length || 0) + (me.archive?.length || 0)
    return cnt > 0 ? { state: 'active', label: `${cnt} 种格式` } : { state: 'idle', label: '默认白名单' }
  }
  if (pluginStatuses.value[id]) return pluginStatuses.value[id]
  return { state: 'idle', label: '已就绪' }
}

const corePlugins = computed(() => readyPlugins.value.filter((p) => p.core))
const groupedExtraPlugins = computed(() => {
  const order = ['storage', 'ingest', 'extract', 'archive', 'notify']
  return order
    .map((cat) => ({ cat, label: CATEGORY_LABELS[cat], items: readyPlugins.value.filter((p) => !p.core && p.category === cat) }))
    .filter((g) => g.items.length > 0)
})
const showGroupedPlugins = computed(() => pluginFilter.value === 'all' && !pluginQuery.value.trim())

const selectedWbCount = computed(() => wbItems.value.filter((x) => x.selected && x.fid).length)
const wbUnmatchedCount = computed(() => wbItems.value.filter((x) => !x.fid).length)
const wbCollisionCount = computed(() => dualTreeRef.value?.collisionCount || 0)
const wbExecStats = computed(() => {
  const outRoot = (wbOutputCid.value || rules.value?.default_output_root_cid || '').trim()
  let moveCount = 0
  let renameOnlyCount = 0
  let trashCount = 0
  const dirs = new Set()
  for (const it of wbItems.value) {
    if (!it.selected || !it.fid || it.locked) continue
    if (it.action_type === 'trash') {
      trashCount++
      continue
    }
    const sub = String(it.target_subdir || '').replace(/^\/+|\/+$/g, '')
    if (sub) dirs.add(sub)
    const willMove = !!sub || (outRoot && outRoot !== (it.source_cid || wbScanCid.value || ''))
    if (willMove) moveCount++
    else if ((it.proposed_name || '').trim() && it.proposed_name !== it.original_name) renameOnlyCount++
  }
  return { moveCount, renameOnlyCount, trashCount, newDirCount: dirs.size, hasOutputRoot: !!outRoot }
})

function openPluginById(id) {
  const found = plugins.value.find((p) => p.id === id)
  if (found) {
    tab.value = 'plugins'
    openPlugin(found)
  }
}

function openPlugin(p) {
  if (!p.ready) return
  activePlugin.value = p
  ocrPingStatus.value = ''
  try { history.pushState({ plugin: p.id }, '', `#plugin/${p.id}`) } catch {}
}

function closePlugin() {
  activePlugin.value = null
  try { history.replaceState(null, '', `#${tab.value}`) } catch {}
  loadAll(false)
}

async function saveP115() {
  try {
    await api('/api/v1/settings/p115', { method: 'PUT', body: p115Form.value })
    showToast('115 网盘连接已保存')
    await loadAll(false)
  } catch (e) { showToast(e.message) }
}

async function saveOCR() {
  try {
    const res = await api('/api/v1/settings/ocr', { method: 'PUT', body: ocrForm.value })
    ocrForm.value = res.ocr || ocrForm.value
    showToast('OCR 服务配置已保存')
    await loadAll(false)
  } catch (e) { showToast(e.message) }
}

async function pingOCR() {
  ocrPingStatus.value = '正在检测连通性...'
  try {
    const res = await api('/api/v1/ocr/ping', { method: 'POST', body: { endpoint: ocrForm.value.endpoint } })
    ocrPingStatus.value = res.ok
      ? `连接正常（模型状态：${res.model_loaded ? '已加载' : '待机按需加载'}）`
      : '返回异常'
  } catch (e) {
    ocrPingStatus.value = '连接失败：' + e.message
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
  } catch (e) { showToast(e.message) }
}

async function saveRules() {
  try {
    if (activePlugin.value?.id === 'naming' && rules.value) {
      rules.value.strip_prefixes = stripPrefixLines.value.split(/\r?\n/).map((x) => x.trim()).filter(Boolean)
    }
    const res = await api('/api/v1/rules', { method: 'PUT', body: rules.value })
    rules.value = res.rules
    showToast('规则配置已保存')
  } catch (e) { showToast(e.message) }
}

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

async function submitMagnets() {
  if (!magnetText.value.trim() || submittingMagnet.value) return
  submittingMagnet.value = true
  try {
    const res = await api('/api/v1/tasks/magnet', {
      method: 'POST',
      body: { text: magnetText.value, target_cid: magnetTargetCid.value }
    })
    magnetText.value = ''
    importFileName.value = ''
    showToast(`已导入 ${res.created} 条（提交 115：${res.submitted}，去重跳过：${res.skipped}）`)
    await refreshTasks()
    if (tab.value === 'import') switchTab('tasks')
  } catch (e) {
    showToast(e.message)
  } finally {
    submittingMagnet.value = false
  }
}

async function resumeTask(id) {
  if (busyTaskIds.value[id]) return
  busyTaskIds.value = { ...busyTaskIds.value, [id]: true }
  try {
    await api(`/api/v1/tasks/${id}/resume`, { method: 'POST' })
    showToast(`任务 #${id} 已续跑提交`)
    await refreshTasks()
  } catch (e) { showToast(e.message) }
  finally {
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
  } catch (e) { showToast(e.message) }
  finally {
    const next = { ...busyTaskIds.value }
    delete next[id]
    busyTaskIds.value = next
  }
}

function jumpToWorkbench(targetCid) {
  wbScanCid.value = targetCid || ''
  wbScanName.value = ''
  switchTab('workbench')
  scanWorkbench()
}

function isValidCloudCID(cid) {
  return /^[1-9]\d*$/.test(String(cid || '').trim())
}

async function organizeTaskFolder(t) {
  const cid = String(t?.target_cid || '').trim()
  if (!isValidCloudCID(cid) || organizingTaskIds.value[t.id]) return
  organizingTaskIds.value = { ...organizingTaskIds.value, [t.id]: true }
  try {
    const scanRes = await api('/api/v1/workbench/scan', { method: 'POST', body: { cid }, timeoutMs: 60000 })
    const allSelected = (scanRes.items || []).filter((it) => it.selected && it.fid)
    const items = allSelected.filter((it) => it.action_type !== 'trash')
    const skippedTrash = allSelected.length - items.length
    if (!items.length) {
      showToast(skippedTrash > 0 ? `该目录仅含 ${skippedTrash} 项待清理垃圾文件，请到「整理工作台」确认删除` : '该目录暂无需要整理的待处理文件')
      return
    }
    const outCid = wbOutputCid.value || rules.value?.default_output_root_cid || ''
    let okCnt = 0
    let failCnt = 0
    for (let i = 0; i < items.length; i += 50) {
      const chunk = items.slice(i, i + 50)
      const execRes = await api('/api/v1/workbench/execute', {
        method: 'POST',
        body: {
          source_cid: cid,
          output_cid: outCid,
          canary: false,
          confirm_trash: false,
          items: chunk
        },
        timeoutMs: 120000
      })
      okCnt += execRes.succeeded || 0
      failCnt += execRes.failed || 0
    }
    const trashHint = skippedTrash > 0 ? `（另有 ${skippedTrash} 项垃圾文件未自动删除，可在工作台确认）` : ''
    if (failCnt > 0) {
      showToast(`目录整理部分完成：成功 ${okCnt} 项，失败 ${failCnt} 项${trashHint}`)
    } else {
      showToast(`已直接整理该目录：共归档 ${okCnt} 项${trashHint}`)
    }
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

const TASK_STAGE_LABELS = {
  offline_submit: '离线提交',
  offline_poll: '离线下载中',
  extract: '压缩包解压',
  archive: '归档整理',
  done: '流程完成'
}

function taskKindLabel(t) {
  if (t?.kind === 'extract') return '解压任务'
  if (t?.kind === 'archive') return '整理任务'
  return '离线任务'
}

function taskStageLabel(t) {
  return TASK_STAGE_LABELS[t?.stage] || t?.stage || '--'
}

async function scanWorkbench() {
  if (wbScanning.value) return
  wbScanning.value = true
  wbErrors.value = []
  wbFailedIds.value = []
  wbPlanSummary.value = ''
  wbTruncateWarn.value = ''
  try {
    const res = await api('/api/v1/workbench/scan', { method: 'POST', body: { cid: wbScanCid.value }, timeoutMs: 60000 })
    wbItems.value = tagWbItems(res.items)
    wbOriginalSnapshot.value = JSON.parse(JSON.stringify(wbItems.value))
    wbSessionKey.value++
    wbCanaryPausedCount.value = 0
    wbCanaryHadFailed.value = false
    showToast(`扫描完成，共 ${wbItems.value.length} 项`)
  } catch (e) { showToast(e.message) }
  finally { wbScanning.value = false }
}

function setAllWbSelected(flag) {
  for (const it of wbItems.value) {
    if (flag && !it.fid) continue
    it.selected = flag
  }
}

function resetWorkbenchPlan() {
  wbItems.value = JSON.parse(JSON.stringify(wbOriginalSnapshot.value || []))
  wbFailedIds.value = []
  showToast('已重置为初始整理方案')
}

function downloadTextFile(filename, content) {
  const blob = new Blob([content], { type: 'text/plain;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

function downloadRollbackPlan() {
  if (!wbRollbackPlan.value) return
  const ts = new Date().toISOString().replace(/[-:]/g, '').replace(/T/g, '').slice(0, 14)
  downloadTextFile(`rollback_${ts}.loom.plan`, wbRollbackPlan.value)
  showToast('已导出回滚方案，重新导入即可恢复本批文件')
}

async function export115Tree() {
  if (exportBusy.value) return
  exportBusy.value = true
  wbTruncateWarn.value = ''
  const depth = Number(exportDepth.value)
  const isCloudFull = Number.isNaN(depth) || depth === 0
  try {
    const res = await api('/api/v1/plans/export-115', {
      method: 'POST',
      body: {
        cid: wbScanCid.value || p115Form.value.cloud_root_cid || '0',
        max_depth: isCloudFull ? 0 : depth,
        mode: isCloudFull ? 'cloud_full' : 'walk'
      },
      timeoutMs: isCloudFull ? 150000 : 90000
    })
    downloadTextFile(res.filename || 'loom.loom.tree', res.encoded)
    if (res.truncated && res.truncate_reason) {
      wbTruncateWarn.value = res.truncate_reason
      showToast(`已导出 ${res.count} 项（已触发目录上限截断，请看页面提示）`)
    } else if (res.mode === 'cloud_full') {
      showToast(`已通过 115 云端导出全部层级目录清单（共 ${res.count} 项）`)
    } else {
      showToast(`已导出脱敏目录清单（共 ${res.count} 项）`)
    }
  } catch (e) { showToast(e.message) }
  finally { exportBusy.value = false }
}

async function onUploadTxtEncode(ev) {
  const file = ev.target.files?.[0]
  ev.target.value = ''
  if (!file) return
  try {
    const buf = await file.arrayBuffer()
    const bytes = new Uint8Array(buf)
    let encoding = 'utf-8'
    if (bytes.length >= 2 && bytes[0] === 0xFF && bytes[1] === 0xFE) encoding = 'utf-16le'
    else if (bytes.length >= 2 && bytes[0] === 0xFE && bytes[1] === 0xFF) encoding = 'utf-16be'
    const text = new TextDecoder(encoding).decode(buf)
    const res = await api('/api/v1/plans/encode-txt', {
      method: 'POST',
      body: { text, root_cid: wbScanCid.value || '' }
    })
    downloadTextFile(res.filename || 'tree.loom.tree', res.encoded)
    showToast(`外部目录树已转码导出（共 ${res.count} 项）`)
  } catch (e) { showToast(e.message) }
}

function applyImportedPlanResponse(res, label) {
  wbItems.value = tagWbItems(res.items)
  wbOriginalSnapshot.value = JSON.parse(JSON.stringify(wbItems.value))
  wbSessionKey.value++
  if (res.source_cid && res.source_cid !== wbScanCid.value) {
    wbScanCid.value = res.source_cid
    wbScanName.value = ''
  }
  wbPlanSummary.value = res.summary || ''
  wbTruncateWarn.value = res.truncated ? (res.truncate_reason || '方案内容因安全上限被截断') : ''
  wbErrors.value = []
  wbFailedIds.value = []
  wbRollbackPlan.value = ''
  wbCanaryPausedCount.value = 0
  wbCanaryHadFailed.value = false
  aiMenuOpen.value = false
  const unmatched = res.unmatched_count || 0
  showToast(unmatched > 0 ? `${label}（共 ${wbItems.value.length} 项，${unmatched} 项未匹配已跳过）` : `${label}（共 ${wbItems.value.length} 项）`)
}

async function onUploadPlanFile(ev) {
  const file = ev.target.files?.[0]
  ev.target.value = ''
  if (!file) return
  try {
    const payload = await file.text()
    const res = await api('/api/v1/plans/import', {
      method: 'POST',
      body: { payload, root_cid: wbScanCid.value || '' },
      timeoutMs: 60000
    })
    applyImportedPlanResponse(res, '已导入执行方案')
  } catch (e) { showToast(e.message) }
}

async function openGitPlanModal() {
  gitModalOpen.value = true
  await loadGitPlanList()
}

async function saveGitPlanCfg() {
  try {
    const res = await api('/api/v1/settings/gitplan', { method: 'PUT', body: gitPlanCfg.value })
    if (res.config) gitPlanCfg.value = { ...res.config, token: '' }
    else gitPlanCfg.value.token = ''
    showToast('Git 仓库配置已保存')
    if (gitModalOpen.value) await loadGitPlanList()
  } catch (e) { showToast(e.message) }
}

async function loadGitPlanList() {
  gitLoading.value = true
  try {
    const res = await api('/api/v1/plans/git-list')
    gitPlanFiles.value = res.files || []
  } catch (e) {
    gitPlanFiles.value = []
    showToast(e.message)
  } finally { gitLoading.value = false }
}

async function pullGitPlan(filePath) {
  gitPulling.value = true
  try {
    const res = await api('/api/v1/plans/git-pull', {
      method: 'POST',
      body: { path: filePath, root_cid: wbScanCid.value || '' },
      timeoutMs: 60000
    })
    gitModalOpen.value = false
    applyImportedPlanResponse(res, '已从 Git 拉取方案')
  } catch (e) { showToast(e.message) }
  finally { gitPulling.value = false }
}

function applyMovedCidUpdates(updates) {
  if (!updates) return
  for (const it of wbItems.value) {
    if (it.fid && updates[it.fid]) {
      it.source_cid = updates[it.fid]
    }
  }
}

async function executeWorkbench(runCanary = wbCanaryMode.value, retryFailedOnly = false) {
  confirmExecOpen.value = false
  if (wbCollisionCount.value > 0) {
    showToast('存在目标重名冲突，请先点击「定位冲突项」修正')
    return
  }
  const failedFilter = new Set(wbFailedIds.value)
  const selected = wbItems.value.filter((x) => x.selected && x.fid && (!retryFailedOnly || failedFilter.has(x.fid)))
  if (!selected.length || wbExecuting.value) return
  wbExecuting.value = true
  wbErrors.value = []
  wbExecProgress.value = { done: 0, total: runCanary ? Math.min(selected.length, wbCanaryLimit.value) : selected.length }

  const srcRoot = wbScanCid.value || p115Form.value.cloud_root_cid || '0'
  try {
    if (runCanary && selected.length > wbCanaryLimit.value) {
      const res = await api('/api/v1/workbench/execute', {
        method: 'POST',
        body: {
          source_cid: srcRoot,
          output_cid: wbOutputCid.value,
          canary: true,
          canary_limit: wbCanaryLimit.value,
          confirm_trash: wbConfirmTrash.value,
          items: selected
        },
        timeoutMs: 120000
      })
      applyMovedCidUpdates(res.moved_cid_updates)
      const doneSet = new Set(res.done_ids || [])
      wbItems.value = wbItems.value.filter((it) => !doneSet.has(it.fid))
      wbOriginalSnapshot.value = wbOriginalSnapshot.value.filter((it) => !doneSet.has(it.fid))
      wbErrors.value = res.errors || []
      wbFailedIds.value = res.failed_ids || []
      if (res.rollback_plan) wbRollbackPlan.value = res.rollback_plan
      wbCanaryPausedCount.value = wbItems.value.filter((x) => x.selected && x.fid).length
      wbCanaryHadFailed.value = (res.failed || 0) > 0
      showToast(`第 1 批试跑完成（成功 ${res.succeeded} / 失败 ${res.failed}），核对后可继续余下 ${wbCanaryPausedCount.value} 项`)
      return
    }

    // Client-side chunked loop (50 items per request) prevents 120s timeout and shows live progress.
    const chunkSize = 50
    let totalSucceeded = 0
    let totalFailed = 0
    const allErrors = []
    const allFailedIds = []
    for (let i = 0; i < selected.length; i += chunkSize) {
      const chunk = selected.slice(i, i + chunkSize)
      const res = await api('/api/v1/workbench/execute', {
        method: 'POST',
        body: {
          source_cid: srcRoot,
          output_cid: wbOutputCid.value,
          canary: false,
          confirm_trash: wbConfirmTrash.value,
          items: chunk
        },
        timeoutMs: 120000
      })
      applyMovedCidUpdates(res.moved_cid_updates)
      const doneSet = new Set(res.done_ids || [])
      wbItems.value = wbItems.value.filter((it) => !doneSet.has(it.fid))
      wbOriginalSnapshot.value = wbOriginalSnapshot.value.filter((it) => !doneSet.has(it.fid))
      totalSucceeded += res.succeeded || 0
      totalFailed += res.failed || 0
      if (res.errors?.length) allErrors.push(...res.errors)
      if (res.failed_ids?.length) allFailedIds.push(...res.failed_ids)
      if (res.rollback_plan) wbRollbackPlan.value = res.rollback_plan
      wbExecProgress.value = { done: Math.min(i + chunk.length, selected.length), total: selected.length }
    }
    wbErrors.value = allErrors
    wbFailedIds.value = allFailedIds
    wbCanaryPausedCount.value = 0
    wbCanaryHadFailed.value = false
    if (totalFailed > 0) {
      showToast(`归档部分完成：成功 ${totalSucceeded}，失败 ${totalFailed}（已标红失败项可直接重试）`)
    } else {
      showToast(`归档全部完成：共成功 ${totalSucceeded} 项`)
      if (wbItems.value.length === 0) await scanWorkbench()
    }
  } catch (e) {
    wbErrors.value = [...wbErrors.value, e.message]
    showToast(e.message)
  } finally {
    wbExecuting.value = false
    wbExecProgress.value = { done: 0, total: 0 }
    loadV2Meta()
  }
}

async function triggerCloudExtract(item, pwd = '') {
  if (!item.pickcode) { showToast('缺少文件提取码'); return }
  if (extractingPickcode.value) return
  extractingPickcode.value = item.pickcode
  try {
    await api('/api/v1/extract/cloud', {
      method: 'POST',
      body: { pickcode: item.pickcode, output_cid: unpackForm.value.extract_output_cid || item.source_cid || '0', password: pwd, file_name: item.original_name || '', fid: item.fid || '', source_cid: item.source_cid || '' },
      timeoutMs: 35000
    })
    pwdModalItem.value = null
    pwdModalInput.value = ''
    showToast(`已提交 115 云端解压，可在「任务中心」查看进度`)
    scheduleRefreshTasks()
  } catch (e) {
    if (String(e.message || '').includes('密码')) {
      pwdModalItem.value = item
      pwdModalInput.value = pwd
      return
    }
    showToast(e.message)
  } finally {
    extractingPickcode.value = ''
  }
}

const selectedCatId = ref('')
const namingBatchMode = ref(false)
const newNamingWord = ref('')

const namingWordsList = computed(() =>
  stripPrefixLines.value.split(/\r?\n/).map((x) => x.trim()).filter(Boolean)
)

const sortedCategories = computed(() => {
  const list = rules.value?.categories || []
  return [...list].sort((a, b) => (Number(a.priority) || 50) - (Number(b.priority) || 50))
})

const selectedCategory = computed(() => {
  const list = sortedCategories.value
  if (!list.length) return null
  return list.find((c) => c.id === selectedCatId.value) || list[0]
})

function addNamingWords() {
  const incoming = newNamingWord.value.split(/[,，\n]+/).map((s) => s.trim()).filter(Boolean)
  if (!incoming.length) return
  const cur = [...namingWordsList.value]
  for (const w of incoming) {
    if (!cur.includes(w)) cur.push(w)
  }
  stripPrefixLines.value = cur.join('\n')
  newNamingWord.value = ''
}

function removeNamingWord(idx) {
  const cur = [...namingWordsList.value]
  cur.splice(idx, 1)
  stripPrefixLines.value = cur.join('\n')
}

const CATEGORY_MODE_LABELS = {
  junk: '广告垃圾清理',
  quarantine: '旧资源隔离',
  keyword_sub: '关键词 / 子分类',
  archive: '压缩包分类',
  date_tree: '按年月分目录',
  fallback: '兜底归档'
}

function categoryModeLabel(mode) {
  return CATEGORY_MODE_LABELS[mode] || mode || '关键词 / 子分类'
}

function isSystemFixedCategory(c) {
  return !!c?.builtin && ['junk', 'quarantine', 'fallback'].includes(c.mode)
}

function parseTagList(text) {
  return String(text || '')
    .split(/[,，\n]+/)
    .map((s) => s.trim())
    .filter(Boolean)
}

function joinTagList(list) {
  return Array.isArray(list) ? list.join(', ') : ''
}

function addCategory() {
  if (!rules.value) return
  if (!Array.isArray(rules.value.categories)) rules.value.categories = []
  const id = `cat_custom_${Date.now()}`
  const customCount = rules.value.categories.filter((c) => !c.builtin).length + 1
  const name = `自定义分类 ${customCount}`
  rules.value.categories.push({
    id,
    name,
    target_path: name,
    mode: 'keyword_sub',
    default_action: 'file_move',
    keywords: [],
    extensions: [],
    sub_rules: [],
    priority: 35,
    enabled: true,
    builtin: false
  })
  selectedCatId.value = id
}

function removeCategory(idOrIdx) {
  if (!rules.value?.categories) return
  const idx = typeof idOrIdx === 'string' ? rules.value.categories.findIndex((c) => c.id === idOrIdx) : idOrIdx
  if (idx < 0) return
  const target = rules.value.categories[idx]
  if (target?.builtin) return
  rules.value.categories.splice(idx, 1)
  if (selectedCatId.value === target?.id) selectedCatId.value = ''
}

function addCategorySubRule(c) {
  if (!Array.isArray(c.sub_rules)) c.sub_rules = []
  c.sub_rules.push({ folder: '', keywords: [] })
}

function removeCategorySubRule(c, subIdx) {
  if (!Array.isArray(c.sub_rules)) return
  c.sub_rules.splice(subIdx, 1)
}

function addRegexRule() {
  if (!rules.value) return
  if (!rules.value.clean_options) rules.value.clean_options = { regex_rules: [] }
  if (!Array.isArray(rules.value.clean_options.regex_rules)) rules.value.clean_options.regex_rules = []
  rules.value.clean_options.regex_rules.push({ id: `rx_${Date.now()}`, name: '自定义正则', mode: 'strip', pattern: '', enabled: true })
}

const regexTrace = computed(() => {
  const sample = previewInput.value || ''
  const list = rules.value?.clean_options?.regex_rules || []
  let cur = sample
  return list.filter((r) => r.enabled && (r.pattern || '').trim()).map((r) => {
    try {
      const pyClean = r.pattern.replace(/^\(\?[imsx]+\)/, '')
      const flags = /^\(\?i\)/.test(r.pattern) ? 'gi' : 'g'
      const re = new RegExp(pyClean, flags)
      if ((r.mode || 'strip') === 'strip') {
        const next = cur.replace(re, '')
        const matched = sample !== '' && next !== cur
        cur = next
        return { name: r.name || '未命名正则', matched, error: false }
      }
      const stem = cur.replace(/\.[^.]+$/, '')
      return { name: r.name || '未命名正则', matched: sample !== '' && re.test(stem), error: false }
    } catch {
      return { name: r.name || '未命名正则', matched: false, error: true }
    }
  })
})

async function runRulePreview() {
  if (!previewInput.value.trim()) {
    previewOutput.value = ''
    return
  }
  try {
    const res = await api('/api/v1/rules/preview', {
      method: 'POST',
      body: { name: previewInput.value, rules: rules.value }
    })
    previewOutput.value = res.cleaned ?? ''
  } catch (e) { showToast('预览失败：' + e.message) }
}

async function refreshLogs() {
  try {
    const res = await api('/api/v1/logs')
    logs.value = res.items || []
  } catch (e) { showToast(e.message) }
}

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

function onKeydown(e) {
  if (e.key === 'Escape') {
    if (pwdModalItem.value) { pwdModalItem.value = null; return }
    if (gitModalOpen.value) { gitModalOpen.value = false; return }
    if (confirmClearTasksOpen.value) { confirmClearTasksOpen.value = false; return }
    if (undoModalOpen.value) { undoModalOpen.value = false; return }
    if (detailTask.value) { detailTask.value = null; return }
    if (confirmExecOpen.value) { confirmExecOpen.value = false; return }
    if (activePlugin.value && !pickerOpen.value) closePlugin()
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
  window.addEventListener('keydown', onKeydown)
  window.addEventListener('popstate', syncFromHash)
  document.addEventListener('visibilitychange', onVisibilityChange)
})
onUnmounted(() => {
  window.removeEventListener('keydown', onKeydown)
  window.removeEventListener('popstate', syncFromHash)
  document.removeEventListener('visibilitychange', onVisibilityChange)
  if (taskRefreshTimer) clearTimeout(taskRefreshTimer)
  if (sseRetryTimer) clearTimeout(sseRetryTimer)
  if (sse) sse.close()
})
</script>

<template>
  <div class="min-h-screen md:h-screen md:overflow-hidden flex bg-canvas text-ink">
    <!-- Desktop Sidebar (Seamless Canvas + Sapphire Accent Pill) -->
    <aside class="hidden md:flex flex-col w-56 shrink-0 bg-canvas px-3.5 py-4 gap-4 sticky top-0 h-[100dvh] select-none">
      <div class="flex items-center gap-2.5 px-2 py-1">
        <img v-if="!iconMissing" :src="'/icon-192.png?v=2'" alt="织机" class="w-9 h-9 rounded-xl shadow-sm object-cover shrink-0" @error="iconMissing = true" />
        <div v-else class="w-7 h-7 rounded-lg bg-accent text-accent-fg text-xs font-bold flex items-center justify-center  shrink-0">织</div>
        <div class="flex items-baseline gap-1.5 min-w-0">
          <span class="font-bold text-lg tracking-tight text-ink">织机</span>
          <span class="text-xs font-mono num-tabular text-ink-muted">{{ health.version }}</span>
        </div>
      </div>

      <nav class="space-y-4 flex-1 overflow-y-auto loom-scroll">
        <div v-for="grp in [
          {
            title: '工作台',
            items: [
              { id: 'tasks', label: '任务中心', icon: 'tasks', badge: tasks.length },
              { id: 'import', label: '离线导入', icon: 'import' },
              { id: 'extract', label: '解压中心', icon: 'box' },
              { id: 'workbench', label: '整理工作台', icon: 'workbench' }
            ]
          },
          {
            title: '配置中心',
            items: [
              { id: 'plugins', label: '插件中心', icon: 'plugins', badge: readyPluginsCount }
            ]
          },
          {
            title: '系统',
            items: [
              { id: 'logs', label: '运行日志', icon: 'logs' }
            ]
          }
        ]" :key="grp.title" class="space-y-1">
          <div class="px-3 pb-1 text-xs font-medium text-ink-muted">{{ grp.title }}</div>
          <button v-for="item in grp.items" :key="item.id"
            class="group w-full h-11 flex items-center gap-3 px-3 rounded-xl text-[15px] transition-all"
            :class="tab === item.id && !activePlugin
              ? 'bg-accent text-accent-fg font-semibold shadow-sm shadow-accent/25'
              : 'text-ink-secondary hover:bg-subtle hover:text-ink'"
            @click="switchTab(item.id)">
            <PluginIcon :icon="item.icon" class="w-[18px] h-[18px] shrink-0" :class="tab === item.id && !activePlugin ? 'text-accent-fg' : 'text-ink-muted group-hover:text-ink-secondary'" />
            <span class="flex-1 text-left truncate">{{ item.label }}</span>
            <span v-if="item.badge > 0"
                  class="px-2 py-0.5 rounded-full text-xs font-mono num-tabular"
                  :class="tab === item.id && !activePlugin ? 'bg-white/20 text-white' : 'bg-subtle text-ink-muted'">{{ item.badge }}</span>
          </button>
        </div>
      </nav>

      <div class="px-2.5 py-2 flex items-center justify-between text-xs text-ink-muted">
        <span class="inline-flex items-center gap-1.5 text-ink-secondary">
          <span class="w-1.5 h-1.5 rounded-full" :class="health.p115_connected ? 'bg-emerald-500' : 'bg-amber-400'"></span>
          {{ health.p115_connected ? '115 在线' : '115 未连接' }}
        </span>
        <span class="font-mono num-tabular">{{ health.memory_mb }} MB</span>
      </div>
    </aside>

    <!-- Main Inset Floating Surface (Full Width) -->
    <div class="flex-1 min-w-0 flex flex-col md:my-2 md:mr-2 md:rounded-2xl md:border md:border-subtle md:bg-surface md:overflow-hidden pb-[calc(4.6rem+env(safe-area-inset-bottom))] md:pb-0">
      <header class="h-14 px-5 sm:px-6 bg-surface/85 backdrop-blur-md border-b border-subtle sticky top-0 z-20 flex items-center justify-between gap-2 shrink-0">
        <div v-if="activePlugin" class="flex items-center gap-2.5 text-[15px] min-w-0">
          <button class="text-ink-muted hover:text-ink inline-flex items-center gap-1 shrink-0 transition" @click="closePlugin">
            <PluginIcon icon="arrowLeft" class="w-3.5 h-3.5" />
            <span>插件中心</span>
          </button>
          <span class="text-ink-muted">/</span>
          <span class="font-semibold text-ink truncate">{{ activePlugin.name }}</span>
        </div>
        <h1 v-else class="font-semibold text-lg text-ink truncate">{{ TAB_TITLES[tab] }}</h1>

        <div class="flex items-center gap-2 shrink-0">
          <span class="md:hidden inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full text-xs bg-subtle text-ink-secondary">
            <span class="w-1.5 h-1.5 rounded-full" :class="health.p115_connected ? 'bg-emerald-500' : 'bg-amber-400'"></span>
            115
          </span>
          <button v-if="!activePlugin && tab !== 'import'" class="hidden sm:inline-flex items-center gap-1 h-9 px-3.5 rounded-xl bg-accent hover:bg-accent-hover text-accent-fg text-sm font-semibold  transition active:scale-[0.98]" @click="switchTab('import')">
            <PluginIcon icon="plus" class="w-3.5 h-3.5" />
            <span>新建离线</span>
          </button>
          <button title="切换浅色/暗夜主题" aria-label="切换浅色或暗夜主题" class="w-9 h-9 rounded-xl border border-subtle bg-subtle/60 hover:border-strong flex items-center justify-center text-ink-secondary hover:text-ink transition" @click="toggleTheme">
            <PluginIcon :icon="theme === 'dark' ? 'sun' : 'moon'" class="w-4 h-4" />
          </button>
        </div>
      </header>

      <!-- Global Error / Onboarding Banner -->
      <div v-if="loadError" class="mx-4 sm:mx-5 mt-3 rounded-xl bg-rose-500/10 border border-rose-500/25 px-4 py-2.5 flex items-center justify-between gap-3 text-xs text-rose-600 dark:text-rose-300">
        <span>{{ loadError }}</span>
        <button class="shrink-0 h-7 px-3 rounded-lg bg-rose-600 text-white font-semibold" @click="loadAll(true)">重试</button>
      </div>
      <div v-else-if="!health.p115_connected && (!activePlugin || activePlugin.id !== 'cloud115')"
           class="mx-4 sm:mx-5 mt-3 rounded-xl bg-amber-500/10 border border-amber-500/25 px-4 py-2.5 flex items-center justify-between gap-3 text-xs text-amber-700 dark:text-amber-300">
        <span>{{ health.cookie_decrypt_error ? '115 Cookie 解密失败，请重新保存 Cookie。' : '尚未连接 115 网盘，配置 Cookie 后即可开始离线与整理。' }}</span>
        <button class="shrink-0 h-7 px-3 rounded-lg bg-accent text-accent-fg font-semibold" @click="openPluginById('cloud115')">去配置</button>
      </div>

      <!-- Full-Page Plugin Detail Sheet (macOS Grouped Settings Style) -->
      <main v-if="activePlugin" class="flex-1 overflow-y-auto loom-scroll p-4 sm:p-5 bg-canvas/35 dark:bg-canvas/20">
        <div class="w-full space-y-4">
          <!-- Flat Plugin Header Bar (no redundant card-in-card chrome) -->
          <div class="pb-4 border-b border-subtle flex items-start sm:items-center justify-between gap-4 flex-wrap">
            <div class="flex items-center gap-3.5 min-w-0">
              <PluginIcon :icon="activePlugin.icon" :color="activePlugin.color" size="lg" />
              <div class="min-w-0">
                <div class="flex items-center gap-2 overflow-x-auto sm:flex-wrap pb-0.5 sm:pb-0">
                  <h2 class="text-xl font-bold text-ink tracking-tight">{{ activePlugin.name }}</h2>
                  <span class="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full text-xs font-medium ring-1 ring-inset" :class="PLUGIN_STATUS_STYLES[getPluginStatus(activePlugin).state].pill">
                    <span class="w-1.5 h-1.5 rounded-full" :class="PLUGIN_STATUS_STYLES[getPluginStatus(activePlugin).state].dot"></span>
                    {{ getPluginStatus(activePlugin).label }}
                  </span>
                </div>
                <p class="text-sm text-ink-secondary mt-1">{{ activePlugin.desc }}</p>
              </div>
            </div>
            <div class="flex items-center gap-2 shrink-0">
              <button v-if="activePlugin.id === 'cloud115'" class="h-9 px-4 rounded-xl bg-accent hover:bg-accent-hover text-accent-fg text-sm font-semibold" @click="saveP115">保存</button>
              <button v-else-if="activePlugin.id === 'ocr'" class="h-9 px-4 rounded-xl bg-accent hover:bg-accent-hover text-accent-fg text-sm font-semibold" @click="saveOCR">保存</button>
              <button v-else-if="activePlugin.id === 'unpack' || activePlugin.id === 'passwords'" class="h-9 px-4 rounded-xl bg-accent hover:bg-accent-hover text-accent-fg text-sm font-semibold" @click="saveUnpack">保存</button>
              <button v-else-if="activePlugin.id === 'storage'" :disabled="pathCenterRef?.saving" class="h-9 px-4 rounded-xl bg-accent hover:bg-accent-hover text-accent-fg text-sm font-semibold disabled:opacity-50" @click="pathCenterRef?.save?.()">{{ pathCenterRef?.saving ? '保存中...' : '保存' }}</button>
              <button v-else-if="activePlugin.id === 'categories' || activePlugin.id === 'naming' || activePlugin.id === 'regex_rules'" class="h-9 px-4 rounded-xl bg-accent hover:bg-accent-hover text-accent-fg text-sm font-semibold" @click="saveRules">保存</button>
              <button v-else-if="getPluginComponent(activePlugin.id)" :disabled="customPluginRef?.saving" class="h-9 px-4 rounded-xl bg-accent hover:bg-accent-hover text-accent-fg text-sm font-semibold disabled:opacity-50" @click="customPluginRef?.save?.()">{{ customPluginRef?.saving ? '保存中...' : '保存' }}</button>
              <button v-else-if="activePlugin.id !== 'api'" :disabled="extraFormRef?.saving" class="h-9 px-4 rounded-xl bg-accent hover:bg-accent-hover text-accent-fg text-sm font-semibold disabled:opacity-50" @click="extraFormRef?.save?.()">{{ extraFormRef?.saving ? '保存中...' : '保存' }}</button>
            </div>
          </div>

          <!-- 115 Connection -->
          <div v-if="activePlugin.id === 'cloud115'" class="grid grid-cols-1 lg:grid-cols-2 gap-4 items-start">
            <div class="loom-card rounded-2xl p-4 space-y-2.5">
              <div class="flex items-center justify-between text-xs">
                <span class="font-semibold text-ink">115 Cookie（服务端加密保存）</span>
                <span v-if="p115Form.has_cookie" class="text-emerald-600 dark:text-emerald-400 font-medium">已保存</span>
              </div>
              <textarea v-model="p115Form.cookie" rows="4" :placeholder="p115Form.has_cookie ? '已加密保存（留空保持不变，粘贴新 Cookie 则覆盖）' : '粘贴 UID=...; CID=...; SEID=...'" class="w-full p-3.5 rounded-xl font-mono text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent"></textarea>
            </div>
            <div class="loom-card rounded-2xl divide-y divide-[var(--border-subtle)] overflow-hidden">
              <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
                <div>
                  <div class="text-[15px] font-semibold text-ink">云根目录 CID</div>
                  <div class="text-xs text-ink-muted mt-0.5">作为离线下载、扫描与目录初始化的默认根锚点<span v-if="p115Form.cloud_root_cid" class="text-accent font-medium"> · {{ displayCIDName(p115Form.cloud_root_cid, p115Form.cloud_root_name) }}</span></div>
                </div>
                <div class="flex gap-2 w-full sm:w-auto">
                  <input v-model="p115Form.cloud_root_cid" placeholder="默认 0" class="flex-1 sm:w-52 h-10 px-3.5 rounded-xl font-mono text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
                  <button class="shrink-0 h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold" @click="openPicker(f => p115Form.cloud_root_cid = f.cid)">选目录</button>
                </div>
              </div>
            </div>
          </div>

          <!-- Centralized Path & Local Mount Center -->
          <PathCenterView
            v-else-if="activePlugin.id === 'storage'"
            ref="pathCenterRef"
            :init-dirs-busy="initDirsBusy"
            :output-idx-stats="outputIdxStats"
            :output-idx-syncing="outputIdxSyncing"
            @open-picker="openPicker"
            @init-dirs="initCloudDirs"
            @sync-index="syncOutputIndex"
            @saved="onPathsCenterSaved"
            @toast="showToast"
          />

          <!-- Unpack Policy (Ark-aligned Extraction Only) -->
          <div v-else-if="activePlugin.id === 'unpack'" class="grid grid-cols-1 lg:grid-cols-2 gap-4 items-start">
            <div class="loom-card rounded-2xl divide-y divide-[var(--border-subtle)] overflow-hidden">
              <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
                <div>
                  <div class="text-[15px] font-semibold text-ink">默认解压输出目录 CID</div>
                  <div class="text-xs text-ink-muted mt-0.5">云解压与本地解压产物统一落地到此目录<span v-if="unpackForm.extract_output_cid" class="text-accent font-medium"> · {{ displayCIDName(unpackForm.extract_output_cid, unpackForm.extract_output_name) }}</span></div>
                </div>
                <div class="flex gap-2 w-full sm:w-auto">
                  <input v-model="unpackForm.extract_output_cid" placeholder="留空则解压至源目录" class="flex-1 sm:w-52 h-10 px-3.5 rounded-xl font-mono text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
                  <button class="shrink-0 h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold" @click="openPicker(f => unpackForm.extract_output_cid = f.cid)">选目录</button>
                </div>
              </div>
              <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
                <div>
                  <div class="text-[15px] font-semibold text-ink">解压成功后原压缩包处理</div>
                  <div class="text-xs text-ink-muted mt-0.5">云端与本地解压统一复用此策略（默认移入原包留存）</div>
                </div>
                <select v-model="unpackForm.original_action" class="h-10 px-3.5 rounded-xl text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent">
                  <option value="archive">移入归档区/原包留存（推荐）</option>
                  <option value="keep">保留在原目录不动</option>
                  <option value="delete">解压成功后直接删除原包</option>
                </select>
              </div>
              <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
                <div>
                  <div class="text-[15px] font-semibold text-ink">本地 7-Zip 流式兜底与临时缓存</div>
                  <div class="text-xs text-ink-muted mt-0.5">7-Zip 状态：{{ cacheStatus.sevenzip_available ? '已就绪' : '未检测到' }} · 当前临时缓存 {{ cacheStatus.cache_mb || '0.0' }} MB（解压完自动清理）</div>
                </div>
                <button :disabled="cacheClearing" class="shrink-0 h-10 px-4 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold transition disabled:opacity-50" @click="clearLocalCache">
                  {{ cacheClearing ? '清理中...' : '清理残留缓存' }}
                </button>
              </div>
            </div>
            <div class="loom-card rounded-2xl divide-y divide-[var(--border-subtle)] overflow-hidden">
              <div class="px-4 py-3.5 flex items-center justify-between gap-4">
                <div>
                  <div class="text-[15px] font-semibold text-ink">离线完成后自动接力云解压</div>
                  <div class="text-xs text-ink-muted mt-0.5">默认开启，115 离线任务完成后自动扫描落盘目录并提交压缩包云解压</div>
                </div>
                <ToggleSwitch v-model="unpackForm.auto_extract_offline" />
              </div>
              <div class="px-4 py-3.5 flex items-center justify-between gap-4">
                <div>
                  <div class="text-[15px] font-semibold text-ink">按当天日期创建子目录（YYYY-MM-DD）</div>
                  <div class="text-xs text-ink-muted mt-0.5">默认开启，解压产物落盘到「解压输出/YYYY-MM-DD/」，便于后续整理与日期折叠</div>
                </div>
                <ToggleSwitch v-model="unpackForm.output_date_dir" />
              </div>
              <div class="px-4 py-3.5 flex items-center justify-between gap-4">
                <div>
                  <div class="text-[15px] font-semibold text-ink">自动去除多余嵌套目录</div>
                  <div class="text-xs text-ink-muted mt-0.5">避免解压后出现「同名文件夹套同名文件夹」的多余嵌套</div>
                </div>
                <ToggleSwitch v-model="unpackForm.squash_root" />
              </div>
            </div>
          </div>

          <!-- Password Book -->
          <div v-else-if="activePlugin.id === 'passwords'" class="loom-card rounded-2xl p-5 space-y-3">
            <div class="flex items-center justify-between gap-2">
              <label class="text-xs font-medium text-ink-secondary">每行一条常用解压密码，服务端加密存储，云解压与本地解压自动依次尝试</label>
              <span class="text-xs font-mono text-ink-muted">{{ passwordLines.split(/\r?\n/).filter(x => x.trim()).length }} 条</span>
            </div>
            <textarea v-model="passwordLines" rows="14" placeholder="每行一条密码" class="w-full min-h-[44vh] p-4 rounded-xl font-mono text-sm leading-6 bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent resize-y"></textarea>
          </div>

          <!-- OCR Sidecar -->
          <div v-else-if="activePlugin.id === 'ocr'" class="grid grid-cols-1 lg:grid-cols-2 gap-4 items-start">
            <div class="loom-card rounded-2xl divide-y divide-[var(--border-subtle)] overflow-hidden">
              <div class="px-4 py-3.5 flex items-center justify-between gap-4">
                <div>
                  <div class="text-[15px] font-semibold text-ink">启用独立 OCR 容器（loom-ocr）</div>
                  <div class="text-xs text-ink-muted mt-0.5">空闲 10 分钟自动卸载模型，极低常驻内存</div>
                </div>
                <ToggleSwitch v-model="ocrForm.enabled" />
              </div>
              <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
                <span class="text-xs font-medium text-ink">服务地址</span>
                <div class="flex gap-2 w-full sm:w-auto">
                  <input v-model="ocrForm.endpoint" placeholder="http://loom-ocr:8080" class="flex-1 sm:w-60 h-10 px-3.5 rounded-xl font-mono text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
                  <button class="shrink-0 h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold" @click="pingOCR">检测连接</button>
                </div>
              </div>
              <div v-if="ocrPingStatus" class="px-4 py-2.5 text-xs text-ink-secondary bg-subtle/40">{{ ocrPingStatus }}</div>
            </div>
            <div class="loom-card rounded-2xl p-4 space-y-2 text-xs">
              <div class="font-semibold text-ink">按需启停命令（NAS 终端执行）</div>
              <div class="flex items-center justify-between gap-2 bg-[#0E1015] text-slate-200 px-3 py-2 rounded-lg font-mono">
                <span class="truncate">docker compose --profile ocr up -d loom-ocr</span>
                <button class="shrink-0 text-blue-400 hover:underline" @click="copyText('docker compose --profile ocr up -d loom-ocr')">复制</button>
              </div>
              <div class="flex items-center justify-between gap-2 bg-[#0E1015] text-slate-200 px-3 py-2 rounded-lg font-mono">
                <span class="truncate">docker compose stop loom-ocr</span>
                <button class="shrink-0 text-blue-400 hover:underline" @click="copyText('docker compose stop loom-ocr')">复制</button>
              </div>
            </div>
          </div>

          <div v-else-if="activePlugin.id === 'categories' && rules" class="space-y-4">
            <div class="loom-card rounded-2xl px-5 py-4 flex items-center justify-between gap-4">
              <div>
                <div class="text-sm font-semibold text-ink">拆分「写真套包」为视频与图集</div>
                <div class="text-xs text-ink-muted mt-0.5">关闭时默认整目录原子移动，保护混合图+视频套包不被拆散</div>
              </div>
              <ToggleSwitch v-model="rules.split_photo_set" />
            </div>

            <div class="grid grid-cols-1 lg:grid-cols-12 gap-5 items-start">
              <div class="lg:col-span-4 space-y-3">
                <div class="flex items-center justify-between px-0.5">
                  <span class="text-sm font-semibold text-ink">分类列表（按优先级匹配）</span>
                  <button class="h-8 px-3 rounded-lg bg-accent/10 text-accent text-xs font-semibold hover:bg-accent hover:text-accent-fg transition" @click="addCategory">+ 新增分类</button>
                </div>
                <div class="loom-card rounded-2xl divide-y divide-[var(--border-subtle)] overflow-hidden">
                  <div
                    v-for="c in sortedCategories"
                    :key="c.id"
                    class="p-4 flex items-center justify-between gap-3 cursor-pointer transition"
                    :class="selectedCategory?.id === c.id ? 'bg-accent/10 border-l-4 border-l-[rgb(var(--accent))]' : 'hover:bg-subtle/40'"
                    @click="selectedCatId = c.id"
                  >
                    <div class="min-w-0">
                      <div class="flex items-center gap-2">
                        <span class="text-sm font-semibold text-ink truncate">{{ c.name || '未命名分类' }}</span>
                        <span v-if="!c.builtin" class="px-1.5 py-0.5 rounded text-xs font-semibold bg-accent/15 text-accent shrink-0">自定义</span>
                      </div>
                      <div class="text-xs text-ink-muted font-mono mt-0.5">优先级 {{ c.priority }} · {{ categoryModeLabel(c.mode) }}</div>
                    </div>
                    <div @click.stop><ToggleSwitch v-model="c.enabled" /></div>
                  </div>
                </div>
              </div>

              <div v-if="selectedCategory" class="lg:col-span-8 loom-card rounded-2xl p-5 sm:p-6 space-y-5">
                <div class="flex items-center justify-between gap-3 pb-4 border-b border-subtle">
                  <div>
                    <div class="text-lg font-bold text-ink">{{ selectedCategory.name || '未命名分类' }}</div>
                    <div class="text-xs text-ink-muted mt-0.5">选中左侧任意分类即可直接编辑规则，完成后点右上角保存</div>
                  </div>
                  <button
                    v-if="!selectedCategory.builtin"
                    class="h-9 px-3.5 rounded-xl text-sm font-semibold text-rose-500 hover:bg-rose-500/10"
                    @click="removeCategory(selectedCategory.id)"
                  >删除分类</button>
                  <span v-else class="px-2.5 py-1 rounded-lg bg-subtle text-xs font-medium text-ink-muted">内置核心分类</span>
                </div>

                <div class="grid grid-cols-1 sm:grid-cols-2 gap-4">
                  <label class="space-y-1.5">
                    <span class="block text-sm font-medium text-ink-secondary">分类名称</span>
                    <input v-model="selectedCategory.name" placeholder="例如：电影 / 动漫" class="w-full h-10 px-3.5 rounded-xl text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
                  </label>
                  <label class="space-y-1.5">
                    <span class="block text-sm font-medium text-ink-secondary">目标归档子目录</span>
                    <input v-model="selectedCategory.target_path" placeholder="例如：影视/动漫" class="w-full h-10 px-3.5 rounded-xl text-sm font-mono bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
                  </label>
                  <label class="space-y-1.5">
                    <span class="block text-sm font-medium text-ink-secondary">匹配模式</span>
                    <div v-if="isSystemFixedCategory(selectedCategory)" class="h-10 px-3.5 rounded-xl text-sm bg-subtle/40 border border-subtle flex items-center text-ink-muted">{{ categoryModeLabel(selectedCategory.mode) }}（内置固定）</div>
                    <select v-else v-model="selectedCategory.mode" class="w-full h-10 px-3 rounded-xl text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent">
                      <option value="keyword_sub">关键词 / 子分类</option>
                      <option value="archive">压缩包分类</option>
                      <option value="date_tree">按年月分目录</option>
                    </select>
                  </label>
                  <label class="space-y-1.5">
                    <span class="block text-sm font-medium text-ink-secondary">优先级（越小越先匹配）</span>
                    <input v-model.number="selectedCategory.priority" type="number" min="1" max="99" class="w-full h-10 px-3.5 rounded-xl text-sm font-mono bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
                  </label>
                </div>

                <template v-if="!isSystemFixedCategory(selectedCategory)">
                  <div class="grid grid-cols-1 sm:grid-cols-2 gap-4">
                    <label class="space-y-1.5">
                      <span class="block text-sm font-medium text-ink-secondary">匹配关键词（逗号分隔）</span>
                      <input
                        :value="joinTagList(selectedCategory.keywords)"
                        placeholder="例如：4K, 蓝光, 纪录片"
                        class="w-full h-10 px-3.5 rounded-xl text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent"
                        @change="selectedCategory.keywords = parseTagList($event.target.value)"
                      />
                    </label>
                    <label class="space-y-1.5">
                      <span class="block text-sm font-medium text-ink-secondary">匹配扩展名（逗号分隔）</span>
                      <input
                        :value="joinTagList(selectedCategory.extensions)"
                        placeholder="例如：.zip, .rar, .7z"
                        class="w-full h-10 px-3.5 rounded-xl text-sm font-mono bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent"
                        @change="selectedCategory.extensions = parseTagList($event.target.value)"
                      />
                    </label>
                  </div>

                  <div v-if="selectedCategory.mode === 'keyword_sub' || selectedCategory.mode === 'archive'" class="space-y-3 pt-1">
                    <div class="flex items-center justify-between gap-2">
                      <span class="text-sm font-semibold text-ink">二级子目录规则</span>
                      <button class="h-8 px-3 rounded-lg bg-subtle hover:bg-subtle/80 text-xs font-semibold text-ink" @click="addCategorySubRule(selectedCategory)">+ 添加子目录</button>
                    </div>
                    <div v-if="!(selectedCategory.sub_rules && selectedCategory.sub_rules.length)" class="text-xs text-ink-muted px-4 py-3 rounded-xl bg-subtle/40">暂无二级子目录规则；直接填写上方「匹配关键词」或点击右上角添加子目录。</div>
                    <div v-else class="space-y-2.5">
                      <div v-for="(sr, sIdx) in selectedCategory.sub_rules" :key="sIdx" class="flex flex-col sm:flex-row items-stretch sm:items-center gap-2.5">
                        <input v-model="sr.folder" placeholder="子目录名（如：动漫）" class="sm:w-52 h-10 px-3 rounded-xl text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
                        <input
                          :value="joinTagList(sr.keywords)"
                          placeholder="命中关键词，逗号分隔（如：番剧, 动画, OVA）"
                          class="flex-1 h-10 px-3 rounded-xl text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent"
                          @change="sr.keywords = parseTagList($event.target.value)"
                        />
                        <button class="h-10 px-3 rounded-xl text-sm text-rose-500 hover:bg-rose-500/10 shrink-0" @click="removeCategorySubRule(selectedCategory, sIdx)">删除</button>
                      </div>
                    </div>
                  </div>
                </template>
              </div>
            </div>
          </div>

          <div v-else-if="activePlugin.id === 'naming' && rules" class="loom-card rounded-2xl p-5 sm:p-6 space-y-5">
            <div class="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
              <div>
                <div class="text-base font-bold text-ink">自动剥离的推广前缀与水印词（{{ namingWordsList.length }} 条）</div>
                <p class="text-xs text-ink-muted mt-0.5">默认以标签胶囊平铺铺满宽屏，需要一次粘贴几十条时可切换到批量文本模式</p>
              </div>
              <div class="inline-flex rounded-xl bg-subtle p-1 shrink-0 self-start">
                <button class="px-3.5 py-1.5 rounded-lg text-xs font-semibold transition" :class="!namingBatchMode ? 'bg-surface text-ink shadow-sm' : 'text-ink-muted'" @click="namingBatchMode = false">胶囊视图</button>
                <button class="px-3.5 py-1.5 rounded-lg text-xs font-semibold transition" :class="namingBatchMode ? 'bg-surface text-ink shadow-sm' : 'text-ink-muted'" @click="namingBatchMode = true">批量文本</button>
              </div>
            </div>

            <template v-if="!namingBatchMode">
              <div class="flex gap-2.5 max-w-2xl">
                <input v-model="newNamingWord" placeholder="输入要剥离的前缀词（支持逗号一次加多个），按回车添加" class="flex-1 h-10 px-3.5 rounded-xl text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" @keyup.enter="addNamingWords" />
                <button class="shrink-0 h-10 px-4 rounded-xl bg-accent hover:bg-accent-hover text-accent-fg text-sm font-semibold" @click="addNamingWords">添加词条</button>
              </div>
              <div class="flex flex-wrap gap-2.5">
                <span v-for="(word, idx) in namingWordsList" :key="word + idx" class="inline-flex items-center gap-2 px-3 py-1.5 rounded-xl text-sm bg-subtle border border-subtle text-ink hover:border-strong transition">
                  <span>{{ word }}</span>
                  <button class="text-ink-muted hover:text-rose-500 text-base leading-none" title="移除" @click="removeNamingWord(idx)">×</button>
                </span>
              </div>
            </template>
            <textarea v-else v-model="stripPrefixLines" rows="16" placeholder="每行一条前缀词或水印词" class="w-full min-h-[48vh] p-4 rounded-xl text-sm font-mono leading-7 bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent resize-y"></textarea>
          </div>

          <div v-else-if="activePlugin.id === 'regex_rules' && rules" class="grid grid-cols-1 xl:grid-cols-12 gap-6 items-start">
            <div class="xl:col-span-7 space-y-3.5">
              <div class="flex items-center justify-between gap-2">
                <span class="text-sm font-semibold text-ink">清洗规则列表（按顺序依次执行）</span>
                <button class="h-9 px-3.5 rounded-xl bg-accent/10 text-accent text-sm font-semibold hover:bg-accent hover:text-accent-fg transition" @click="addRegexRule">+ 新增正则</button>
              </div>
              <div v-for="(rx, idx) in (rules.clean_options?.regex_rules || [])" :key="rx.id || idx" class="loom-card rounded-2xl p-4 space-y-3">
                <div class="flex items-center gap-3 flex-wrap">
                  <ToggleSwitch v-model="rx.enabled" />
                  <input v-model="rx.name" placeholder="规则名称" class="w-full sm:w-64 h-10 px-3 rounded-xl text-sm font-medium bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
                  <select v-model="rx.mode" class="sm:w-40 h-10 px-3 rounded-xl text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent">
                    <option value="strip">清除匹配片段</option>
                    <option value="meaningless">判定无意义主名</option>
                  </select>
                  <button class="ml-auto h-9 px-3 rounded-lg text-sm font-medium text-rose-500 hover:bg-rose-500/10" @click="rules.clean_options.regex_rules.splice(idx, 1)">删除</button>
                </div>
                <input v-model="rx.pattern" placeholder="Go 正则表达式" class="w-full h-10 px-3.5 rounded-xl font-mono text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
              </div>
            </div>

            <div class="xl:col-span-5 xl:sticky xl:top-0 loom-card rounded-2xl p-5 space-y-4">
              <div>
                <div class="text-base font-bold text-ink">实时试跑实验室</div>
                <p class="text-xs text-ink-muted mt-0.5">输入测试文件名点击试跑，同步观察每条规则命中状态</p>
              </div>
              <div class="space-y-2">
                <div class="flex gap-2">
                  <input v-model="previewInput" placeholder="输入测试文件名查看清洗对比..." class="flex-1 h-10 px-3.5 rounded-xl text-sm font-mono bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" @keyup.enter="runRulePreview" />
                  <button class="shrink-0 h-10 px-4 rounded-xl bg-accent hover:bg-accent-hover text-accent-fg text-sm font-semibold" @click="runRulePreview">试跑</button>
                </div>
                <div class="flex flex-wrap gap-1.5">
                  <button
                    v-for="sample in ['https://abc.vip_【今日12月07日】高清测试视频(1).mkv', '【2025酒店偷拍】最新流出(2).mp4', 'VID_20251207.mp4']"
                    :key="sample"
                    class="text-xs px-2.5 py-1 rounded-lg bg-subtle text-ink-secondary hover:text-ink transition"
                    @click="previewInput = sample; runRulePreview()"
                  >示例：{{ sample.slice(0, 16) }}...</button>
                </div>
              </div>
              <div v-if="previewOutput" class="px-4 py-3 rounded-xl bg-emerald-500/10 border border-emerald-500/25 space-y-1">
                <div class="text-xs font-semibold text-emerald-700 dark:text-emerald-300">服务端清洗结果</div>
                <div class="text-sm font-mono font-semibold text-emerald-800 dark:text-emerald-200 break-all">{{ previewOutput }}</div>
              </div>
              <div class="space-y-1.5">
                <div class="text-xs font-semibold text-ink-muted">逐条规则状态</div>
                <div v-for="(st, sIdx) in regexTrace" :key="sIdx" class="flex items-center justify-between gap-2 px-3 py-2 rounded-xl bg-subtle/70 text-xs">
                  <span class="truncate text-ink-secondary">{{ st.name }}</span>
                  <span v-if="st.error" class="text-xs text-rose-500 font-medium shrink-0">正则语法待校验</span>
                  <span v-else-if="st.matched" class="text-xs px-2 py-0.5 rounded-full bg-accent/15 text-accent font-semibold shrink-0">已命中</span>
                  <span v-else class="text-xs text-ink-muted shrink-0">未命中</span>
                </div>
              </div>
            </div>
          </div>

          <!-- Standardized Modular Built-in Plugins (web/src/plugins/) -->
          <component
            v-else-if="getPluginComponent(activePlugin.id)"
            :is="getPluginComponent(activePlugin.id)"
            ref="customPluginRef"
            :key="activePlugin.id"
            :plugin="activePlugin"
            :rules="rules"
            :git-plan-cfg="gitPlanCfg"
            @open-picker="openPicker"
            @saved="loadAll(false)"
            @jump-workbench="() => { closePlugin(); switchTab('workbench') }"
            @toast="showToast"
          />

          <!-- Extra 10 Plugins -->
          <div v-else class="loom-card rounded-2xl p-5">
            <PluginFormsExtra
              ref="extraFormRef"
              :key="activePlugin.id"
              :plugin-id="activePlugin.id"
              :rules="rules"
              :git-plan-cfg="gitPlanCfg"
              @open-picker="openPicker"
              @save-rules="saveRulesPayload"
              @save-git="saveGitPlanCfg"
              @saved="loadAll(false)"
              @toast="showToast"
              @jump-workbench="closePlugin(); switchTab('workbench'); aiMenuOpen = true"
            />
          </div>
        </div>
      </main>

      <!-- Main Tab Views (Full Width) -->
      <main v-else class="flex-1 overflow-y-auto loom-scroll p-4 sm:p-5 bg-canvas/35 dark:bg-canvas/20">
        <!-- 1. Ark-Style Task Center -->
        <template v-if="tab === 'tasks'">
          <div class="space-y-4">
            <div class="flex items-center justify-between gap-2">
              <div class="inline-flex p-1 rounded-xl bg-subtle border border-subtle gap-1 text-xs">
                <button v-for="k in [{ v: '', l: '全部任务' }, { v: 'extract', l: '解压任务' }, { v: 'offline', l: '离线任务' }]" :key="k.v"
                  class="h-8 px-3 sm:px-3.5 rounded-lg font-medium whitespace-nowrap transition"
                  :class="taskKindFilter === k.v ? 'bg-surface text-accent shadow-sm font-semibold' : 'text-ink-secondary hover:text-ink'"
                  @click="taskKindFilter = k.v; taskPage = 1">{{ k.l }}</button>
              </div>
            </div>

            <!-- 4 KPI Cards (Single Compact Row on Mobile, Full Ark Cards on Desktop) -->
            <div class="grid grid-cols-4 gap-1.5 sm:grid-cols-2 lg:grid-cols-4 sm:gap-3">
              <button v-for="c in [
                { k: 'active', label: '进行中', short: '进行中', val: taskStats.active, icon: 'activity', iconBg: 'bg-blue-500/12 text-blue-600 dark:text-blue-400' },
                { k: 'attention', label: '待处理 / 待确认', short: '待处理', val: taskStats.attention, icon: 'clock', iconBg: 'bg-amber-500/12 text-amber-600 dark:text-amber-400' },
                { k: 'failed', label: '处理失败', short: '失败', val: taskStats.failed, icon: 'alert', iconBg: 'bg-rose-500/12 text-rose-600 dark:text-rose-400' },
                { k: 'completed', label: '已完成', short: '已完成', val: taskStats.completed, icon: 'check', iconBg: 'bg-emerald-500/12 text-emerald-600 dark:text-emerald-400' }
              ]" :key="c.k" type="button"
                class="loom-card text-center sm:text-left rounded-xl sm:rounded-2xl px-2 py-2 sm:p-4 flex flex-col sm:flex-row items-center sm:justify-between gap-0.5 sm:gap-3 transition hover:border-strong"
                :class="taskStatFilter === c.k ? 'ring-2 ring-accent/30 border-accent' : ''"
                @click="setTaskStatFilter(c.k)">
                <div class="min-w-0">
                  <div class="sm:hidden text-[11px] text-ink-muted font-medium truncate">{{ c.short }}</div>
                  <div class="hidden sm:block text-xs text-ink-muted font-medium">{{ c.label }}</div>
                  <div class="text-base sm:text-2xl font-bold font-mono num-tabular text-ink sm:mt-1">{{ c.val }}</div>
                </div>
                <div class="hidden sm:flex w-10 h-10 rounded-xl items-center justify-center shrink-0" :class="c.iconBg">
                  <PluginIcon :icon="c.icon" class="w-5 h-5" />
                </div>
              </button>
            </div>

            <!-- Task Table Card -->
            <div class="loom-card rounded-2xl overflow-hidden">
              <div class="px-4 py-3 border-b border-subtle flex items-center justify-between gap-2.5 flex-wrap text-xs">
                <div class="flex items-center gap-2 flex-1 min-w-[240px]">
                  <div class="relative flex-1 max-w-xs">
                    <PluginIcon icon="search" class="w-3.5 h-3.5 text-ink-muted absolute left-3 top-1/2 -translate-y-1/2 pointer-events-none" />
                    <input v-model="taskQuery" placeholder="搜索文件名、任务名称或详情..." class="w-full h-9 pl-8 pr-3 rounded-xl text-xs border border-subtle bg-subtle/50 focus:bg-surface focus:outline-none focus:border-accent" @input="taskPage = 1" />
                  </div>
                  <select v-model="taskStatFilter" class="h-9 px-3 rounded-xl border border-subtle bg-surface text-xs text-ink-secondary" @change="taskPage = 1">
                    <option value="">全部状态</option>
                    <option value="active">进行中</option>
                    <option value="attention">待处理</option>
                    <option value="failed">处理失败</option>
                    <option value="completed">已完成</option>
                  </select>
                </div>
                <div class="flex items-center gap-1.5 flex-wrap">
                  <button class="h-8 px-3 rounded-xl border border-subtle bg-surface hover:border-strong text-ink-secondary hover:text-ink font-medium transition" @click="retryAllFailedTasks">重试失败项</button>
                  <button class="h-8 px-3 rounded-xl border border-subtle bg-surface hover:border-strong text-ink-secondary hover:text-ink font-medium transition" @click="clearTasks('terminal')">清空已结束</button>
                  <button class="h-8 px-3 rounded-xl border border-rose-500/25 bg-rose-500/8 text-rose-600 dark:text-rose-400 hover:bg-rose-500/15 font-medium transition" @click="confirmClearTasksOpen = true">清空全部</button>
                  <select v-model.number="taskPageSize" class="h-8 px-2.5 rounded-xl border border-subtle bg-surface text-ink-secondary" @change="taskPage = 1">
                    <option :value="20">20 条/页</option>
                    <option :value="50">50 条/页</option>
                    <option :value="100">100 条/页</option>
                  </select>
                  <button class="h-8 px-3 rounded-xl border border-subtle bg-surface text-accent font-medium hover:border-accent" @click="refreshTasks">刷新</button>
                </div>
              </div>

              <!-- Desktop Table Header -->
              <div class="hidden md:grid md:grid-cols-[minmax(0,1fr)_120px_96px_124px_144px] md:items-center md:gap-4 px-4 h-10 border-b border-subtle bg-subtle/40 text-xs font-medium text-ink-muted">
                <span>任务名称与详情</span>
                <span>类型 / 阶段</span>
                <span class="text-center">状态</span>
                <span class="text-right">更新时间</span>
                <span class="text-right">操作</span>
              </div>

              <div v-if="initialLoading && !tasks.length" class="divide-y divide-[var(--border-subtle)]">
                <div v-for="i in 4" :key="i" class="px-4 py-3.5 flex items-center gap-3 animate-pulse">
                  <div class="w-9 h-9 rounded-xl bg-subtle shrink-0"></div>
                  <div class="flex-1 space-y-2">
                    <div class="h-3.5 bg-subtle rounded w-2/5"></div>
                    <div class="h-3 bg-subtle rounded w-3/4"></div>
                  </div>
                </div>
              </div>
              <div v-else-if="!pagedTasks.length" class="py-16 text-center space-y-2">
                <div class="w-10 h-10 mx-auto rounded-2xl bg-subtle flex items-center justify-center text-ink-muted">
                  <PluginIcon icon="tasks" class="w-5 h-5" />
                </div>
                <div class="text-sm font-semibold text-ink-secondary">暂无匹配的任务记录</div>
                <div class="text-xs text-ink-muted">可在「离线导入」提交链接/种子，或前往「解压中心」发起解压</div>
              </div>

              <div v-else class="divide-y divide-[var(--border-subtle)]">
                <div v-for="t in pagedTasks" :key="t.id"
                     class="px-4 py-3 flex flex-col gap-2.5 md:grid md:grid-cols-[minmax(0,1fr)_120px_96px_124px_144px] md:items-center md:gap-4 hover:bg-subtle/35 transition-colors cursor-pointer"
                     @click="detailTask = t">
                  <div class="flex items-start gap-3 min-w-0">
                    <div class="w-9 h-9 rounded-xl shrink-0 flex items-center justify-center border border-subtle mt-0.5"
                         :class="t.kind === 'extract' ? 'bg-indigo-500/10 text-indigo-600 dark:text-indigo-400' : 'bg-blue-500/10 text-blue-600 dark:text-blue-400'">
                      <PluginIcon :icon="t.kind === 'extract' ? 'box' : 'import'" class="w-4 h-4" />
                    </div>
                    <div class="min-w-0 flex-1">
                      <div class="text-sm font-semibold text-ink break-words line-clamp-1" :title="t.title">{{ t.title }}</div>
                      <div class="text-xs text-ink-secondary break-words line-clamp-2 mt-0.5 leading-relaxed">{{ t.detail || '暂无详细日志' }}</div>
                    </div>
                  </div>

                  <div class="hidden md:block text-xs">
                    <div class="font-medium text-ink-secondary">{{ taskKindLabel(t) }}</div>
                    <div class="text-ink-muted mt-0.5">{{ taskStageLabel(t) }}</div>
                  </div>

                  <div class="flex items-center justify-between md:contents" @click.stop>
                    <div class="md:flex md:justify-center">
                      <span class="inline-flex items-center justify-center gap-1.5 px-2.5 py-0.5 rounded-full text-xs font-medium ring-1 ring-inset"
                            :class="{
                              'bg-blue-500/10 text-blue-600 dark:text-blue-300 ring-blue-500/20': t.status === 'running' || t.status === 'queued',
                              'bg-amber-500/10 text-amber-700 dark:text-amber-300 ring-amber-500/20': t.status === 'paused',
                              'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 ring-emerald-500/20': t.status === 'done',
                              'bg-rose-500/10 text-rose-600 dark:text-rose-300 ring-rose-500/20': t.status === 'failed',
                              'bg-subtle text-ink-muted ring-subtle': t.status === 'canceled'
                            }">
                        <span class="w-1.5 h-1.5 rounded-full"
                              :class="{
                                'bg-blue-500 animate-pulse': t.status === 'running' || t.status === 'queued',
                                'bg-amber-500': t.status === 'paused',
                                'bg-emerald-500': t.status === 'done',
                                'bg-rose-500': t.status === 'failed',
                                'bg-ink-muted/60': t.status === 'canceled'
                              }"></span>
                        {{ STATUS_LABELS[t.status] || t.status }}
                      </span>
                    </div>

                    <span class="text-xs font-mono num-tabular text-ink-muted md:text-right whitespace-nowrap">{{ formatTimeShort(t.updated_at || t.created_at) }}</span>

                    <div class="flex items-center justify-end gap-1.5">
                      <button class="h-7 px-2.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink-secondary hover:text-ink transition" @click="detailTask = t">详情</button>
                      <button v-if="t.status === 'done' && isValidCloudCID(t.target_cid)" :disabled="!!organizingTaskIds[t.id]" class="h-7 px-2.5 rounded-lg border border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 hover:bg-emerald-600 hover:text-white text-xs font-semibold transition disabled:opacity-45" @click="organizeTaskFolder(t)">{{ organizingTaskIds[t.id] ? '整理中' : '整理' }}</button>
                      <button v-else-if="t.status === 'paused' || t.status === 'failed'" :disabled="!!busyTaskIds[t.id]" class="h-7 px-2.5 rounded-lg border border-accent/25 bg-accent/10 text-accent hover:bg-accent hover:text-accent-fg text-xs font-semibold transition disabled:opacity-45" @click="resumeTask(t.id)">续跑</button>
                      <button v-else-if="t.status === 'running' || t.status === 'queued'" :disabled="!!busyTaskIds[t.id]" class="h-7 px-2.5 rounded-lg border border-subtle bg-surface text-ink-secondary hover:text-rose-600 hover:border-rose-500/30 hover:bg-rose-500/10 text-xs font-medium transition disabled:opacity-45" @click="cancelTask(t.id)">取消</button>
                    </div>
                  </div>
                </div>
              </div>

              <div class="px-4 py-2.5 border-t border-subtle flex items-center justify-between text-xs text-ink-muted">
                <span>共 <span class="font-mono num-tabular text-ink">{{ filteredTasks.length }}</span> 条</span>
                <div class="flex items-center gap-2">
                  <button :disabled="taskPage <= 1" class="h-7 px-2.5 rounded-md border border-subtle bg-surface font-medium disabled:opacity-40" @click="taskPage--">上一页</button>
                  <span class="font-mono num-tabular">{{ taskPage }} / {{ taskTotalPages }}</span>
                  <button :disabled="taskPage >= taskTotalPages" class="h-7 px-2.5 rounded-md border border-subtle bg-surface font-medium disabled:opacity-40" @click="taskPage++">下一页</button>
                </div>
              </div>
            </div>
          </div>
        </template>

        <!-- 2. Minimalist Full-Width Natural-Height Offline Import -->
        <template v-else-if="tab === 'import'">
          <div class="w-full loom-card rounded-xl overflow-hidden flex flex-col transition-all"
               :class="importDropOver ? 'ring-2 ring-accent' : ''"
               @dragover.prevent="importDropOver = true"
               @dragleave="onImportDragLeave"
               @drop.prevent="onImportDrop">
            <div class="h-11 px-4 border-b border-subtle flex items-center justify-between gap-3 text-xs">
              <div class="flex items-center gap-2 min-w-0">
                <PluginIcon icon="folder" class="w-4 h-4 text-amber-500 shrink-0" />
                <span class="text-ink-muted shrink-0">保存至</span>
                <span class="font-medium text-ink truncate">{{ displayCIDName(magnetTargetCid, magnetTargetName, '根目录（默认）') }}</span>
              </div>
              <button class="text-accent hover:underline font-medium shrink-0" @click="openPicker(f => { magnetTargetCid = f.cid; magnetTargetName = f.name })">更改</button>
            </div>

            <div class="relative">
              <textarea v-model="magnetText" rows="7"
                placeholder="粘贴 magnet / ed2k / http 链接（每行一条），或直接将 .torrent / .txt 文件拖入此处..."
                class="w-full block p-4 text-xs leading-relaxed font-mono bg-transparent text-ink placeholder:text-ink-muted focus:outline-none resize-y"></textarea>
              <div v-if="importDropOver" class="pointer-events-none absolute inset-0 bg-accent/[0.08] flex items-center justify-center">
                <span class="px-3.5 py-2 rounded-lg bg-surface border border-accent/40 text-xs font-semibold text-accent shadow-md">松开即可解析 .torrent / .txt</span>
              </div>
            </div>

            <div class="px-4 py-2.5 border-t border-subtle bg-subtle/35 flex items-center justify-between gap-3 flex-wrap">
              <div class="flex items-center gap-2.5 flex-wrap">
                <label class="h-8 px-2.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink-secondary hover:text-ink inline-flex items-center gap-1.5 cursor-pointer transition">
                  <PluginIcon icon="import" class="w-3.5 h-3.5" />
                  <span>上传种子 / 文本</span>
                  <input type="file" accept=".torrent,.txt" class="hidden" @change="onImportFileChange" />
                </label>
                <span v-if="importFileName" class="inline-flex items-center gap-1 px-2 py-0.5 rounded-md bg-accent/10 text-accent text-xs font-medium">
                  <span>{{ importFileName }}</span>
                  <button class="hover:text-rose-500 font-bold" @click="importFileName = ''">×</button>
                </span>
              </div>
              <button :disabled="submittingMagnet || !magnetText.trim()" class="h-9 px-4 rounded-xl bg-accent hover:bg-accent-hover text-accent-fg text-sm font-semibold  transition disabled:opacity-45" @click="submitMagnets">
                {{ submittingMagnet ? '提交中...' : '提交任务' }}
              </button>
            </div>
          </div>
        </template>

        <!-- 3. Organizer Workbench (Full-Width OpenList Dual Pane) -->
        <template v-else-if="tab === 'workbench'">
          <div class="space-y-3">
            <div class="loom-card rounded-xl p-3.5 space-y-2.5">
              <div class="grid grid-cols-1 md:grid-cols-2 gap-2.5">
                <div class="flex items-center justify-between gap-2 px-3 py-2 rounded-lg bg-subtle/60 border border-subtle">
                  <div class="flex items-center gap-2 min-w-0">
                    <PluginIcon icon="folder" class="w-4 h-4 text-amber-500 shrink-0" />
                    <div class="min-w-0">
                      <div class="text-xs text-ink-muted">待整理源目录</div>
                      <div class="text-xs font-semibold text-ink truncate">{{ displayCIDName(wbScanCid, wbScanName, '根目录（默认）') }}</div>
                    </div>
                  </div>
                  <button class="shrink-0 h-7 px-2.5 rounded-md border border-subtle bg-surface hover:border-strong text-xs font-medium" @click="openPicker(f => { wbScanCid = f.cid; wbScanName = f.name; wbItems = [] })">选择</button>
                </div>
                <div class="flex items-center justify-between gap-2 px-3 py-2 rounded-lg bg-subtle/60 border border-subtle">
                  <div class="flex items-center gap-2 min-w-0">
                    <PluginIcon icon="archive" class="w-4 h-4 text-accent shrink-0" />
                    <div class="min-w-0">
                      <div class="text-xs text-ink-muted">目标归档分类库（可选）</div>
                      <div class="text-xs font-semibold text-ink truncate">{{ displayCIDName(wbOutputCid || rules?.default_output_root_cid, wbOutputName, '按预览结构整理') }}</div>
                    </div>
                  </div>
                  <div class="flex items-center gap-1 shrink-0">
                    <button v-if="wbOutputCid" class="h-7 px-2 rounded-md text-xs text-ink-muted hover:text-ink" @click="wbOutputCid = ''; wbOutputName = ''">清空</button>
                    <button class="h-7 px-2.5 rounded-md border border-subtle bg-surface hover:border-strong text-xs font-medium" @click="openPicker(f => { wbOutputCid = f.cid; wbOutputName = f.name })">选择</button>
                  </div>
                </div>
              </div>

              <div class="flex items-center justify-between gap-2 flex-wrap">
                <div class="flex items-center gap-2">
                  <button class="h-8 px-3 rounded-lg border border-accent/30 bg-accent/10 text-accent text-xs font-semibold hover:bg-accent/15 transition" @click="aiMenuOpen = !aiMenuOpen">
                    AI 外部方案 {{ aiMenuOpen ? '▴' : '▾' }}
                  </button>
                  <button class="text-xs text-ink-muted hover:text-ink" @click="showRawCidInput = !showRawCidInput">{{ showRawCidInput ? '收起 CID' : '手动 CID' }}</button>
                </div>
                <div class="flex gap-2 flex-wrap">
                  <button v-if="undoRuns.length" class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink-secondary" @click="undoModalOpen = true">撤回历史 ({{ undoRuns.length }})</button>
                  <button v-if="wbItems.length" :disabled="wbRecomputing" class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium text-accent disabled:opacity-50" @click="recomputeWorkbench">{{ wbRecomputing ? '重算中...' : '0请求重算' }}</button>
                  <button :disabled="wbScanning" class="h-8 px-3.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold disabled:opacity-50" @click="scanWorkbench">
                    {{ wbScanning ? '扫描中...' : '扫描预览' }}
                  </button>
                  <button :disabled="wbExecuting || !selectedWbCount || wbCollisionCount > 0" class="h-9 px-4 rounded-xl bg-accent hover:bg-accent-hover text-accent-fg text-sm font-semibold  disabled:opacity-45" @click="wbConfirmTrash = false; confirmExecOpen = true">
                    {{ wbExecuting ? (wbExecProgress.total ? `执行中 ${wbExecProgress.done}/${wbExecProgress.total}` : '执行中...') : `执行归档 (${selectedWbCount})` }}
                  </button>
                </div>
              </div>

              <div v-if="showRawCidInput" class="grid grid-cols-1 md:grid-cols-2 gap-2 pt-1">
                <input v-model="wbScanCid" placeholder="手动输入源目录 CID" class="h-8 px-3 rounded-lg text-xs font-mono border border-subtle bg-subtle/50 focus:bg-surface focus:outline-none focus:border-accent" @input="wbScanName = ''" />
                <input v-model="wbOutputCid" placeholder="手动输入目标归档分类库 CID" class="h-8 px-3 rounded-lg text-xs font-mono border border-subtle bg-subtle/50 focus:bg-surface focus:outline-none focus:border-accent" @input="wbOutputName = ''" />
              </div>

              <div v-if="aiMenuOpen" class="pt-2.5 border-t border-subtle flex items-center gap-2 flex-wrap text-xs">
                <div class="inline-flex items-center gap-1 rounded-lg border border-subtle bg-subtle/50 px-2 h-8">
                  <span class="text-ink-muted">深度</span>
                  <select v-model="exportDepth" class="bg-transparent font-semibold focus:outline-none">
                    <option :value="0">全部层级（云端）</option>
                    <option :value="1">1层</option>
                    <option :value="2">2层</option>
                    <option :value="3">3层</option>
                    <option :value="4">4层</option>
                    <option :value="5">5层</option>
                  </select>
                </div>
                <button :disabled="exportBusy" class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong font-medium disabled:opacity-50" @click="export115Tree">{{ exportBusy ? (Number(exportDepth) === 0 ? '云端导出中...' : '导出中...') : '导出脱敏目录清单' }}</button>
                <label class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong font-medium inline-flex items-center cursor-pointer">
                  转码外部 .txt
                  <input type="file" accept=".txt" class="hidden" @change="onUploadTxtEncode" />
                </label>
                <label class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong font-medium inline-flex items-center cursor-pointer">
                  导入本地方案
                  <input type="file" accept=".plan,.json,.txt,.loom.plan" class="hidden" @change="onUploadPlanFile" />
                </label>
                <button class="h-8 px-3 rounded-lg bg-accent text-accent-fg font-semibold hover:bg-accent-hover" @click="openGitPlanModal">从 Git 拉取</button>
              </div>
            </div>

            <div v-if="wbPlanSummary" class="rounded-xl bg-accent/10 border border-accent/25 px-3.5 py-2 text-xs text-accent">
              <strong>方案说明：</strong>{{ wbPlanSummary }}
            </div>
            <div v-if="wbTruncateWarn" class="rounded-xl bg-amber-500/10 border border-amber-500/25 px-3.5 py-2 flex items-center justify-between gap-2 text-xs text-amber-700 dark:text-amber-300">
              <span>{{ wbTruncateWarn }}</span>
              <button class="shrink-0 font-semibold" @click="wbTruncateWarn = ''">关闭</button>
            </div>
            <div v-if="wbUnmatchedCount > 0" class="rounded-xl bg-amber-500/10 border border-amber-500/25 px-3.5 py-2 text-xs text-amber-700 dark:text-amber-300">
              有 <strong>{{ wbUnmatchedCount }}</strong> 项未在当前源目录匹配到文件，已自动跳过。
            </div>
            <div v-if="wbErrors.length" class="rounded-xl bg-rose-500/10 border border-rose-500/25 p-3.5 space-y-2 text-xs text-rose-600 dark:text-rose-300">
              <div class="flex items-center justify-between gap-2">
                <span class="font-bold">上次执行有 {{ wbErrors.length }} 条报错：</span>
                <div class="flex items-center gap-2">
                  <button v-if="wbFailedIds.length" :disabled="wbExecuting" class="h-7 px-2.5 rounded-md bg-rose-600 text-white font-semibold disabled:opacity-50" @click="executeWorkbench(false, true)">仅重试失败项</button>
                  <button class="font-semibold" @click="wbErrors = []">关闭</button>
                </div>
              </div>
              <ul class="space-y-1 list-disc pl-4">
                <li v-for="(err, i) in wbErrors" :key="i" class="break-all">{{ err }}</li>
              </ul>
            </div>

            <div v-if="wbCanaryPausedCount > 0" class="rounded-xl p-3.5 flex items-center justify-between gap-3 flex-wrap text-xs border"
                 :class="wbCanaryHadFailed ? 'bg-amber-500/10 border-amber-500/30 text-amber-700 dark:text-amber-200' : 'bg-emerald-500/10 border-emerald-500/30 text-emerald-700 dark:text-emerald-200'">
              <span>{{ wbCanaryHadFailed ? '第 1 批试跑存在部分失败，请检查后再继续；' : '第 1 批试跑完成，核对 115 效果后可继续余下' }} <strong>{{ wbCanaryPausedCount }}</strong> 项。</span>
              <div class="flex items-center gap-2">
                <button v-if="wbRollbackPlan" class="h-8 px-3 rounded-lg border border-current/30 font-semibold" @click="downloadRollbackPlan">导出回滚方案</button>
                <button :disabled="wbExecuting" class="h-8 px-3.5 rounded-lg text-white font-semibold disabled:opacity-50" :class="wbCanaryHadFailed ? 'bg-amber-600' : 'bg-emerald-600'" @click="wbCanaryMode = false; confirmExecOpen = true">继续余下批次</button>
              </div>
            </div>
            <div v-else-if="wbRollbackPlan" class="rounded-xl bg-subtle/60 border border-subtle px-3.5 py-2 flex items-center justify-between gap-2 text-xs text-ink-secondary">
              <span>刚完成一批归档，如需撤回可导出回滚方案。</span>
              <button class="h-7 px-3 rounded-md border border-subtle bg-surface font-semibold" @click="downloadRollbackPlan">导出回滚方案</button>
            </div>

            <div v-if="!wbItems.length" class="loom-card rounded-xl p-12 text-center text-sm text-ink-muted">
              选好源目录后点击「扫描预览」，或展开「AI 外部方案」拉取整理计划。
            </div>
            <DualTreePreview v-else :key="wbSessionKey" ref="dualTreeRef" :items="wbItems" :bundle-labels="BUNDLE_LABELS" :extracting-pickcode="extractingPickcode" :failed-ids="wbFailedIds" @reset="resetWorkbenchPlan" @extract="triggerCloudExtract" @local-extract="triggerLocalExtract" @select-all="setAllWbSelected" />
          </div>
        </template>

        <!-- 4. Plugin Hub (Ark Pill Tabs + Clean Cards) -->
        <template v-else-if="tab === 'plugins'">
          <div class="space-y-5">
            <div class="flex items-center gap-2 flex-wrap">
              <button v-for="f in [
                { k: 'all', l: `全部插件 (${pluginCategoryCount('all')})` },
                { k: 'storage', l: `存储与连接 (${pluginCategoryCount('storage')})` },
                { k: 'ingest', l: `采集与监控 (${pluginCategoryCount('ingest')})` },
                { k: 'extract', l: `压缩与解压 (${pluginCategoryCount('extract')})` },
                { k: 'archive', l: `整理与归档 (${pluginCategoryCount('archive')})` },
                { k: 'notify', l: `通知与接入 (${pluginCategoryCount('notify')})` }
              ]" :key="f.k"
                class="shrink-0 h-9 px-3.5 sm:px-4 rounded-full text-xs font-medium border whitespace-nowrap transition"
                :class="pluginFilter === f.k ? 'bg-accent border-accent text-accent-fg shadow-sm font-semibold' : 'bg-surface border-subtle text-ink-secondary hover:border-strong hover:text-ink'"
                @click="pluginFilter = f.k">{{ f.l }}</button>
            </div>

            <div class="relative">
              <PluginIcon icon="search" class="w-4 h-4 text-ink-muted absolute left-3.5 top-1/2 -translate-y-1/2 pointer-events-none" />
              <input v-model="pluginQuery" placeholder="搜索插件名称或功能..." class="w-full h-11 pl-10 pr-4 rounded-2xl text-sm bg-surface border border-subtle focus:outline-none focus:border-accent focus:ring-2 focus:ring-accent/15" />
            </div>

            <!-- Grouped View -->
            <template v-if="showGroupedPlugins">
              <section class="space-y-3">
                <div class="flex items-center gap-2">
                  <h2 class="text-base font-bold text-ink">常用必配</h2>
                  <span class="px-2 py-0.5 rounded-full text-xs font-mono num-tabular bg-subtle text-ink-muted">{{ corePlugins.length }}</span>
                </div>
                <div class="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
                  <button v-for="p in corePlugins" :key="p.id" type="button"
                          class="group loom-card loom-card-hover text-left rounded-2xl p-4 flex flex-col justify-between gap-3.5 transition-all duration-150 hover:border-accent/40 active:scale-[0.99]"
                          @click="openPlugin(p)">
                    <div class="flex items-start gap-3.5">
                      <PluginIcon :icon="p.icon" :color="p.color" size="md" />
                      <div class="min-w-0 flex-1">
                        <div class="flex items-center justify-between gap-2">
                          <h3 class="font-bold text-[15px] text-ink truncate group-hover:text-accent transition-colors">{{ p.name }}</h3>
                          <span class="shrink-0 inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full text-xs ring-1 ring-inset" :class="PLUGIN_STATUS_STYLES[getPluginStatus(p).state].pill">
                            <span class="w-1.5 h-1.5 rounded-full" :class="PLUGIN_STATUS_STYLES[getPluginStatus(p).state].dot"></span>
                            {{ getPluginStatus(p).label }}
                          </span>
                        </div>
                        <p class="text-xs text-ink-secondary line-clamp-2 mt-1 leading-relaxed">{{ p.desc }}</p>
                      </div>
                    </div>
                    <div class="pt-2.5 border-t border-subtle flex items-center justify-between gap-2 text-xs">
                      <span class="text-ink-muted truncate">{{ CATEGORY_LABELS[p.category] || p.category }}</span>
                      <span class="text-accent font-semibold inline-flex items-center gap-1 shrink-0 group-hover:translate-x-0.5 transition-transform">配置 →</span>
                    </div>
                  </button>
                </div>
              </section>

              <section v-for="grp in groupedExtraPlugins" :key="grp.cat" class="space-y-3 pt-1">
                <div class="flex items-center gap-2">
                  <h2 class="text-base font-bold text-ink">{{ grp.label }}</h2>
                  <span class="px-2 py-0.5 rounded-full text-xs font-mono num-tabular bg-subtle text-ink-muted">{{ grp.items.length }}</span>
                </div>
                <div class="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
                  <button v-for="p in grp.items" :key="p.id" type="button"
                          class="group loom-card loom-card-hover text-left rounded-2xl p-4 flex flex-col justify-between gap-3.5 transition-all duration-150 hover:border-accent/40 active:scale-[0.99]"
                          @click="openPlugin(p)">
                    <div class="flex items-start gap-3.5">
                      <PluginIcon :icon="p.icon" :color="p.color" size="md" />
                      <div class="min-w-0 flex-1">
                        <div class="flex items-center justify-between gap-2">
                          <h3 class="font-bold text-[15px] text-ink truncate group-hover:text-accent transition-colors">{{ p.name }}</h3>
                          <span class="shrink-0 inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full text-xs ring-1 ring-inset" :class="PLUGIN_STATUS_STYLES[getPluginStatus(p).state].pill">
                            <span class="w-1.5 h-1.5 rounded-full" :class="PLUGIN_STATUS_STYLES[getPluginStatus(p).state].dot"></span>
                            {{ getPluginStatus(p).label }}
                          </span>
                        </div>
                        <p class="text-xs text-ink-secondary line-clamp-2 mt-1 leading-relaxed">{{ p.desc }}</p>
                      </div>
                    </div>
                    <div class="pt-2.5 border-t border-subtle flex items-center justify-between gap-2 text-xs">
                      <span class="text-ink-muted truncate">{{ grp.label }}</span>
                      <span class="text-accent font-semibold inline-flex items-center gap-1 shrink-0 group-hover:translate-x-0.5 transition-transform">配置 →</span>
                    </div>
                  </button>
                </div>
              </section>
            </template>

            <!-- Filtered Flat Grid -->
            <div v-else-if="!readyPlugins.length" class="loom-card rounded-2xl py-14 text-center text-sm text-ink-muted">暂无匹配的插件</div>
            <div v-else class="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
              <button v-for="p in readyPlugins" :key="p.id" type="button"
                      class="group loom-card loom-card-hover text-left rounded-2xl p-4 flex flex-col justify-between gap-3.5 transition-all duration-150 hover:border-accent/40 active:scale-[0.99]"
                      @click="openPlugin(p)">
                <div class="flex items-start gap-3.5">
                  <PluginIcon :icon="p.icon" :color="p.color" size="md" />
                  <div class="min-w-0 flex-1">
                    <div class="flex items-center justify-between gap-2">
                      <h3 class="font-bold text-[15px] text-ink truncate group-hover:text-accent transition-colors">{{ p.name }}</h3>
                      <span class="shrink-0 inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full text-xs ring-1 ring-inset" :class="PLUGIN_STATUS_STYLES[getPluginStatus(p).state].pill">
                        <span class="w-1.5 h-1.5 rounded-full" :class="PLUGIN_STATUS_STYLES[getPluginStatus(p).state].dot"></span>
                        {{ getPluginStatus(p).label }}
                      </span>
                    </div>
                    <p class="text-xs text-ink-secondary line-clamp-2 mt-1 leading-relaxed">{{ p.desc }}</p>
                  </div>
                </div>
                <div class="pt-2.5 border-t border-subtle flex items-center justify-between gap-2 text-xs">
                  <span class="text-ink-muted truncate">{{ CATEGORY_LABELS[p.category] || p.category }}</span>
                  <span class="text-accent font-semibold inline-flex items-center gap-1 shrink-0 group-hover:translate-x-0.5 transition-transform">配置 →</span>
                </div>
              </button>
            </div>
          </div>
        </template>

        <!-- 5. Logs View (Structured Event Table) -->
        <template v-else-if="tab === 'logs'">
          <div class="space-y-3.5">
            <div class="flex items-center justify-between gap-3 flex-wrap">
              <div class="inline-flex max-w-full overflow-x-auto p-1 rounded-xl bg-subtle border border-subtle gap-1 text-xs">
                <button v-for="lf in [
                  { k: 'all', l: '最近运行事件' },
                  { k: 'archive', l: '整理与归档日志' },
                  { k: 'bark', l: 'Bark 联动信号' },
                  { k: 'extract_offline', l: '解压与离线' },
                  { k: 'warn_err', l: '告警与错误' }
                ]" :key="lf.k"
                  class="shrink-0 h-8 px-3 rounded-lg font-medium whitespace-nowrap transition"
                  :class="logLevelFilter === lf.k ? 'bg-surface text-accent shadow-sm font-semibold' : 'text-ink-secondary hover:text-ink'"
                  @click="logLevelFilter = lf.k">{{ lf.l }}</button>
              </div>
              <div class="flex items-center gap-2 w-full sm:w-auto">
                <input v-model="logQuery" placeholder="筛选日志关键词..." class="flex-1 min-w-0 sm:w-56 h-9 px-3 rounded-xl text-xs border border-subtle bg-surface" />
                <button class="shrink-0 h-9 px-3.5 rounded-xl border border-rose-500/25 bg-rose-500/8 text-rose-600 dark:text-rose-400 hover:bg-rose-500/15 text-xs font-semibold transition" @click="clearServerLogs">清空当前列表</button>
                <button class="shrink-0 h-9 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold transition" @click="refreshLogs">刷新日志</button>
              </div>
            </div>

            <div class="loom-card rounded-2xl overflow-hidden">
              <div class="hidden md:grid md:grid-cols-[110px_116px_120px_minmax(0,1fr)_88px] md:items-center md:gap-4 px-4 h-10 border-b border-subtle bg-subtle/40 text-xs font-medium text-ink-muted">
                <span>时间</span>
                <span>事件类型</span>
                <span>所属阶段</span>
                <span>详细说明</span>
                <span class="text-right">状态</span>
              </div>

              <div v-if="initialLoading && !logs.length" class="divide-y divide-[var(--border-subtle)]">
                <div v-for="i in 5" :key="i" class="px-4 py-3 flex items-center gap-4 animate-pulse">
                  <div class="h-3.5 bg-subtle rounded w-20"></div>
                  <div class="h-5 bg-subtle rounded-full w-20"></div>
                  <div class="h-3.5 bg-subtle rounded flex-1"></div>
                </div>
              </div>
              <div v-else-if="!filteredLogs.length" class="py-16 text-center space-y-2">
                <div class="w-10 h-10 mx-auto rounded-2xl bg-subtle flex items-center justify-center text-ink-muted">
                  <PluginIcon icon="logs" class="w-5 h-5" />
                </div>
                <div class="text-sm font-semibold text-ink-secondary">暂无匹配日志</div>
                <div class="text-xs text-ink-muted">实时流：{{ sseStatus === 'connected' ? '已连接' : '重连中' }}</div>
              </div>

              <div v-else class="divide-y divide-[var(--border-subtle)] max-h-[72vh] overflow-y-auto loom-scroll">
                <div v-for="l in filteredLogs" :key="l.id"
                     class="px-4 py-3 flex flex-col gap-1.5 md:grid md:grid-cols-[110px_116px_120px_minmax(0,1fr)_88px] md:items-center md:gap-4 hover:bg-subtle/35 transition-colors text-xs">
                  <span class="font-mono num-tabular text-ink-muted whitespace-nowrap">{{ formatTimeShort(l.created_at) }}</span>
                  <div>
                    <span class="inline-flex items-center px-2.5 py-0.5 rounded-full text-xs font-semibold" :class="logTopicBadgeClass(l.topic)">{{ logTopicLabel(l.topic) }}</span>
                  </div>
                  <span class="text-ink-secondary font-medium truncate">{{ l.topic || '系统' }}</span>
                  <span class="text-ink break-words leading-relaxed min-w-0">{{ l.message }}</span>
                  <div class="md:text-right">
                    <span class="inline-flex items-center px-2.5 py-0.5 rounded-full text-xs font-medium"
                          :class="l.level === 'error' ? 'bg-rose-500/12 text-rose-600 dark:text-rose-300' : l.level === 'warn' ? 'bg-amber-500/12 text-amber-700 dark:text-amber-300' : 'bg-subtle text-ink-muted'">
                      {{ l.level === 'error' ? '错误' : l.level === 'warn' ? '告警' : '正常' }}
                    </span>
                  </div>
                </div>
              </div>
            </div>
          </div>
        </template>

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
      </main>
    </div>

    <!-- Mobile PWA Bottom Navigation (6 Crisp SVG Icons) -->
    <nav class="md:hidden fixed bottom-0 inset-x-0 z-30 bg-surface/92 backdrop-blur-lg border-t border-subtle grid grid-cols-6 pt-1.5 pb-[calc(0.4rem+env(safe-area-inset-bottom))]">
      <button v-for="m in [
        { id: 'tasks', label: '任务', icon: 'tasks' },
        { id: 'import', label: '导入', icon: 'import' },
        { id: 'extract', label: '解压', icon: 'box' },
        { id: 'workbench', label: '整理', icon: 'workbench' },
        { id: 'plugins', label: '插件', icon: 'plugins' },
        { id: 'logs', label: '日志', icon: 'logs' }
      ]" :key="m.id"
        class="flex flex-col items-center justify-center gap-0.5 text-[10.5px] font-medium transition"
        :class="tab === m.id && !activePlugin ? 'text-accent font-semibold' : 'text-ink-muted'"
        @click="switchTab(m.id)">
        <span class="px-2 py-0.5 rounded-full" :class="tab === m.id && !activePlugin ? 'bg-accent/12' : ''">
          <PluginIcon :icon="m.icon" class="w-4 h-4" />
        </span>
        <span>{{ m.label }}</span>
      </button>
    </nav>

    <!-- Task Detail Modal -->
    <div v-if="detailTask" role="dialog" aria-modal="true" class="fixed inset-0 z-50 bg-black/50 backdrop-blur-sm flex items-end sm:items-center justify-center sm:p-4" @click.self="detailTask = null">
      <div class="loom-modal-panel w-full sm:max-w-xl bg-surface rounded-t-2xl sm:rounded-2xl border border-subtle shadow-2xl overflow-hidden">
        <div class="px-5 py-4 border-b border-subtle flex items-center justify-between gap-3">
          <div class="flex items-center gap-2.5 min-w-0">
            <span class="px-2.5 py-0.5 rounded-full text-xs font-semibold bg-accent/12 text-accent">{{ taskKindLabel(detailTask) }}</span>
            <h3 class="font-bold text-base text-ink truncate">任务详情 #{{ detailTask.id }}</h3>
          </div>
          <button class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold text-ink-secondary" @click="detailTask = null">关闭</button>
        </div>
        <div class="p-5 space-y-3.5 text-sm max-h-[70vh] overflow-y-auto loom-scroll">
          <div>
            <div class="text-xs text-ink-muted mb-1">任务名称</div>
            <div class="font-semibold text-ink break-all">{{ detailTask.title }}</div>
          </div>
          <div class="grid grid-cols-2 sm:grid-cols-3 gap-3 rounded-xl bg-subtle/50 border border-subtle p-3 text-xs">
            <div><span class="text-ink-muted block">当前状态</span><span class="font-semibold text-ink">{{ STATUS_LABELS[detailTask.status] || detailTask.status }}</span></div>
            <div><span class="text-ink-muted block">执行阶段</span><span class="font-semibold text-ink">{{ taskStageLabel(detailTask) }}</span></div>
            <div><span class="text-ink-muted block">目标目录</span><span class="font-medium text-ink break-all">{{ detailTask.target_cid ? displayCIDName(detailTask.target_cid, "", "--") : "--" }}</span></div>
            <div><span class="text-ink-muted block">创建时间</span><span class="font-mono text-ink">{{ formatTimeShort(detailTask.created_at) }}</span></div>
            <div><span class="text-ink-muted block">更新时间</span><span class="font-mono text-ink">{{ formatTimeShort(detailTask.updated_at) }}</span></div>
          </div>
          <div>
            <div class="text-xs text-ink-muted mb-1">详细进度 / 返回信息</div>
            <div class="p-3 rounded-xl bg-subtle/50 border border-subtle text-xs text-ink-secondary whitespace-pre-wrap break-all leading-relaxed">{{ detailTask.detail || '暂无详细日志' }}</div>
          </div>
          <div v-if="detailTask.source_uri">
            <div class="text-xs text-ink-muted mb-1">来源地址 / 文件标识</div>
            <div class="p-3 rounded-xl bg-subtle/50 border border-subtle font-mono text-xs text-ink-secondary break-all">{{ detailTask.source_uri }}</div>
          </div>
        </div>
        <div class="px-5 pt-3.5 pb-[calc(0.875rem+env(safe-area-inset-bottom))] sm:pb-3.5 border-t border-subtle bg-subtle/35 flex items-center justify-end gap-2">
          <button v-if="detailTask.target_cid" class="h-9 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold text-ink-secondary" @click="jumpToWorkbench(detailTask.target_cid); detailTask = null">在工作台预览</button>
          <button v-if="detailTask.status === 'done' && isValidCloudCID(detailTask.target_cid)" :disabled="!!organizingTaskIds[detailTask.id]" class="h-9 px-4 rounded-xl bg-emerald-600 hover:bg-emerald-700 text-white text-xs font-semibold disabled:opacity-45" @click="organizeTaskFolder(detailTask)">{{ organizingTaskIds[detailTask.id] ? '整理中...' : '直接整理该目录' }}</button>
          <button v-else-if="detailTask.status === 'paused' || detailTask.status === 'failed'" :disabled="!!busyTaskIds[detailTask.id]" class="h-9 px-4 rounded-xl bg-accent text-accent-fg text-xs font-semibold disabled:opacity-45" @click="resumeTask(detailTask.id); detailTask = null">续跑任务</button>
        </div>
      </div>
    </div>

    <!-- Confirm Execute Modal -->
    <div v-if="confirmExecOpen" class="fixed inset-0 z-50 flex items-end sm:items-center justify-center bg-slate-950/65 backdrop-blur-sm p-0 sm:p-6 overflow-y-auto" @click.self="confirmExecOpen = false">
      <div class="w-full sm:max-w-xl loom-card rounded-t-2xl sm:rounded-2xl border border-subtle shadow-2xl overflow-hidden">
        <div class="px-6 py-4 border-b border-subtle flex items-center justify-between gap-3 bg-surface">
          <div>
            <h3 class="font-bold text-base text-ink">确认执行安全归档</h3>
            <p class="text-xs text-ink-muted mt-0.5">按每批 ≤ 50 项限速执行，支持服务端一键撤回</p>
          </div>
          <button class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold text-ink-secondary" @click="confirmExecOpen = false">关闭</button>
        </div>
        <div class="p-6 space-y-4">
          <div class="grid grid-cols-3 gap-3 text-center">
            <div class="p-3 rounded-xl bg-subtle/70 border border-subtle">
              <div class="text-lg font-bold font-mono num-tabular text-accent">{{ wbExecStats.moveCount }}</div>
              <div class="text-xs text-ink-muted mt-0.5">移动文件</div>
            </div>
            <div class="p-3 rounded-xl bg-subtle/70 border border-subtle">
              <div class="text-lg font-bold font-mono num-tabular text-ink">{{ wbExecStats.renameOnlyCount }}</div>
              <div class="text-xs text-ink-muted mt-0.5">仅改名</div>
            </div>
            <div class="p-3 rounded-xl bg-subtle/70 border border-subtle">
              <div class="text-lg font-bold font-mono num-tabular text-ink">{{ wbExecStats.newDirCount }}</div>
              <div class="text-xs text-ink-muted mt-0.5">涉及目录</div>
            </div>
          </div>
          <div class="rounded-xl bg-subtle/50 border border-subtle px-4 py-3 text-xs text-ink-secondary leading-relaxed">
            将对已勾选的 <strong class="text-ink">{{ selectedWbCount }}</strong> 项安全执行；目标位置：<strong class="text-ink">{{ wbOutputName || (wbOutputCid ? `目录 #${wbOutputCid}` : (rules?.default_output_root_cid ? `默认归档分类库 #${rules.default_output_root_cid}` : '在源目录下按预览结构整理')) }}</strong>。
          </div>
          <div v-if="selectedWbCount > 10" class="space-y-2.5 rounded-xl bg-subtle/60 border border-subtle p-4 text-xs">
            <label class="flex items-center gap-2.5 font-medium text-ink cursor-pointer">
              <input type="checkbox" v-model="wbCanaryMode" class="w-4 h-4 accent-[rgb(var(--accent))]" />
              <span>分批试跑：先动前几项核对效果后再继续全量执行</span>
            </label>
            <div v-if="wbCanaryMode" class="flex items-center gap-2 pl-6">
              <span class="text-ink-muted">首批试跑数量：</span>
              <button class="px-3 py-1 rounded-lg border text-xs font-semibold transition" :class="wbCanaryLimit === 10 ? 'border-accent bg-accent text-accent-fg' : 'border-subtle bg-surface text-ink-secondary'" @click="wbCanaryLimit = 10">10 项</button>
              <button class="px-3 py-1 rounded-lg border text-xs font-semibold transition" :class="wbCanaryLimit === 50 ? 'border-accent bg-accent text-accent-fg' : 'border-subtle bg-surface text-ink-secondary'" @click="wbCanaryLimit = 50">50 项</button>
            </div>
          </div>
          <label v-if="wbExecStats.trashCount > 0" class="flex items-start gap-2.5 rounded-xl bg-rose-500/10 border border-rose-500/25 p-4 text-xs text-rose-600 dark:text-rose-300 cursor-pointer">
            <input type="checkbox" v-model="wbConfirmTrash" class="w-4 h-4 mt-0.5 accent-rose-600 shrink-0" />
            <span>确认将 <strong>{{ wbExecStats.trashCount }}</strong> 个广告/垃圾文件直接移入 115 回收站（同时加入 SHA1 黑名单，不进入回滚方案）</span>
          </label>
        </div>
        <div class="px-6 pt-3.5 pb-[calc(0.875rem+env(safe-area-inset-bottom))] sm:pb-3.5 border-t border-subtle bg-subtle/35 flex justify-end gap-2.5">
          <button class="h-9 px-4 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold text-ink-secondary" @click="confirmExecOpen = false">取消</button>
          <button :disabled="wbExecStats.trashCount > 0 && !wbConfirmTrash" class="h-9 px-5 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold  disabled:opacity-45 transition" @click="executeWorkbench(wbCanaryMode)">确认执行</button>
        </div>
      </div>
    </div>

    <!-- Cloud Extract Password Modal -->
    <div v-if="pwdModalItem" class="fixed inset-0 z-50 flex items-end sm:items-center justify-center bg-slate-950/65 backdrop-blur-sm p-0 sm:p-6 overflow-y-auto" @click.self="pwdModalItem = null">
      <div class="w-full sm:max-w-lg loom-card rounded-t-2xl sm:rounded-2xl border border-subtle shadow-2xl overflow-hidden">
        <div class="px-6 py-4 border-b border-subtle flex items-center justify-between gap-3 bg-surface">
          <h3 class="font-bold text-base text-ink">输入压缩包解压密码</h3>
          <button class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold text-ink-secondary" @click="pwdModalItem = null">关闭</button>
        </div>
        <div class="p-6 space-y-4">
          <div class="rounded-xl bg-subtle/60 border border-subtle px-3.5 py-2.5 text-xs font-mono text-ink-secondary break-all">
            {{ pwdModalItem.original_name }}
          </div>
          <div class="space-y-1.5">
            <label class="text-xs font-medium text-ink">解压密码</label>
            <input v-model="pwdModalInput" type="text" placeholder="请输入压缩包密码，按回车直接重试" class="w-full h-10 px-3.5 rounded-xl text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent text-ink" @keyup.enter="triggerCloudExtract(pwdModalItem, pwdModalInput)" />
          </div>
        </div>
        <div class="px-6 pt-3.5 pb-[calc(0.875rem+env(safe-area-inset-bottom))] sm:pb-3.5 border-t border-subtle bg-subtle/35 flex justify-end gap-2.5">
          <button class="h-9 px-4 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold text-ink-secondary" @click="pwdModalItem = null">取消</button>
          <button class="h-9 px-5 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold  transition" @click="triggerCloudExtract(pwdModalItem, pwdModalInput)">重试云解压</button>
        </div>
      </div>
    </div>

    <!-- Git Plan Pull Modal -->
    <div v-if="gitModalOpen" class="fixed inset-0 z-50 flex items-end sm:items-center justify-center bg-slate-950/65 backdrop-blur-sm p-0 sm:p-6 overflow-y-auto" @click.self="gitModalOpen = false">
      <div class="w-full sm:max-w-2xl max-h-[85vh] sm:max-h-[80vh] loom-card rounded-t-2xl sm:rounded-2xl border border-subtle shadow-2xl overflow-hidden flex flex-col">
        <div class="px-6 py-4 border-b border-subtle flex items-center justify-between gap-3 shrink-0 bg-surface">
          <div>
            <h3 class="font-bold text-base text-ink">从 Git 仓库拉取执行方案</h3>
            <p class="text-xs text-ink-muted mt-0.5">支持公开或私有仓库的 `.loom.plan` 与 `.json` 归档方案</p>
          </div>
          <button class="h-8 px-3.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold text-ink-secondary" @click="gitModalOpen = false">关闭</button>
        </div>
        <div class="p-6 space-y-4 overflow-y-auto loom-scroll flex-1">
          <div class="rounded-xl bg-subtle/60 border border-subtle px-4 py-2.5 text-xs text-ink-secondary flex items-center justify-between gap-3">
            <span class="truncate">匹配源目录：<strong class="text-ink">{{ displayCIDName(wbScanCid, wbScanName, '根目录（默认）') }}</strong></span>
            <span v-if="gitPlanCfg.has_token" class="shrink-0 px-2.5 py-0.5 rounded-full bg-emerald-500/15 text-emerald-600 dark:text-emerald-400 text-xs font-semibold">Token 已保存</span>
          </div>
          <div class="rounded-xl border border-subtle bg-subtle/25 p-4 space-y-3">
            <div class="grid grid-cols-1 sm:grid-cols-12 gap-2.5">
              <input v-model="gitPlanCfg.repo" placeholder="仓库名，如 zaiwuli/loom-plans" class="sm:col-span-6 h-10 px-3.5 rounded-xl text-xs border border-subtle bg-surface focus:outline-none focus:border-accent" />
              <input v-model="gitPlanCfg.branch" placeholder="分支 (main)" class="sm:col-span-3 h-10 px-3.5 rounded-xl text-xs border border-subtle bg-surface focus:outline-none focus:border-accent" />
              <input v-model="gitPlanCfg.plans_dir" placeholder="方案目录 (plans)" class="sm:col-span-3 h-10 px-3.5 rounded-xl text-xs border border-subtle bg-surface focus:outline-none focus:border-accent" />
            </div>
            <div class="flex flex-col sm:flex-row gap-2.5">
              <input v-model="gitPlanCfg.token" type="password" :placeholder="gitPlanCfg.has_token ? '已保存加密 Token（留空不变）' : '私有库只读 Token（公开库留空）'" class="flex-1 h-10 px-3.5 rounded-xl text-xs border border-subtle bg-surface focus:outline-none focus:border-accent" />
              <button :disabled="gitLoading" class="shrink-0 h-10 px-4 rounded-xl bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold disabled:opacity-50 transition" @click="saveGitPlanCfg">{{ gitLoading ? '刷新中...' : '保存并刷新列表' }}</button>
            </div>
          </div>
          <div class="space-y-2 min-h-[200px]">
            <div class="text-xs font-semibold text-ink-secondary">可用方案列表（{{ gitPlanFiles.length }}）</div>
            <div v-if="gitLoading" class="py-12 text-center text-sm text-ink-muted">正在读取方案列表...</div>
            <div v-else-if="!gitPlanFiles.length" class="py-12 text-center text-sm text-ink-muted rounded-xl border border-dashed border-subtle">暂无 .loom.plan 或 .json 方案文件</div>
            <div v-else class="space-y-2">
              <div v-for="f in gitPlanFiles" :key="f.path" class="flex items-center justify-between gap-3 px-4 py-3 rounded-xl border border-subtle bg-surface hover:border-accent transition">
                <span class="text-xs font-mono text-ink truncate">{{ f.name }}</span>
                <button :disabled="gitPulling" class="shrink-0 h-8 px-3.5 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold disabled:opacity-50 transition" @click="pullGitPlan(f.path)">{{ gitPulling ? '拉取中...' : '拉取预览' }}</button>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- Confirm Clear All Tasks Modal -->
    <div v-if="confirmClearTasksOpen" class="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/65 backdrop-blur-sm p-4 sm:p-6 overflow-y-auto" @click.self="confirmClearTasksOpen = false">
      <div class="w-full max-w-md loom-card rounded-2xl border border-subtle shadow-2xl overflow-hidden">
        <div class="px-6 py-4 border-b border-subtle flex items-center justify-between">
          <h3 class="font-bold text-base text-ink">确认清空全部任务？</h3>
          <button class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold text-ink-secondary" @click="confirmClearTasksOpen = false">关闭</button>
        </div>
        <div class="p-6">
          <p class="text-sm text-ink-secondary leading-relaxed">仅清空织机本地的任务列表记录，不会删除 115 网盘或 NAS 本地硬盘中的任何文件。</p>
        </div>
        <div class="px-6 pt-3.5 pb-[calc(0.875rem+env(safe-area-inset-bottom))] sm:pb-3.5 border-t border-subtle bg-subtle/35 flex justify-end gap-2.5">
          <button class="h-9 px-4 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold text-ink-secondary" @click="confirmClearTasksOpen = false">取消</button>
          <button class="h-9 px-5 rounded-lg bg-rose-600 hover:bg-rose-700 text-white text-xs font-semibold transition" @click="clearTasks('all')">确认清空</button>
        </div>
      </div>
    </div>

    <!-- Server-Side Undo History Modal (B5) -->
    <div v-if="undoModalOpen" class="fixed inset-0 z-50 flex items-end sm:items-center justify-center bg-slate-950/65 backdrop-blur-sm p-0 sm:p-6 overflow-y-auto" @click.self="undoModalOpen = false">
      <div class="w-full sm:max-w-2xl max-h-[85vh] sm:max-h-[78vh] loom-card rounded-t-2xl sm:rounded-2xl border border-subtle shadow-2xl overflow-hidden flex flex-col">
        <div class="px-6 py-4 border-b border-subtle flex items-center justify-between gap-3 shrink-0 bg-surface">
          <div>
            <h3 class="font-bold text-base text-ink">服务端一键撤回历史（近 10 次）</h3>
            <p class="text-xs text-ink-muted mt-0.5">按执行批次记录改名与移动操作，可随时一键恢复至执行前位置</p>
          </div>
          <button class="h-8 px-3.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold text-ink-secondary" @click="undoModalOpen = false">关闭</button>
        </div>
        <div class="p-6 overflow-y-auto loom-scroll flex-1 min-h-[240px]">
          <div v-if="!undoRuns.length" class="py-14 text-center text-sm text-ink-muted rounded-xl border border-dashed border-subtle">暂无可撤回的执行记录</div>
          <div v-else class="space-y-2.5">
            <div v-for="u in undoRuns" :key="u.id" class="flex items-center justify-between gap-4 p-4 rounded-xl border border-subtle bg-surface hover:border-strong transition">
              <div class="min-w-0 space-y-1">
                <div class="text-sm font-semibold text-ink truncate">{{ u.summary }}</div>
                <div class="text-xs text-ink-muted font-mono num-tabular">{{ formatTimeShort(u.created_at) }} · 共 {{ u.count }} 项</div>
              </div>
              <button v-if="!u.rolled_back" :disabled="!!undoBusyId" class="shrink-0 h-9 px-4 rounded-lg bg-amber-600 hover:bg-amber-700 text-white text-xs font-semibold disabled:opacity-50 transition" @click="rollbackUndoRun(u.id)">
                {{ undoBusyId === u.id ? '撤回中...' : '一键撤回' }}
              </button>
              <span v-else class="shrink-0 px-2.5 py-1 rounded-full text-xs bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 font-semibold">已撤回</span>
            </div>
          </div>
        </div>
      </div>
    </div>

    <FolderPickerModal
      :open="pickerOpen"
      :initial-mode="pickerOpts.mode"
      :allow-switch="pickerOpts.allowSwitch"
      :initial-cid="pickerOpts.initialCid || p115Form.cloud_root_cid || '0'"
      :initial-path="pickerOpts.initialPath"
      @close="pickerOpen = false"
      @select="onPicked"
    />

    <div v-if="toastMsg" class="fixed top-14 md:top-auto md:bottom-6 inset-x-4 md:inset-x-auto md:right-5 z-50 px-4 py-2.5 rounded-xl bg-slate-900 dark:bg-slate-100 text-white dark:text-slate-900 text-xs font-medium shadow-2xl text-center md:text-left">
      {{ toastMsg }}
    </div>
  </div>
</template>
