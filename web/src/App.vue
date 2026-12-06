<script setup>
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { api } from './api/client'
import FolderPickerModal from './components/FolderPickerModal.vue'
import DualTreePreview from './components/DualTreePreview.vue'
import PluginFormsExtra from './components/PluginFormsExtra.vue'

const TAB_TITLES = { tasks: '任务中心', import: '离线导入', workbench: '整理工作台', plugins: '插件中心', logs: '运行日志' }
const CATEGORY_LABELS = { storage: '存储与连接', ingest: '采集与解压', archive: '整理与归档', notify: '通知与接入' }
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
const sseStatus = ref('connecting') // connected | reconnecting | offline
const plugins = ref([])
const pluginFilter = ref('all')
const pluginQuery = ref('')
const showUpcomingPlugins = ref(false)
const activePlugin = ref(null)
const rules = ref(null)
const p115Form = ref({ cookie: '', cloud_root_cid: '', scan_depth: 3 })
const ocrForm = ref({ enabled: false, endpoint: 'http://loom-ocr:8080' })
const ocrPingStatus = ref('')
const previewInput = ref('')
const previewOutput = ref('')
const logs = ref([])
const logLevelFilter = ref('all')
const logQuery = ref('')
const tasks = ref([])
const magnetText = ref('')
const magnetTargetCid = ref('')
const magnetTargetName = ref('')
const submittingMagnet = ref(false)
const importDropOver = ref(false)
const importFileName = ref('')
const importAutoExtract = ref(true)
const taskKindFilter = ref('') // '' | extract | offline
const taskStatFilter = ref('') // '' | active | attention | failed | completed
const taskQuery = ref('')
const taskPage = ref(1)
const taskPageSize = ref(20)
const confirmClearTasksOpen = ref(false)
const busyTaskIds = ref({})
const unpackForm = ref({ split_photo_set: false, keep_original_archive: true, passwords: [] })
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
const exportDepth = ref(3)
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
const extractingPickcode = ref('')
const pwdModalItem = ref(null)
const pwdModalInput = ref('')
const toastMsg = ref('')
const iconMissing = ref(false)
const pickerOpen = ref(false)
const pickerTarget = ref(null)

let sse = null
let sseRetryTimer = null
let sseBackoffMs = 1500
let localLogSeq = 1
let taskReqSeq = 0
let taskRefreshTimer = null

function showToast(msg) {
  toastMsg.value = msg
  setTimeout(() => { if (toastMsg.value === msg) toastMsg.value = '' }, 3200)
}

function updateThemeColorMeta(t) {
  const meta = document.querySelector('meta[name="theme-color"]')
  if (meta) meta.setAttribute('content', t === 'dark' ? '#0F172A' : '#244A82')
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
  const failed = results.filter((r) => r.status === 'rejected')
  if (results[0].status === 'fulfilled') health.value = results[0].value
  if (results[1].status === 'fulfilled') plugins.value = results[1].value.plugins || []
  if (results[2].status === 'fulfilled') {
    rules.value = results[2].value.rules
    stripPrefixLines.value = (rules.value?.strip_prefixes || []).join('\n')
  }
  if (results[3].status === 'fulfilled') {
    const p115 = results[3].value
    p115Form.value = { cookie: '', cloud_root_cid: p115.cloud_root_cid || '', scan_depth: p115.scan_depth || 3 }
  }
  if (results[4].status === 'fulfilled') {
    const ocr = results[4].value
    ocrForm.value = { enabled: !!ocr.enabled, endpoint: ocr.endpoint || 'http://loom-ocr:8080' }
  }
  if (results[5].status === 'fulfilled') {
    const u = results[5].value
    unpackForm.value = { split_photo_set: !!u.split_photo_set, keep_original_archive: u.keep_original_archive !== false, passwords: u.passwords || [] }
    passwordLines.value = (unpackForm.value.passwords || []).join('\n')
  }
  if (results[6].status === 'fulfilled') tasks.value = results[6].value.items || []
  if (results[7]?.status === 'fulfilled') gitPlanCfg.value = { ...results[7].value, token: '' }
  if (includeLogs && results[8]?.status === 'fulfilled') logs.value = results[8].value.items || []

  if (failed.length) {
    loadError.value = failed[0].reason?.message || '部分数据加载失败，请点击重试'
  }
  syncFromHash()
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
  const tm = h.match(/^#(tasks|import|workbench|plugins|logs)$/i)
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

const upcomingPlugins = computed(() => plugins.value.filter((p) => !p.ready))

const filteredLogs = computed(() => {
  const q = logQuery.value.trim().toLowerCase()
  return logs.value.filter((l) => {
    if (logLevelFilter.value === 'warn_err' && l.level !== 'error' && l.level !== 'warn') return false
    if (!q) return true
    return (l.message || '').toLowerCase().includes(q) || (l.topic || '').toLowerCase().includes(q)
  })
})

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
    if (taskKindFilter.value === 'offline' && t.kind === 'extract') return false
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

const selectedWbCount = computed(() => wbItems.value.filter((x) => x.selected && x.fid).length)
const wbUnmatchedCount = computed(() => wbItems.value.filter((x) => !x.fid).length)
const wbCollisionCount = computed(() => dualTreeRef.value?.collisionCount || 0)
const wbExecStats = computed(() => {
  const outRoot = (wbOutputCid.value || rules.value?.default_output_root_cid || '').trim()
  let moveCount = 0
  let renameOnlyCount = 0
  const dirs = new Set()
  for (const it of wbItems.value) {
    if (!it.selected || !it.fid) continue
    const sub = String(it.target_subdir || '').replace(/^\/+|\/+$/g, '')
    if (sub) dirs.add(sub)
    const willMove = !!sub || (outRoot && outRoot !== (it.source_cid || wbScanCid.value || ''))
    if (willMove) moveCount++
    else if ((it.proposed_name || '').trim() && it.proposed_name !== it.original_name) renameOnlyCount++
  }
  return { moveCount, renameOnlyCount, newDirCount: dirs.size, hasOutputRoot: !!outRoot }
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
  const ts = new Date().toISOString().replace(/[-:T]/g, '').slice(0, 14)
  downloadTextFile(`rollback_${ts}.loom.plan`, wbRollbackPlan.value)
  showToast('已导出回滚方案，重新导入即可恢复本批文件')
}

async function export115Tree() {
  if (exportBusy.value) return
  exportBusy.value = true
  wbTruncateWarn.value = ''
  try {
    const res = await api('/api/v1/plans/export-115', {
      method: 'POST',
      body: { cid: wbScanCid.value || p115Form.value.cloud_root_cid || '0', max_depth: Number(exportDepth.value) || 3 },
      timeoutMs: 90000
    })
    downloadTextFile(res.filename || 'loom.loom.tree', res.encoded)
    if (res.truncated && res.truncate_reason) {
      wbTruncateWarn.value = res.truncate_reason
      showToast(`已导出 ${res.count} 项（已触发目录上限截断，请看页面提示）`)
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
    await loadGitPlanList()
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
  }
}

async function triggerCloudExtract(item, pwd = '') {
  if (!item.pickcode) { showToast('缺少文件提取码'); return }
  if (extractingPickcode.value) return
  extractingPickcode.value = item.pickcode
  try {
    await api('/api/v1/extract/cloud', {
      method: 'POST',
      body: { pickcode: item.pickcode, output_cid: wbOutputCid.value || item.source_cid || '0', password: pwd },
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

function openPicker(cb) {
  pickerTarget.value = cb
  pickerOpen.value = true
}
function onPicked(folder) {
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
  <div class="min-h-screen flex bg-slate-50 dark:bg-slate-950">
    <!-- Desktop Sidebar -->
    <aside class="hidden md:flex flex-col w-60 shrink-0 border-r border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-4 gap-5 sticky top-0 h-screen">
      <div class="flex items-center gap-3 px-2">
        <img v-if="!iconMissing" :src="'/icon-192.png'" alt="Loom" class="w-9 h-9 rounded-xl shadow-md object-cover shrink-0" @error="iconMissing = true" />
        <div v-else class="w-9 h-9 rounded-xl bg-gradient-to-br from-accent to-blue-400 text-white font-extrabold flex items-center justify-center shadow-md shrink-0">L</div>
        <div>
          <div class="font-bold text-base leading-tight">Loom</div>
          <div class="text-xs text-slate-400">{{ health.version }}</div>
        </div>
      </div>

      <nav class="space-y-1 flex-1">
        <div class="px-3 pt-1 pb-1 text-[11px] font-bold uppercase tracking-wider text-slate-400">工作台</div>
        <button v-for="item in [
          { id: 'tasks', label: '任务中心' },
          { id: 'import', label: '离线导入' },
          { id: 'workbench', label: '整理工作台' },
          { id: 'plugins', label: '插件中心' },
          { id: 'logs', label: '运行日志' }
        ]" :key="item.id"
          class="w-full flex items-center justify-between px-3.5 py-2.5 rounded-xl text-sm font-medium transition"
          :class="tab === item.id ? 'bg-accent text-white font-semibold shadow-md shadow-accent/25' : 'text-slate-600 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800'"
          @click="switchTab(item.id)">
          <span>{{ item.label }}</span>
        </button>
      </nav>

      <div class="pt-3 border-t border-slate-200 dark:border-slate-800 flex items-center justify-between text-xs text-slate-500 px-2">
        <span class="flex items-center gap-1.5">
          <span class="w-2 h-2 rounded-full" :class="health.p115_connected ? 'bg-emerald-500' : 'bg-amber-400'"></span>
          {{ health.p115_connected ? '115 在线' : '115 未连接' }}
        </span>
        <span class="font-mono font-semibold text-accent">{{ health.memory_mb }} MB</span>
      </div>
    </aside>

    <!-- Main Column -->
    <div class="flex-1 min-w-0 flex flex-col pb-[calc(5.2rem+env(safe-area-inset-bottom))] md:pb-0">
      <header class="h-14 px-4 sm:px-5 bg-white/90 dark:bg-slate-900/90 backdrop-blur border-b border-slate-200 dark:border-slate-800 sticky top-0 z-20 flex items-center justify-between gap-2">
        <h1 class="font-bold text-base truncate">{{ activePlugin ? activePlugin.name : TAB_TITLES[tab] }}</h1>
        <div class="flex items-center gap-2 shrink-0">
          <span class="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-[11px] font-semibold bg-slate-100 dark:bg-slate-800 text-slate-600 dark:text-slate-300">
            <span class="w-1.5 h-1.5 rounded-full" :class="health.p115_connected ? 'bg-emerald-500' : 'bg-amber-400'"></span>
            {{ health.p115_connected ? '115' : '未连 115' }}
          </span>
          <span class="inline-flex items-center gap-1 px-2 py-1 rounded-full text-[11px] font-medium bg-slate-100 dark:bg-slate-800 text-slate-500 dark:text-slate-400" :title="sseStatus">
            <span class="w-1.5 h-1.5 rounded-full" :class="sseStatus === 'connected' ? 'bg-emerald-500' : 'bg-amber-400 animate-pulse'"></span>
            {{ sseStatus === 'connected' ? '实时' : '重连中' }}
          </span>
          <button v-if="!activePlugin && tab !== 'import'" class="px-3 py-1.5 text-xs font-semibold rounded-lg bg-accent text-white hover:bg-accent-hover shadow-sm" @click="switchTab('import')">+ 新建离线</button>
          <button class="px-3 py-1.5 text-xs font-semibold rounded-lg border border-slate-200 dark:border-slate-700 hover:bg-slate-100 dark:hover:bg-slate-800" @click="toggleTheme">
            {{ theme === 'dark' ? '浅色' : '深色' }}
          </button>
        </div>
      </header>

      <!-- Global 0->1 Onboarding / Error Banner -->
      <div v-if="loadError" class="mx-4 sm:mx-5 mt-4 rounded-xl bg-rose-50 dark:bg-rose-950/50 border border-rose-200 dark:border-rose-800 px-4 py-3 flex items-center justify-between gap-3 text-xs text-rose-700 dark:text-rose-300">
        <span>{{ loadError }}</span>
        <button class="shrink-0 px-3 py-1 rounded-lg bg-rose-600 text-white font-semibold" @click="loadAll(true)">重试</button>
      </div>
      <div v-else-if="!health.p115_connected && (!activePlugin || activePlugin.id !== 'cloud115')"
           class="mx-4 sm:mx-5 mt-4 rounded-xl bg-amber-50 dark:bg-amber-950/40 border border-amber-200 dark:border-amber-800 px-4 py-3 flex items-center justify-between gap-3 text-xs text-amber-800 dark:text-amber-200">
        <span>
          {{ health.cookie_decrypt_error ? '115 Cookie 解密失败（可能更换了 secret.key），请重新保存 Cookie。' : '第一步：先配置 115 网盘 Cookie，即可开始离线下载与智能归档。' }}
        </span>
        <button class="shrink-0 px-3 py-1.5 rounded-lg bg-accent text-white font-semibold hover:bg-accent-hover" @click="openPluginById('cloud115')">去配置 115 →</button>
      </div>

      <!-- Full-Page Plugin Detail Sheet -->
      <div v-if="activePlugin" class="flex-1 flex flex-col">
        <div class="bg-white dark:bg-slate-900 border-b border-slate-200 dark:border-slate-800 px-4 sm:px-5 py-3">
          <div class="max-w-5xl mx-auto flex items-center justify-between gap-3 flex-wrap">
            <div class="flex items-center gap-3">
              <button class="h-9 px-3.5 rounded-lg border border-slate-200 dark:border-slate-700 text-sm font-semibold hover:bg-slate-100 dark:hover:bg-slate-800" @click="closePlugin">← 返回插件中心</button>
              <span class="font-bold text-base">{{ activePlugin.name }}</span>
            </div>
            <div class="flex items-center gap-2.5">
              <button v-if="activePlugin.id === 'cloud115'" class="h-9 px-4 rounded-lg bg-accent text-white text-sm font-semibold hover:bg-accent-hover" @click="saveP115">保存连接</button>
              <button v-else-if="activePlugin.id === 'ocr'" class="h-9 px-4 rounded-lg bg-accent text-white text-sm font-semibold hover:bg-accent-hover" @click="saveOCR">保存配置</button>
              <button v-else-if="['unpack','passwords'].includes(activePlugin.id)" class="h-9 px-4 rounded-lg bg-accent text-white text-sm font-semibold hover:bg-accent-hover" @click="saveUnpack">保存策略</button>
              <button v-else-if="rules && ['storage','regex_rules','naming','categories'].includes(activePlugin.id)"
                      class="h-9 px-4 rounded-lg bg-accent text-white text-sm font-semibold hover:bg-accent-hover" @click="saveRules">保存规则</button>
            </div>
          </div>
        </div>

        <main class="max-w-5xl w-full mx-auto p-4 sm:p-5 space-y-5">
          <!-- 115 Connection -->
          <div v-if="activePlugin.id === 'cloud115'" class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-5 sm:p-6 space-y-4">
            <div>
              <label class="block text-sm font-semibold mb-1.5">115 Cookie</label>
              <input v-model="p115Form.cookie" type="password" placeholder="粘贴完整 Cookie（留空保持不变，服务端 AES-256-GCM 加密存储）" class="w-full h-11 px-3.5 rounded-xl text-base md:text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
            </div>
            <div>
              <label class="block text-sm font-semibold mb-1.5">云根目录 CID</label>
              <div class="flex gap-2">
                <input v-model="p115Form.cloud_root_cid" placeholder="填 0 表示 115 网盘根目录" class="flex-1 min-w-0 h-11 px-3.5 rounded-xl text-base md:text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
                <button class="shrink-0 h-11 px-4 rounded-xl border border-slate-200 dark:border-slate-700 text-sm font-semibold hover:bg-slate-100 dark:hover:bg-slate-800"
                        @click="openPicker(f => p115Form.cloud_root_cid = f.cid)">浏览网盘</button>
              </div>
            </div>
          </div>

          <!-- Standalone OCR -->
          <div v-else-if="activePlugin.id === 'ocr'" class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-5 sm:p-6 space-y-4">
            <label class="flex items-center gap-2.5 text-sm font-semibold cursor-pointer">
              <input type="checkbox" v-model="ocrForm.enabled" class="w-4 h-4 accent-blue-600" />
              <span>启用独立 OCR 服务（容器未启动时自动静默跳过）</span>
            </label>
            <div>
              <label class="block text-sm font-semibold mb-1.5">OCR 服务地址</label>
              <div class="flex gap-2">
                <input v-model="ocrForm.endpoint" placeholder="http://loom-ocr:8080" class="flex-1 min-w-0 h-11 px-3.5 rounded-xl font-mono text-base md:text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
                <button class="shrink-0 h-11 px-4 rounded-xl border border-slate-200 dark:border-slate-700 text-sm font-semibold hover:bg-slate-100 dark:hover:bg-slate-800" @click="pingOCR">检测连接</button>
              </div>
              <p v-if="ocrPingStatus" class="mt-2 text-xs font-medium" :class="ocrPingStatus.startsWith('连接正常') ? 'text-emerald-600 dark:text-emerald-400' : 'text-amber-600 dark:text-amber-400'">{{ ocrPingStatus }}</p>
            </div>
            <div class="p-3.5 rounded-xl bg-slate-50 dark:bg-slate-800/60 border border-slate-200 dark:border-slate-700 space-y-2 text-xs text-slate-600 dark:text-slate-300">
              <div class="flex items-center justify-between gap-2">
                <span>按需启动 OCR：<code>docker compose --profile ocr up -d</code></span>
                <button class="shrink-0 px-2.5 py-1 rounded-lg border border-slate-200 dark:border-slate-700 font-semibold" @click="copyText('docker compose --profile ocr up -d')">复制</button>
              </div>
              <div class="flex items-center justify-between gap-2">
                <span>用完停止释放内存：<code>docker compose stop loom-ocr</code></span>
                <button class="shrink-0 px-2.5 py-1 rounded-lg border border-slate-200 dark:border-slate-700 font-semibold" @click="copyText('docker compose stop loom-ocr')">复制</button>
              </div>
            </div>
          </div>

          <!-- Default Output Library -->
          <div v-else-if="activePlugin.id === 'storage' && rules" class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-5 sm:p-6 space-y-4">
            <div>
              <label class="block text-sm font-semibold mb-1.5">全局默认成品输出目录 CID</label>
              <div class="flex gap-2">
                <input v-model="rules.default_output_root_cid" placeholder="留空表示在源目录原地整理" class="flex-1 min-w-0 h-11 px-3.5 rounded-xl text-base md:text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
                <button class="shrink-0 h-11 px-4 rounded-xl border border-slate-200 dark:border-slate-700 text-sm font-semibold hover:bg-slate-100 dark:hover:bg-slate-800"
                        @click="openPicker(f => rules.default_output_root_cid = f.cid)">浏览网盘</button>
              </div>
            </div>
          </div>

          <!-- Unpack Policy -->
          <div v-else-if="activePlugin.id === 'unpack'" class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-5 sm:p-6 space-y-4">
            <label class="flex items-center gap-2.5 text-sm font-semibold cursor-pointer">
              <input type="checkbox" v-model="unpackForm.keep_original_archive" class="w-4 h-4 accent-blue-600" />
              <span>解压后保留原始压缩包（关闭则归档成功后自动清理原包）</span>
            </label>
            <label class="flex items-center gap-2.5 text-sm font-semibold cursor-pointer">
              <input type="checkbox" v-model="unpackForm.split_photo_set" class="w-4 h-4 accent-blue-600" />
              <span>拆分写真套包中的图片与视频（默认关闭：整包原子归档保留上下文）</span>
            </label>
          </div>

          <!-- Password Book -->
          <div v-else-if="activePlugin.id === 'passwords'" class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-5 sm:p-6 space-y-3">
            <label class="block text-sm font-semibold">解压密码候选库（每行一个，服务端 AES-256-GCM 加密存储）</label>
            <textarea v-model="passwordLines" rows="6" placeholder="每行填写一个常用解压密码，云端解压自动尝试前 3 个" class="w-full p-3 rounded-xl font-mono text-base md:text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950"></textarea>
          </div>

          <!-- Naming Clean Dictionary -->
          <div v-else-if="activePlugin.id === 'naming' && rules" class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-5 sm:p-6 space-y-4">
            <label class="block text-sm font-semibold">冗余前缀/水印清理词库（每行一个）</label>
            <textarea v-model="stripPrefixLines" rows="6" placeholder="每行一个要移除的前缀词或站点标签" class="w-full p-3 rounded-xl text-base md:text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950"></textarea>
          </div>

          <!-- Categories -->
          <div v-else-if="activePlugin.id === 'categories' && rules" class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-5 sm:p-6 space-y-3">
            <div class="flex items-center justify-between">
              <p class="text-xs text-slate-500">支持按关键词匹配归档到对应子目录，关键词用逗号分隔（输入完失焦保存）。</p>
              <button class="h-8 px-3 rounded-lg border border-slate-200 dark:border-slate-700 text-xs font-semibold"
                      @click="rules.categories.push({ id: 'cat_' + Date.now(), name: '新分类', target_path: '新分类', mode: 'keyword_sub', default_action: 'file_move', keywords: [], enabled: true })">+ 新增分类</button>
            </div>
            <div v-for="(cat, idx) in rules.categories" :key="cat.id || idx" class="p-4 rounded-xl bg-slate-50 dark:bg-slate-800/60 border border-slate-200 dark:border-slate-700 space-y-2.5">
              <div class="flex items-center gap-2 flex-wrap">
                <input type="checkbox" v-model="cat.enabled" />
                <input v-model="cat.name" placeholder="分类名称" class="w-36 h-10 px-3 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950 text-base md:text-sm font-semibold" />
                <input v-model="cat.target_path" placeholder="目标子目录路径（如 电影/4K）" class="flex-1 min-w-[150px] h-10 px-3 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950 text-base md:text-sm" />
                <button v-if="!cat.builtin" class="h-10 px-3 rounded-lg text-xs font-semibold text-rose-600 dark:text-rose-400 border border-rose-200 dark:border-rose-800 hover:bg-rose-50 dark:hover:bg-rose-950/50" @click="rules.categories.splice(idx, 1)">删除</button>
              </div>
              <input :value="(cat.keywords || []).join(', ')" @change="cat.keywords = $event.target.value.split(/[,，]/).map(x => x.trim()).filter(Boolean)" placeholder="命中关键词（逗号分隔）" class="w-full h-10 px-3 rounded-lg text-base md:text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
            </div>
          </div>

          <!-- Regex Rules -->
          <div v-else-if="activePlugin.id === 'regex_rules' && rules" class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-5 sm:p-6 space-y-4">
            <div class="p-4 rounded-xl bg-slate-50 dark:bg-slate-800/60 border border-slate-200 dark:border-slate-700 space-y-2.5">
              <div class="text-xs font-semibold text-slate-500">实时试跑清洗规则</div>
              <div class="flex gap-2">
                <input v-model="previewInput" placeholder="输入测试文件名，例如 [xx资源站]2025.08.01_示例.mp4" class="flex-1 min-w-0 h-10 px-3 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950 text-base md:text-sm" @keyup.enter="runRulePreview" />
                <button class="shrink-0 h-10 px-4 rounded-lg bg-accent text-white text-xs font-semibold hover:bg-accent-hover" @click="runRulePreview">试跑</button>
              </div>
              <div v-if="previewOutput" class="text-xs font-mono text-emerald-600 dark:text-emerald-400 break-all">清洗结果：{{ previewOutput }}</div>
            </div>

            <div class="flex items-center justify-between">
              <p class="text-sm text-slate-500">默认正则可自由修改、停用或删除。</p>
              <button class="h-8 px-3 rounded-lg border border-slate-200 dark:border-slate-700 text-xs font-semibold"
                      @click="rules.clean_options.regex_rules.push({ id: 'rx_' + Date.now(), name: '', pattern: '', mode: 'strip', enabled: true })">+ 新增正则</button>
            </div>
            <div v-for="(rx, idx) in rules.clean_options.regex_rules" :key="rx.id || idx" class="p-4 rounded-xl bg-slate-50 dark:bg-slate-800/60 border border-slate-200 dark:border-slate-700 space-y-2.5">
              <div class="flex items-center gap-2 flex-wrap">
                <input type="checkbox" v-model="rx.enabled" />
                <input v-model="rx.name" placeholder="规则名称" class="flex-1 min-w-[140px] h-10 px-3 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950 text-base md:text-sm" />
                <select v-model="rx.mode" class="h-10 px-2.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950 text-base md:text-sm">
                  <option value="strip">清除匹配片段</option>
                  <option value="meaningless">判定无意义主名</option>
                </select>
                <button class="h-10 px-3 rounded-lg text-xs font-semibold text-rose-600 dark:text-rose-400 border border-rose-200 dark:border-rose-800 hover:bg-rose-50 dark:hover:bg-rose-950/50" @click="rules.clean_options.regex_rules.splice(idx, 1)">删除</button>
              </div>
              <input v-model="rx.pattern" placeholder="Go 正则表达式" class="w-full h-10 px-3 rounded-lg font-mono text-base md:text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
            </div>
          </div>

          <div v-else class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-5">
            <PluginFormsExtra
              :plugin-id="activePlugin.id"
              :rules="rules"
              :git-plan-cfg="gitPlanCfg"
              @open-picker="openPicker"
              @save-rules="saveRulesPayload"
              @save-git="saveGitPlanCfg"
              @toast="showToast"
              @jump-workbench="closePlugin(); switchTab('workbench'); aiMenuOpen = true"
            />
          </div>
        </main>
      </div>

      <!-- Main Tab Views -->
      <main v-else class="max-w-6xl w-full mx-auto p-4 sm:p-5 space-y-5">
        <!-- Plugin Center -->
        <template v-if="tab === 'plugins'">
          <div class="flex items-center justify-between gap-3 flex-wrap">
            <div class="flex flex-wrap gap-1.5">
              <button v-for="f in [
                { k: 'all', l: `可用插件 (${plugins.filter(x => x.ready).length})` },
                { k: 'core', l: '常用必配' },
                { k: 'storage', l: '存储与连接' },
                { k: 'ingest', l: '采集与解压' },
                { k: 'archive', l: '整理与归档' },
                { k: 'notify', l: '通知与接入' }
              ]" :key="f.k"
                class="h-8 px-3.5 rounded-full text-xs font-semibold border transition"
                :class="pluginFilter === f.k ? 'bg-accent border-accent text-white' : 'bg-white dark:bg-slate-900 border-slate-200 dark:border-slate-800 text-slate-600 dark:text-slate-300'"
                @click="pluginFilter = f.k">{{ f.l }}</button>
            </div>
            <input v-model="pluginQuery" placeholder="搜索插件..." class="w-full sm:w-60 h-10 px-3.5 rounded-xl text-base md:text-sm border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 outline-none focus:border-accent" />
          </div>

          <div class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3.5">
            <div v-for="p in readyPlugins" :key="p.id"
                 class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-4 flex flex-col gap-3 cursor-pointer hover:border-accent hover:shadow-md transition"
                 @click="openPlugin(p)">
              <div class="flex items-start justify-between gap-2">
                <h3 class="font-bold text-sm">{{ p.name }}</h3>
                <span v-if="p.core" class="px-2 py-0.5 rounded-full text-[11px] font-semibold bg-accent/10 text-accent dark:text-blue-400">必配</span>
              </div>
              <p class="text-xs text-slate-500 dark:text-slate-400 leading-relaxed flex-1">{{ p.desc }}</p>
              <div class="pt-2.5 border-t border-slate-100 dark:border-slate-800 flex items-center justify-between text-xs">
                <span class="text-slate-400">{{ CATEGORY_LABELS[p.category] || p.category }}</span>
                <span class="font-semibold text-accent dark:text-blue-400">配置 →</span>
              </div>
            </div>
          </div>

          <div v-if="upcomingPlugins.length" class="pt-2">
            <button class="text-xs font-semibold text-slate-400 hover:text-slate-600 dark:hover:text-slate-200" @click="showUpcomingPlugins = !showUpcomingPlugins">
              {{ showUpcomingPlugins ? '▼ 收起开发中模块' : `▶ 查看规划中扩展模块 (${upcomingPlugins.length})` }}
            </button>
            <div v-if="showUpcomingPlugins" class="mt-3 grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3 opacity-65">
              <div v-for="p in upcomingPlugins" :key="p.id" class="rounded-2xl bg-white/70 dark:bg-slate-900/60 border border-dashed border-slate-200 dark:border-slate-800 p-4 space-y-1.5">
                <div class="flex items-center justify-between gap-2">
                  <h3 class="font-semibold text-sm">{{ p.name }}</h3>
                  <span class="px-2 py-0.5 rounded-full text-[10px] font-semibold bg-slate-100 dark:bg-slate-800 text-slate-500">规划中</span>
                </div>
                <p class="text-xs text-slate-500">{{ p.desc }}</p>
              </div>
            </div>
          </div>
        </template>

        <!-- Logs View -->
        <template v-else-if="tab === 'logs'">
          <div class="flex items-center justify-between gap-2 flex-wrap">
            <div class="flex gap-1.5">
              <button class="h-8 px-3 rounded-lg text-xs font-semibold border" :class="logLevelFilter === 'all' ? 'bg-accent border-accent text-white' : 'bg-white dark:bg-slate-900 border-slate-200 dark:border-slate-800'" @click="logLevelFilter = 'all'">全部</button>
              <button class="h-8 px-3 rounded-lg text-xs font-semibold border" :class="logLevelFilter === 'warn_err' ? 'bg-rose-600 border-rose-600 text-white' : 'bg-white dark:bg-slate-900 border-slate-200 dark:border-slate-800'" @click="logLevelFilter = 'warn_err'">仅告警与错误</button>
            </div>
            <div class="flex items-center gap-2 w-full sm:w-auto">
              <input v-model="logQuery" placeholder="筛选日志关键词..." class="flex-1 min-w-0 sm:w-52 h-9 px-3 rounded-lg text-base md:text-sm border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900" />
              <button class="shrink-0 h-9 px-3 rounded-lg border border-slate-200 dark:border-slate-800 text-xs font-semibold" @click="refreshLogs">刷新</button>
              <button class="shrink-0 h-9 px-3 rounded-lg border border-slate-200 dark:border-slate-800 text-xs font-semibold" @click="clearServerLogs">清空日志</button>
            </div>
          </div>
          <div class="rounded-2xl bg-slate-950 text-slate-200 p-4 font-mono text-xs space-y-1.5 max-h-[70vh] overflow-y-auto">
            <div v-if="!filteredLogs.length" class="text-slate-500 py-8 text-center">暂无匹配日志（实时流状态：{{ sseStatus === 'connected' ? '已连接' : '重连中' }}）</div>
            <div v-for="l in filteredLogs" :key="l.id" class="flex gap-2 items-start">
              <span class="text-slate-500 shrink-0">[{{ new Date((l.created_at || 0) * 1000).toLocaleTimeString() }}]</span>
              <span class="shrink-0" :class="l.level === 'error' ? 'text-rose-400 font-bold' : l.level === 'warn' ? 'text-amber-400 font-semibold' : 'text-blue-400'">[{{ l.topic }}]</span>
              <span class="break-all min-w-0" :class="l.level === 'error' ? 'text-rose-300' : l.level === 'warn' ? 'text-amber-200' : ''">{{ l.message }}</span>
            </div>
          </div>
        </template>

        <!-- Ark-Style Task Center -->
        <template v-else-if="tab === 'tasks'">
          <!-- Sub-tabs & Quick Actions -->
          <div class="flex items-center justify-between gap-2 flex-wrap">
            <div class="inline-flex p-1 rounded-xl bg-slate-200/70 dark:bg-slate-800 gap-1 text-xs">
              <button v-for="k in [
                { v: '', l: '全部任务' },
                { v: 'extract', l: '解压任务' },
                { v: 'offline', l: '离线任务' }
              ]" :key="k.v"
                class="h-8 px-3.5 rounded-lg font-semibold transition"
                :class="taskKindFilter === k.v ? 'bg-white dark:bg-slate-900 text-accent dark:text-blue-400 shadow-sm' : 'text-slate-500 hover:text-slate-700 dark:hover:text-slate-200'"
                @click="taskKindFilter = k.v; taskPage = 1">{{ k.l }}</button>
            </div>
            <div class="flex items-center gap-2">
              <button class="h-9 px-3 rounded-xl border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 text-xs font-semibold hover:bg-slate-100 dark:hover:bg-slate-800" @click="switchTab('workbench'); scanWorkbench()">扫描云目录</button>
              <button class="h-9 px-3.5 rounded-xl bg-accent text-white text-xs font-semibold hover:bg-accent-hover" @click="switchTab('import')">+ 离线导入</button>
            </div>
          </div>

          <!-- 4 Clickable KPI Stat Tiles -->
          <div class="grid grid-cols-2 md:grid-cols-4 gap-3">
            <button v-for="tile in [
              { k: 'active', label: '进行中', val: taskStats.active, ring: 'border-blue-500 bg-blue-50/60 dark:bg-blue-950/30', num: 'text-blue-600 dark:text-blue-400' },
              { k: 'attention', label: '待处理 / 暂停', val: taskStats.attention, ring: 'border-amber-500 bg-amber-50/60 dark:bg-amber-950/30', num: 'text-amber-600 dark:text-amber-400' },
              { k: 'failed', label: '处理失败', val: taskStats.failed, ring: 'border-rose-500 bg-rose-50/60 dark:bg-rose-950/30', num: 'text-rose-600 dark:text-rose-400' },
              { k: 'completed', label: '已完成', val: taskStats.completed, ring: 'border-emerald-500 bg-emerald-50/60 dark:bg-emerald-950/30', num: 'text-emerald-600 dark:text-emerald-400' }
            ]" :key="tile.k"
              class="rounded-2xl p-4 border text-left transition flex items-center justify-between"
              :class="taskStatFilter === tile.k ? tile.ring : 'bg-white dark:bg-slate-900 border-slate-200 dark:border-slate-800 hover:border-slate-300 dark:hover:border-slate-700'"
              @click="setTaskStatFilter(tile.k)">
              <div>
                <div class="text-xs text-slate-500 font-medium">{{ tile.label }}</div>
                <div class="text-2xl font-bold mt-1 font-mono" :class="tile.num">{{ tile.val }}</div>
              </div>
              <span v-if="taskStatFilter === tile.k" class="text-[11px] font-semibold text-slate-500">已筛选</span>
            </button>
          </div>

          <!-- Precision Task Table & Mobile List -->
          <div class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 overflow-hidden">
            <div class="px-4 py-3 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between gap-2 flex-wrap">
              <div class="flex items-center gap-2 flex-1 min-w-[200px]">
                <input v-model="taskQuery" placeholder="搜索文件名或任务名称..." class="flex-1 min-w-0 max-w-xs h-9 px-3 rounded-lg text-base md:text-xs border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" @input="taskPage = 1" />
                <select v-model="taskStatFilter" class="h-9 px-2.5 rounded-lg text-xs border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" @change="taskPage = 1">
                  <option value="">全部状态</option>
                  <option value="active">进行中</option>
                  <option value="attention">待处理 / 暂停</option>
                  <option value="failed">处理失败</option>
                  <option value="completed">已完成</option>
                </select>
              </div>
              <div class="flex items-center gap-1.5 flex-wrap text-xs">
                <button class="h-8 px-2.5 rounded-lg border border-slate-200 dark:border-slate-700 font-semibold hover:bg-slate-100 dark:hover:bg-slate-800" @click="retryAllFailedTasks">重试失败项</button>
                <button class="h-8 px-2.5 rounded-lg border border-slate-200 dark:border-slate-700 font-semibold hover:bg-slate-100 dark:hover:bg-slate-800" @click="clearTasks('terminal')">清空已结束</button>
                <button class="h-8 px-2.5 rounded-lg border border-rose-200 dark:border-rose-800 text-rose-600 dark:text-rose-400 font-semibold hover:bg-rose-50 dark:hover:bg-rose-950/40" @click="confirmClearTasksOpen = true">清空全部</button>
                <select v-model.number="taskPageSize" class="h-8 px-2 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" @change="taskPage = 1">
                  <option :value="20">20 条/页</option>
                  <option :value="50">50 条/页</option>
                  <option :value="100">100 条/页</option>
                </select>
                <button class="h-8 px-2.5 rounded-lg border border-slate-200 dark:border-slate-700 font-semibold text-accent dark:text-blue-400" @click="refreshTasks">刷新</button>
              </div>
            </div>

            <div v-if="!pagedTasks.length" class="p-12 text-center space-y-2">
              <div class="text-sm font-semibold text-slate-500">暂无匹配的任务记录</div>
              <div class="text-xs text-slate-400">可在「离线导入」粘贴磁链或拖放 .torrent 种子提交任务</div>
            </div>

            <!-- Desktop Precision Table -->
            <div v-else class="hidden md:block overflow-x-auto">
              <table class="w-full text-left border-collapse">
                <thead>
                  <tr class="border-b border-slate-100 dark:border-slate-800 text-[11px] font-semibold uppercase text-slate-400 bg-slate-50/70 dark:bg-slate-950/40">
                    <th class="py-2.5 px-4">任务名称</th>
                    <th class="py-2.5 px-3 w-28">状态</th>
                    <th class="py-2.5 px-3 w-36">更新时间</th>
                    <th class="py-2.5 px-4 text-right w-44">操作</th>
                  </tr>
                </thead>
                <tbody class="divide-y divide-slate-100 dark:divide-slate-800 text-xs">
                  <tr v-for="t in pagedTasks" :key="t.id" class="hover:bg-slate-50/70 dark:hover:bg-slate-800/30">
                    <td class="py-3 px-4 max-w-md">
                      <div class="font-semibold text-sm text-slate-800 dark:text-slate-100 truncate" :title="t.title">{{ t.title }}</div>
                      <div class="text-[11px] text-slate-400 truncate mt-0.5" :title="t.detail">{{ t.detail }}</div>
                    </td>
                    <td class="py-3 px-3">
                      <span class="inline-flex px-2 py-0.5 rounded-full text-[11px] font-semibold"
                            :class="{
                              'bg-blue-100 text-blue-700 dark:bg-blue-900/40 dark:text-blue-300': t.status === 'running' || t.status === 'queued',
                              'bg-amber-100 text-amber-700 dark:bg-amber-900/40 dark:text-amber-300': t.status === 'paused',
                              'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/40 dark:text-emerald-300': t.status === 'done',
                              'bg-rose-100 text-rose-700 dark:bg-rose-900/40 dark:text-rose-300': t.status === 'failed',
                              'bg-slate-100 text-slate-500 dark:bg-slate-800 dark:text-slate-400': t.status === 'canceled'
                            }">{{ STATUS_LABELS[t.status] || t.status }}</span>
                    </td>
                    <td class="py-3 px-3 font-mono text-slate-400">{{ formatTimeShort(t.updated_at || t.created_at) }}</td>
                    <td class="py-3 px-4 text-right">
                      <div class="inline-flex items-center gap-1.5">
                        <button v-if="t.status === 'done'" class="h-7 px-2.5 rounded-lg bg-emerald-600 text-white font-semibold hover:bg-emerald-700" @click="jumpToWorkbench(t.target_cid)">去整理 →</button>
                        <button v-if="t.status === 'paused' || t.status === 'failed'" :disabled="!!busyTaskIds[t.id]" class="h-7 px-2.5 rounded-lg bg-accent text-white font-semibold hover:bg-accent-hover disabled:opacity-50" @click="resumeTask(t.id)">续跑</button>
                        <button v-if="t.status !== 'canceled' && t.status !== 'done'" :disabled="!!busyTaskIds[t.id]" class="h-7 px-2.5 rounded-lg border border-slate-200 dark:border-slate-700 text-slate-600 dark:text-slate-300 font-semibold disabled:opacity-50" @click="cancelTask(t.id)">取消</button>
                      </div>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>

            <!-- Mobile Compact Card List -->
            <div v-if="pagedTasks.length" class="md:hidden divide-y divide-slate-100 dark:divide-slate-800">
              <div v-for="t in pagedTasks" :key="t.id" class="px-4 py-3.5 space-y-2">
                <div class="flex items-center justify-between gap-2">
                  <span class="px-2 py-0.5 rounded-full text-[11px] font-semibold"
                        :class="{
                          'bg-blue-100 text-blue-700 dark:bg-blue-900/40 dark:text-blue-300': t.status === 'running' || t.status === 'queued',
                          'bg-amber-100 text-amber-700 dark:bg-amber-900/40 dark:text-amber-300': t.status === 'paused',
                          'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/40 dark:text-emerald-300': t.status === 'done',
                          'bg-rose-100 text-rose-700 dark:bg-rose-900/40 dark:text-rose-300': t.status === 'failed',
                          'bg-slate-100 text-slate-500 dark:bg-slate-800 dark:text-slate-400': t.status === 'canceled'
                        }">{{ STATUS_LABELS[t.status] || t.status }}</span>
                  <span class="text-[11px] font-mono text-slate-400">{{ formatTimeShort(t.updated_at || t.created_at) }}</span>
                </div>
                <div class="font-semibold text-sm break-all">{{ t.title }}</div>
                <div class="text-xs text-slate-500 break-all">{{ t.detail }}</div>
                <div class="flex items-center gap-2 pt-1">
                  <button v-if="t.status === 'done'" class="h-8 px-3 rounded-lg bg-emerald-600 text-white text-xs font-semibold" @click="jumpToWorkbench(t.target_cid)">去整理 →</button>
                  <button v-if="t.status === 'paused' || t.status === 'failed'" :disabled="!!busyTaskIds[t.id]" class="h-8 px-3 rounded-lg bg-accent text-white text-xs font-semibold disabled:opacity-50" @click="resumeTask(t.id)">续跑</button>
                  <button v-if="t.status !== 'canceled' && t.status !== 'done'" :disabled="!!busyTaskIds[t.id]" class="h-8 px-3 rounded-lg border border-slate-200 dark:border-slate-700 text-xs font-semibold text-slate-600 dark:text-slate-300 disabled:opacity-50" @click="cancelTask(t.id)">取消</button>
                </div>
              </div>
            </div>

            <!-- Pagination Footer -->
            <div class="px-4 py-3 border-t border-slate-100 dark:border-slate-800 flex items-center justify-between text-xs text-slate-500">
              <span>共 {{ filteredTasks.length }} 条</span>
              <div class="flex items-center gap-2">
                <button :disabled="taskPage <= 1" class="h-8 px-3 rounded-lg border border-slate-200 dark:border-slate-700 font-semibold disabled:opacity-40" @click="taskPage--">上一页</button>
                <span class="font-mono">{{ taskPage }} / {{ taskTotalPages }}</span>
                <button :disabled="taskPage >= taskTotalPages" class="h-8 px-3 rounded-lg border border-slate-200 dark:border-slate-700 font-semibold disabled:opacity-40" @click="taskPage++">下一页</button>
              </div>
            </div>
          </div>
        </template>

        <!-- Ark-Style Unified Single-Card Offline Import -->
        <template v-else-if="tab === 'import'">
          <div class="rounded-2xl bg-white dark:bg-slate-900 border transition overflow-hidden"
               :class="importDropOver ? 'border-accent ring-2 ring-accent/30' : 'border-slate-200 dark:border-slate-800'"
               @dragover.prevent="importDropOver = true"
               @dragleave="importDropOver = false"
               @drop.prevent="onImportDrop">
            <div class="px-5 py-4 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between gap-2 flex-wrap">
              <h2 class="font-bold text-base">离线下载导入</h2>
              <span class="text-xs text-slate-400">直接粘贴链接，或拖放 / 上传 .torrent 种子与 .txt 文本</span>
            </div>
            <div class="p-5 space-y-4">
              <div class="flex items-center justify-between gap-2 px-3.5 py-2.5 rounded-xl border border-slate-200 dark:border-slate-700 bg-slate-50/70 dark:bg-slate-950/60">
                <div class="min-w-0">
                  <div class="text-[11px] text-slate-400">115 离线保存目录</div>
                  <div class="text-xs font-semibold truncate">📁 {{ magnetTargetName || (magnetTargetCid ? `目录 #${magnetTargetCid}` : '根目录（默认）') }}</div>
                </div>
                <button class="shrink-0 h-8 px-3 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 text-xs font-semibold hover:bg-slate-100 dark:hover:bg-slate-800" @click="openPicker(f => { magnetTargetCid = f.cid; magnetTargetName = f.name })">选择目录</button>
              </div>

              <div class="space-y-1.5">
                <label class="block text-xs font-semibold text-slate-600 dark:text-slate-300">磁力链接 / 电驴链接 / HTTP / FTP（支持直接拖放 .torrent 种子到此区域）</label>
                <textarea v-model="magnetText" rows="7" placeholder="每行一条链接，自动按 InfoHash 去重并按 10 条/批安全提交 115 离线" class="w-full p-3.5 rounded-xl text-base md:text-sm font-mono border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950 outline-none focus:border-accent"></textarea>
              </div>

              <div class="flex items-center justify-between gap-3 flex-wrap">
                <div class="flex items-center gap-2.5 flex-wrap">
                  <label class="h-9 px-3.5 rounded-xl border border-slate-200 dark:border-slate-700 text-xs font-semibold inline-flex items-center cursor-pointer hover:bg-slate-100 dark:hover:bg-slate-800">
                    上传种子 / 文本
                    <input type="file" accept=".torrent,.txt" class="hidden" @change="onImportFileChange" />
                  </label>
                  <span v-if="importFileName" class="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full bg-blue-50 dark:bg-blue-950/40 text-xs text-accent dark:text-blue-300 font-medium">
                    <span>{{ importFileName }}</span>
                    <button class="font-bold hover:text-rose-500" @click="importFileName = ''">×</button>
                  </span>
                  <label class="inline-flex items-center gap-1.5 text-xs text-slate-600 dark:text-slate-300 cursor-pointer">
                    <input type="checkbox" v-model="importAutoExtract" class="w-4 h-4 accent-blue-600" />
                    <span>完成后自动识别压缩包</span>
                  </label>
                </div>
                <button :disabled="submittingMagnet || !magnetText.trim()" class="h-10 px-5 rounded-xl bg-accent text-white text-sm font-semibold hover:bg-accent-hover disabled:opacity-50" @click="submitMagnets">
                  {{ submittingMagnet ? '提交中...' : '提交离线任务' }}
                </button>
              </div>

              <p class="text-xs text-slate-400">种子文件将在本机解析为标准磁链后提交，不上传原种子文件（上限 2 MiB）。提交后可随时在「任务中心」追踪进度。</p>
            </div>
          </div>
        </template>

        <!-- Interactive Organizer Workbench -->
        <template v-else>
          <div class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-4 sm:p-5 space-y-3">
            <!-- Human-Readable Directory Chips -->
            <div class="grid grid-cols-1 md:grid-cols-2 gap-2.5">
              <div class="flex items-center justify-between gap-2 px-3 py-2 rounded-xl border border-slate-200 dark:border-slate-700 bg-slate-50/70 dark:bg-slate-950/60">
                <div class="min-w-0">
                  <div class="text-[11px] text-slate-400">待整理源目录</div>
                  <div class="text-xs font-semibold truncate">📁 {{ wbScanName || (wbScanCid ? `目录 #${wbScanCid}` : '根目录（默认）') }}</div>
                </div>
                <button class="shrink-0 h-8 px-3 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 text-xs font-semibold hover:bg-slate-100 dark:hover:bg-slate-800" @click="openPicker(f => { wbScanCid = f.cid; wbScanName = f.name })">选择目录</button>
              </div>
              <div class="flex items-center justify-between gap-2 px-3 py-2 rounded-xl border border-slate-200 dark:border-slate-700 bg-slate-50/70 dark:bg-slate-950/60">
                <div class="min-w-0">
                  <div class="text-[11px] text-slate-400">目标成品库（可选）</div>
                  <div class="text-xs font-semibold truncate">📂 {{ wbOutputName || (wbOutputCid ? `目录 #${wbOutputCid}` : (rules?.default_output_root_cid ? `默认成品库 #${rules.default_output_root_cid}` : '在源目录下按预览结构整理')) }}</div>
                </div>
                <div class="flex items-center gap-1 shrink-0">
                  <button v-if="wbOutputCid" class="h-8 px-2 rounded-lg text-xs text-slate-400 hover:text-slate-600" title="清空成品库" @click="wbOutputCid = ''; wbOutputName = ''">清空</button>
                  <button class="h-8 px-3 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 text-xs font-semibold hover:bg-slate-100 dark:hover:bg-slate-800" @click="openPicker(f => { wbOutputCid = f.cid; wbOutputName = f.name })">选成品库</button>
                </div>
              </div>
            </div>

            <!-- Primary Actions Row + Collapsible AI Plan Drawer -->
            <div class="flex items-center justify-between gap-2 flex-wrap">
              <div class="flex items-center gap-2">
                <button class="h-9 px-3 rounded-xl border border-indigo-200 dark:border-indigo-800 text-indigo-600 dark:text-indigo-300 text-xs font-semibold hover:bg-indigo-50 dark:hover:bg-indigo-950/40" @click="aiMenuOpen = !aiMenuOpen">
                  AI 外部方案 {{ aiMenuOpen ? '▴' : '▾' }}
                </button>
                <button class="text-[11px] text-slate-400 hover:text-slate-600" @click="showRawCidInput = !showRawCidInput">{{ showRawCidInput ? '收起手动 CID' : '手动填 CID' }}</button>
              </div>
              <div class="flex gap-2">
                <button :disabled="wbScanning" class="h-10 px-4 rounded-xl border border-slate-200 dark:border-slate-700 text-sm font-semibold hover:bg-slate-100 dark:hover:bg-slate-800 disabled:opacity-50" @click="scanWorkbench">
                  {{ wbScanning ? '扫描中...' : '扫描预览' }}
                </button>
                <button :disabled="wbExecuting || !selectedWbCount || wbCollisionCount > 0" class="h-10 px-4 rounded-xl bg-accent text-white text-sm font-semibold hover:bg-accent-hover disabled:opacity-50" @click="confirmExecOpen = true">
                  {{ wbExecuting ? (wbExecProgress.total ? `执行中 ${wbExecProgress.done}/${wbExecProgress.total}` : '执行中...') : `执行安全归档 (${selectedWbCount})` }}
                </button>
              </div>
            </div>

            <!-- Optional Manual CID Input -->
            <div v-if="showRawCidInput" class="grid grid-cols-1 md:grid-cols-2 gap-2 pt-1">
              <input v-model="wbScanCid" placeholder="手动输入源目录 CID（留空用根目录）" class="h-9 px-3 rounded-lg text-base md:text-xs border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" @input="wbScanName = ''" />
              <input v-model="wbOutputCid" placeholder="手动输入目标成品库 CID" class="h-9 px-3 rounded-lg text-base md:text-xs border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" @input="wbOutputName = ''" />
            </div>

            <!-- Collapsible AI Plan Tools -->
            <div v-if="aiMenuOpen" class="pt-2.5 border-t border-slate-100 dark:border-slate-800 flex items-center gap-2 flex-wrap text-xs">
              <div class="inline-flex items-center gap-1 rounded-lg border border-slate-200 dark:border-slate-700 px-2 h-9">
                <span class="text-slate-400">深度</span>
                <select v-model="exportDepth" class="bg-transparent font-semibold focus:outline-none">
                  <option :value="1">1层</option>
                  <option :value="2">2层</option>
                  <option :value="3">3层</option>
                  <option :value="4">4层</option>
                  <option :value="5">5层</option>
                </select>
              </div>
              <button :disabled="exportBusy" class="h-9 px-3 rounded-lg border border-slate-200 dark:border-slate-700 font-semibold hover:bg-slate-100 dark:hover:bg-slate-800 disabled:opacity-50" @click="export115Tree">{{ exportBusy ? '导出中...' : '导出脱敏目录清单' }}</button>
              <label class="h-9 px-3 rounded-lg border border-slate-200 dark:border-slate-700 font-semibold hover:bg-slate-100 dark:hover:bg-slate-800 inline-flex items-center cursor-pointer">
                转码外部 .txt
                <input type="file" accept=".txt" class="hidden" @change="onUploadTxtEncode" />
              </label>
              <label class="h-9 px-3 rounded-lg border border-slate-200 dark:border-slate-700 font-semibold hover:bg-slate-100 dark:hover:bg-slate-800 inline-flex items-center cursor-pointer">
                导入本地方案
                <input type="file" accept=".plan,.json,.txt,.loom.plan" class="hidden" @change="onUploadPlanFile" />
              </label>
              <button class="h-9 px-3 rounded-lg bg-indigo-600 text-white font-semibold hover:bg-indigo-700" @click="openGitPlanModal">从 Git 仓库拉取</button>
            </div>
          </div>

          <!-- Plan Summary / Truncation / Unmatched Notices -->
          <div v-if="wbPlanSummary" class="rounded-2xl bg-indigo-50/80 dark:bg-indigo-950/40 border border-indigo-200 dark:border-indigo-800 px-4 py-2.5 text-xs text-indigo-800 dark:text-indigo-200">
            <strong>方案说明：</strong>{{ wbPlanSummary }}
          </div>
          <div v-if="wbTruncateWarn" class="rounded-2xl bg-amber-50 dark:bg-amber-950/40 border border-amber-200 dark:border-amber-800 px-4 py-2.5 flex items-center justify-between gap-2 text-xs text-amber-800 dark:text-amber-200">
            <span>⚠️ {{ wbTruncateWarn }}</span>
            <button class="shrink-0 font-semibold" @click="wbTruncateWarn = ''">知道了</button>
          </div>
          <div v-if="wbUnmatchedCount > 0" class="rounded-2xl bg-amber-50 dark:bg-amber-950/40 border border-amber-200 dark:border-amber-800 px-4 py-2.5 text-xs text-amber-800 dark:text-amber-200">
            有 <strong>{{ wbUnmatchedCount }}</strong> 项未在当前 115 源目录中找到，已自动跳过并禁止勾选；请确认上方「待整理源目录」是否与导出目录树时一致。
          </div>

          <!-- Dismissible Failure Details Card -->
          <div v-if="wbErrors.length" class="rounded-2xl bg-rose-50 dark:bg-rose-950/40 border border-rose-200 dark:border-rose-800 p-4 space-y-2">
            <div class="flex items-center justify-between gap-2 flex-wrap">
              <span class="text-xs font-bold text-rose-700 dark:text-rose-300">上次执行有 {{ wbErrors.length }} 条报错（已标红失败项）：</span>
              <div class="flex items-center gap-2">
                <button v-if="wbFailedIds.length" :disabled="wbExecuting" class="h-7 px-2.5 rounded-lg bg-rose-600 text-white text-xs font-semibold disabled:opacity-50" @click="executeWorkbench(false, true)">仅重试失败项</button>
                <button class="text-xs text-rose-600 dark:text-rose-400 font-semibold" @click="wbErrors = []">关闭</button>
              </div>
            </div>
            <ul class="text-xs text-rose-700 dark:text-rose-300 space-y-1 list-disc pl-4">
              <li v-for="(err, i) in wbErrors" :key="i" class="break-all">{{ err }}</li>
            </ul>
          </div>

          <!-- Trial Batch Resume / Rollback Banner -->
          <div v-if="wbCanaryPausedCount > 0" class="rounded-2xl p-4 flex items-center justify-between gap-3 flex-wrap text-xs border"
               :class="wbCanaryHadFailed ? 'bg-amber-50 dark:bg-amber-950/40 border-amber-300 dark:border-amber-800 text-amber-900 dark:text-amber-200' : 'bg-emerald-50 dark:bg-emerald-950/40 border-emerald-200 dark:border-emerald-800 text-emerald-800 dark:text-emerald-200'">
            <span>
              {{ wbCanaryHadFailed ? '第 1 批试跑存在部分失败，请先查看上方报错并检查 115 目录效果；' : '第 1 批试跑已顺利完成，请去 115 看一眼效果；' }}
              确认没问题后可继续执行余下 <strong>{{ wbCanaryPausedCount }}</strong> 项。
            </span>
            <div class="flex items-center gap-2 flex-wrap">
              <button v-if="wbRollbackPlan" class="h-9 px-3 rounded-xl border border-current/30 font-semibold" @click="downloadRollbackPlan">导出本批回滚方案</button>
              <button :disabled="wbExecuting" class="h-9 px-4 rounded-xl text-white font-semibold disabled:opacity-50" :class="wbCanaryHadFailed ? 'bg-amber-600 hover:bg-amber-700' : 'bg-emerald-600 hover:bg-emerald-700'" @click="wbCanaryMode = false; confirmExecOpen = true">确认继续余下批次</button>
            </div>
          </div>
          <div v-else-if="wbRollbackPlan" class="rounded-2xl bg-slate-50 dark:bg-slate-800/60 border border-slate-200 dark:border-slate-700 px-4 py-2.5 flex items-center justify-between gap-2 text-xs text-slate-600 dark:text-slate-300">
            <span>刚完成一批归档，如需撤回可导出回滚方案后重新导入恢复。</span>
            <button class="shrink-0 h-8 px-3 rounded-lg border border-slate-300 dark:border-slate-600 font-semibold hover:bg-white dark:hover:bg-slate-900" @click="downloadRollbackPlan">导出回滚方案</button>
          </div>

          <div v-if="!wbItems.length" class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-10 text-center text-sm text-slate-400">
            选好「待整理源目录」后点「扫描预览」即可直接整理；如需用外部 AI 规划目录，可展开「AI 外部方案」导出清单或拉取方案。
          </div>
          <DualTreePreview v-else ref="dualTreeRef" :items="wbItems" :bundle-labels="BUNDLE_LABELS" :extracting-pickcode="extractingPickcode" :failed-ids="wbFailedIds" @reset="resetWorkbenchPlan" @extract="triggerCloudExtract" @select-all="setAllWbSelected" />
        </template>
      </main>
    </div>

    <!-- Mobile PWA Bottom Navigation -->
    <nav class="md:hidden fixed bottom-0 inset-x-0 z-30 bg-white/95 dark:bg-slate-900/95 backdrop-blur border-t border-slate-200 dark:border-slate-800 grid grid-cols-5 pb-[env(safe-area-inset-bottom)]">
      <button v-for="m in [
        { id: 'tasks', label: '任务' },
        { id: 'import', label: '导入' },
        { id: 'workbench', label: '整理' },
        { id: 'plugins', label: '插件' },
        { id: 'logs', label: '日志' }
      ]" :key="m.id"
        class="py-2.5 text-xs font-semibold flex flex-col items-center justify-center"
        :class="tab === m.id ? 'text-accent dark:text-blue-400' : 'text-slate-500'"
        @click="switchTab(m.id)">
        {{ m.label }}
      </button>
    </nav>

    <!-- Confirm Execute Modal -->
    <div v-if="confirmExecOpen" class="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/50 backdrop-blur-sm p-4" @click.self="confirmExecOpen = false">
      <div class="w-full max-w-sm rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-5 space-y-4 shadow-2xl">
        <h3 class="font-bold text-base">确认执行安全归档？</h3>
        <div class="grid grid-cols-3 gap-2 text-center">
          <div class="p-2 rounded-xl bg-slate-50 dark:bg-slate-800/70">
            <div class="text-base font-bold text-accent dark:text-blue-400">{{ wbExecStats.moveCount }}</div>
            <div class="text-[11px] text-slate-500">移动文件</div>
          </div>
          <div class="p-2 rounded-xl bg-slate-50 dark:bg-slate-800/70">
            <div class="text-base font-bold">{{ wbExecStats.renameOnlyCount }}</div>
            <div class="text-[11px] text-slate-500">仅改名</div>
          </div>
          <div class="p-2 rounded-xl bg-slate-50 dark:bg-slate-800/70">
            <div class="text-base font-bold">{{ wbExecStats.newDirCount }}</div>
            <div class="text-[11px] text-slate-500">涉及子目录</div>
          </div>
        </div>
        <p class="text-xs text-slate-500 leading-relaxed">
          将对已勾选的 <strong>{{ selectedWbCount }}</strong> 项按每批 ≤ 50 项、批间 1.5 秒节流安全执行；目标位置：<strong>{{ wbOutputName || (wbOutputCid ? `目录 #${wbOutputCid}` : (rules?.default_output_root_cid ? `默认成品库 #${rules.default_output_root_cid}` : '在源目录下按预览结构整理')) }}</strong>。
        </p>
        <div v-if="selectedWbCount > 10" class="space-y-2 rounded-xl bg-slate-50 dark:bg-slate-800/60 p-3 text-xs">
          <label class="flex items-center gap-2 font-medium text-slate-700 dark:text-slate-200 cursor-pointer">
            <input type="checkbox" v-model="wbCanaryMode" class="w-4 h-4 accent-blue-600" />
            <span>分批试跑：先动前几项，你去 115 看一眼没问题再继续</span>
          </label>
          <div v-if="wbCanaryMode" class="flex items-center gap-2 pl-6">
            <span class="text-slate-400">首批试跑数量：</span>
            <button class="px-2 py-0.5 rounded-md border font-semibold" :class="wbCanaryLimit === 10 ? 'border-accent bg-accent text-white' : 'border-slate-300 dark:border-slate-600'" @click="wbCanaryLimit = 10">10 项</button>
            <button class="px-2 py-0.5 rounded-md border font-semibold" :class="wbCanaryLimit === 50 ? 'border-accent bg-accent text-white' : 'border-slate-300 dark:border-slate-600'" @click="wbCanaryLimit = 50">50 项</button>
          </div>
        </div>
        <div class="flex justify-end gap-2">
          <button class="h-9 px-3.5 rounded-lg border border-slate-200 dark:border-slate-700 text-sm font-semibold" @click="confirmExecOpen = false">取消</button>
          <button class="h-9 px-4 rounded-lg bg-accent text-white text-sm font-semibold hover:bg-accent-hover" @click="executeWorkbench(wbCanaryMode)">确认执行</button>
        </div>
      </div>
    </div>

    <!-- Inline Cloud Extract Password Modal (Replaces window.prompt) -->
    <div v-if="pwdModalItem" class="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/50 backdrop-blur-sm p-4" @click.self="pwdModalItem = null">
      <div class="w-full max-w-sm rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-5 space-y-4 shadow-2xl">
        <h3 class="font-bold text-base">输入压缩包解压密码</h3>
        <p class="text-xs text-slate-500 break-all">文件：{{ pwdModalItem.original_name }}</p>
        <input v-model="pwdModalInput" type="text" placeholder="请输入解压密码" class="w-full h-11 px-3 rounded-xl text-base md:text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" @keyup.enter="triggerCloudExtract(pwdModalItem, pwdModalInput)" />
        <div class="flex justify-end gap-2">
          <button class="h-9 px-3.5 rounded-lg border border-slate-200 dark:border-slate-700 text-sm font-semibold" @click="pwdModalItem = null">取消</button>
          <button class="h-9 px-4 rounded-lg bg-accent text-white text-sm font-semibold hover:bg-accent-hover" @click="triggerCloudExtract(pwdModalItem, pwdModalInput)">重试云解压</button>
        </div>
      </div>
    </div>

    <!-- Git Plan Pull Modal -->
    <div v-if="gitModalOpen" class="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/50 backdrop-blur-sm p-4" @click.self="gitModalOpen = false">
      <div class="w-full max-w-md rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-5 space-y-4 shadow-2xl">
        <div class="flex items-center justify-between">
          <h3 class="font-bold text-base">从 Git 仓库一键拉取执行方案</h3>
          <button class="text-xs text-slate-400 hover:text-slate-600" @click="gitModalOpen = false">关闭</button>
        </div>
        <div class="rounded-xl bg-slate-50 dark:bg-slate-800/60 px-3 py-2 text-xs text-slate-600 dark:text-slate-300 flex items-center justify-between gap-2">
          <span class="truncate">匹配目标目录：<strong>{{ wbScanName || (wbScanCid ? `目录 #${wbScanCid}` : '根目录（默认）') }}</strong></span>
          <span v-if="gitPlanCfg.has_token" class="shrink-0 px-2 py-0.5 rounded bg-emerald-100 text-emerald-700 dark:bg-emerald-900/40 dark:text-emerald-300 text-[10px] font-semibold">Token 已保存</span>
        </div>
        <div class="space-y-2.5">
          <input v-model="gitPlanCfg.repo" placeholder="仓库名，如 zaiwuli/loom-plans" class="w-full h-10 px-3 rounded-lg text-base md:text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
          <div class="flex gap-2">
            <input v-model="gitPlanCfg.branch" placeholder="分支 (main)" class="w-28 h-10 px-3 rounded-lg text-base md:text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
            <input v-model="gitPlanCfg.plans_dir" placeholder="方案目录 (plans)" class="flex-1 min-w-0 h-10 px-3 rounded-lg text-base md:text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
            <button :disabled="gitLoading" class="shrink-0 h-10 px-3 rounded-lg bg-accent text-white text-xs font-semibold disabled:opacity-50" @click="saveGitPlanCfg">保存并刷新</button>
          </div>
          <input v-model="gitPlanCfg.token" type="password" :placeholder="gitPlanCfg.has_token ? '已保存加密 Token（留空保持不变，输入则覆盖）' : '私有库只读 Token（公开库留空，加密存储）'" class="w-full h-10 px-3 rounded-lg text-base md:text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
        </div>
        <div class="border-t border-slate-200 dark:border-slate-800 pt-3 max-h-60 overflow-y-auto space-y-1.5">
          <div v-if="gitLoading" class="py-6 text-center text-xs text-slate-400">正在读取仓库方案列表...</div>
          <div v-else-if="!gitPlanFiles.length" class="py-6 text-center text-xs text-slate-400">暂无 .loom.plan 或 .json 执行文件</div>
          <div v-for="f in gitPlanFiles" :key="f.path" class="flex items-center justify-between gap-2 px-3 py-2 rounded-xl border border-slate-200 dark:border-slate-800">
            <span class="text-xs font-mono truncate">{{ f.name }}</span>
            <button :disabled="gitPulling" class="shrink-0 px-2.5 py-1 rounded-lg bg-accent text-white text-xs font-semibold disabled:opacity-50" @click="pullGitPlan(f.path)">{{ gitPulling ? '拉取中...' : '拉取预览' }}</button>
          </div>
        </div>
      </div>
    </div>

    <!-- Confirm Clear All Tasks Modal -->
    <div v-if="confirmClearTasksOpen" class="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/50 backdrop-blur-sm p-4" @click.self="confirmClearTasksOpen = false">
      <div class="w-full max-w-xs rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-5 space-y-4 shadow-2xl">
        <h3 class="font-bold text-base">确认清空全部任务？</h3>
        <p class="text-xs text-slate-500 leading-relaxed">仅清空 Loom 本地的任务列表记录，不会删除 115 网盘里已经下载好的文件。</p>
        <div class="flex justify-end gap-2">
          <button class="h-9 px-3.5 rounded-lg border border-slate-200 dark:border-slate-700 text-xs font-semibold" @click="confirmClearTasksOpen = false">取消</button>
          <button class="h-9 px-4 rounded-lg bg-rose-600 text-white text-xs font-semibold" @click="clearTasks('all')">确认清空</button>
        </div>
      </div>
    </div>

    <FolderPickerModal :open="pickerOpen" :initial-cid="p115Form.cloud_root_cid || '0'" @close="pickerOpen = false" @select="onPicked" />

    <div v-if="toastMsg" class="fixed bottom-[calc(4.6rem+env(safe-area-inset-bottom))] md:bottom-6 inset-x-4 md:inset-x-auto md:right-5 z-50 px-4 py-2.5 rounded-xl bg-slate-900 dark:bg-slate-100 text-white dark:text-slate-900 text-sm font-medium shadow-xl text-center md:text-left">
      {{ toastMsg }}
    </div>
  </div>
</template>
