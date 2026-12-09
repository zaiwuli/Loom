<script setup>
import { ref, computed, watch, onMounted, onUnmounted, onActivated, onDeactivated } from 'vue'
import { api } from '../api/client'
import { displayCIDName } from '../api/cidNames'
import SimplePlanList from './SimplePlanList.vue'
import DualTreePreview from './DualTreePreview.vue'
import PluginIcon from './PluginIcon.vue'
import ToggleSwitch from './ToggleSwitch.vue'
import { pushOverlay, popOverlay } from '../utils/overlayStack'

const props = defineProps({
  rules: { type: Object, default: null },
  p115RootCid: { type: String, default: '' },
  defaultScanCid: { type: String, default: '' },
  defaultScanName: { type: String, default: '' },
  gitPlanCfg: { type: Object, required: true },
  undoRuns: { type: Array, default: () => [] }
})

const emit = defineEmits(['open-picker', 'toast', 'refresh-tasks', 'reload-meta', 'update:gitPlanCfg'])

const BUNDLE_LABELS = {
  single_video: '单视频',
  multi_video: '多视频合集',
  optical_disc: '蓝光/DVD 原盘',
  gallery: '纯图集',
  photo_set: '写真套包',
  archive: '压缩包',
  mixed: '混合目录'
}

const scanCid = ref(props.defaultScanCid || '')
const scanName = ref(props.defaultScanName || '')
const outputCid = ref('')
const outputName = ref('')

const items = ref([])
const originalSnapshot = ref([])
const sessionKey = ref(0)
const activePreviewRef = ref(null)

// Default to beginner-friendly simple list; power users can switch to dual-pane anytime
const workspaceMode = ref('simple') // simple | dual
const previewViewMode = ref('list') // list | grid (used in dual mode)

try {
  const savedWs = localStorage.getItem('loom_wb_mode')
  if (savedWs === 'simple' || savedWs === 'dual') workspaceMode.value = savedWs
  const savedView = localStorage.getItem('loom_wb_dst_view')
  if (savedView === 'list' || savedView === 'grid') previewViewMode.value = savedView
} catch {}

function setWorkspaceMode(mode) {
  workspaceMode.value = mode
  try {
    localStorage.setItem('loom_wb_mode', mode)
  } catch {}
}

function setPreviewViewMode(mode) {
  previewViewMode.value = mode
  try {
    localStorage.setItem('loom_wb_dst_view', mode)
  } catch {}
}

const scanning = ref(false)
const executing = ref(false)
const recomputing = ref(false)
const exportBusy = ref(false)
const execProgress = ref({ done: 0, total: 0 })

const canaryMode = ref(true)
const canaryLimit = ref(10)
const canaryExpanded = ref(false)
const canaryPausedCount = ref(0)
const canaryHadFailed = ref(false)
const riskHaltedRemaining = ref(0)

const confirmExecOpen = ref(false)
const confirmTrash = ref(false)
const confirmReview = ref(false)
const lastCompletionReceipt = ref(null) // { succeeded, failed, undoRunId, targetLabel }

const planSummary = ref('')
const pendingRulePatch = ref(null)
const applyingRulePatch = ref(false)
const resolvingIndex = ref(false)
const lastIndexMeta = ref(null)
const truncateWarn = ref('')
const errors = ref([])
const failedIds = ref([])
const rollbackPlan = ref('')
const lastUndoRunId = ref('')
const rootScanWarn = ref(false)

const toolsMenuOpen = ref(false)
const toolsWrapRef = ref(null)
const externalPlanModalOpen = ref(false)
const gitConfigExpanded = ref(false)
const showRawCidInput = ref(false)
const exportDepth = ref(0)

const gitLoading = ref(false)
const gitPulling = ref(false)
const gitPushing = ref(false)
const gitDeletingPath = ref('')
const gitClearingAll = ref(false)
const confirmClearGit = ref(false)
const gitPushResult = ref(null) // { path, count, html_url, ai_prompt }
const gitPlanFiles = ref([])
const gitTreeFiles = ref([])
const activeGitPlanPath = ref('')
const activeGitTreePath = ref('')

const undoBusyId = ref('')

const extractingPickcode = ref('')
const pwdModalItem = ref(null)
const pwdModalInput = ref('')

let uidSeq = 1
function tagItems(list) {
  return (list || []).map((it) => ({ ...it, _uid: it._uid || `wb_${uidSeq++}` }))
}

watch(
  () => [props.defaultScanCid, props.defaultScanName],
  ([cid, name]) => {
    if (cid && !scanCid.value) {
      scanCid.value = cid
      scanName.value = name || ''
    }
  },
  { immediate: true }
)

function isActionableItem(x) {
  return Boolean(x && !x.locked && (x.fid || x.deferred_fid))
}

const deferredFidCount = computed(() => items.value.filter((x) => !x.fid && x.deferred_fid).length)
const selectedCount = computed(() => items.value.filter((x) => x.selected && isActionableItem(x)).length)
const collisionCount = computed(() => activePreviewRef.value?.collisionCount || 0)
const outputDisplayLabel = computed(() =>
  displayCIDName(outputCid.value || props.rules?.default_output_root_cid, outputName.value, '原文件夹内分类')
)
const sourceDisplayLabel = computed(() =>
  scanCid.value ? displayCIDName(scanCid.value, scanName.value, '已选文件夹') : ''
)

const selectedTrashItems = computed(() =>
  items.value.filter((x) => x.selected && isActionableItem(x) && x.action_type === 'trash')
)

const execStats = computed(() => {
  const outRoot = (outputCid.value || props.rules?.default_output_root_cid || '').trim()
  let moveCount = 0
  let renameOnlyCount = 0
  let trashCount = 0
  let reviewCount = 0
  const dirs = new Set()
  for (const it of items.value) {
    if (!it.selected || !isActionableItem(it)) continue
    if (it.review_required) reviewCount++
    if (it.action_type === 'trash') {
      trashCount++
      continue
    }
    const sub = String(it.target_subdir || '').replace(/^\/+|\/+$/g, '')
    if (sub) dirs.add(sub)
    const willMove = !!sub || (outRoot && outRoot !== (it.source_cid || scanCid.value || ''))
    if (willMove) moveCount++
    else if ((it.proposed_name || '').trim() && it.proposed_name !== it.original_name) renameOnlyCount++
  }
  return { moveCount, renameOnlyCount, trashCount, reviewCount, newDirCount: dirs.size, hasOutputRoot: !!outRoot }
})

function pickSourceFolder() {
  emit('open-picker', (f) => {
    scanCid.value = f.cid
    scanName.value = f.name
    rootScanWarn.value = f.cid === '0'
    items.value = []
    lastCompletionReceipt.value = null
  })
}

function quickScanDefault() {
  if (!props.defaultScanCid) {
    pickSourceFolder()
    return
  }
  scanCid.value = props.defaultScanCid
  scanName.value = props.defaultScanName || '解压输出'
  rootScanWarn.value = false
  scan()
}

async function loadSnapshotIfEmpty() {
  if (items.value.length) return
  try {
    const sRes = await api('/api/v1/workbench/snapshot')
    if (sRes.has_snapshot && Array.isArray(sRes.items) && sRes.items.length) {
      if (sRes.source_cid && !scanCid.value) scanCid.value = sRes.source_cid
      items.value = tagItems(sRes.items)
      originalSnapshot.value = JSON.parse(JSON.stringify(items.value))
      sessionKey.value++
    }
  } catch {}
}

async function scan(overrideCid = null) {
  if (overrideCid !== null) {
    scanCid.value = overrideCid
    scanName.value = ''
  }
  if (!scanCid.value) {
    pickSourceFolder()
    return
  }
  if (scanning.value) return
  scanning.value = true
  rootScanWarn.value = false
  errors.value = []
  failedIds.value = []
  planSummary.value = ''
  activeGitPlanPath.value = ''
  truncateWarn.value = ''
  riskHaltedRemaining.value = 0
  lastCompletionReceipt.value = null
  try {
    const res = await api('/api/v1/workbench/scan', {
      method: 'POST',
      body: { cid: scanCid.value },
      timeoutMs: 180000
    })
    items.value = tagItems(res.items)
    originalSnapshot.value = JSON.parse(JSON.stringify(items.value))
    sessionKey.value++
    canaryPausedCount.value = 0
    canaryHadFailed.value = false
    truncateWarn.value = res.truncated ? res.truncate_reason || '该目录较大，本次已按安全上限分批扫描，整理完当前批次后再点扫描即可继续' : ''
    if (items.value.length === 0) {
      emit('toast', res.truncated ? '当前扫描批次未发现可整理文件，可缩小子目录后重试' : '该文件夹下暂无可整理的文件')
    } else if (res.truncated) {
      emit('toast', `已安全分批扫描出 ${items.value.length} 项（大目录防超时/防风控保护）`)
    } else {
      emit('toast', `预览已生成，共 ${items.value.length} 项`)
    }
  } catch (e) {
    emit('toast', e.message)
  } finally {
    scanning.value = false
  }
}

async function recompute(preserveManual = true) {
  if (recomputing.value) return
  recomputing.value = true
  const manualMap = new Map()
  if (preserveManual) {
    for (const it of items.value) {
      if (it._manual && it.fid) {
        manualMap.set(it.fid, {
          proposed_name: it.proposed_name,
          target_subdir: it.target_subdir,
          action_type: it.action_type,
          selected: it.selected,
          review_required: it.review_required
        })
      }
    }
  }
  try {
    const res = await api('/api/v1/workbench/recompute', { method: 'POST' })
    const next = tagItems(res.items)
    if (preserveManual && manualMap.size > 0) {
      for (const it of next) {
        const saved = manualMap.get(it.fid)
        if (saved) {
          it.proposed_name = saved.proposed_name
          it.target_subdir = saved.target_subdir
          it.action_type = saved.action_type
          it.selected = saved.selected
          it.review_required = saved.review_required
          it._manual = true
        }
      }
    }
    items.value = next
    originalSnapshot.value = JSON.parse(JSON.stringify(items.value))
    sessionKey.value++
    emit('toast', `已按最新规则重新排布（共 ${items.value.length} 项）`)
  } catch (e) {
    emit('toast', e.message)
  } finally {
    recomputing.value = false
  }
}

function setAllSelected(flag) {
  for (const it of items.value) {
    if (flag && !isActionableItem(it)) continue
    it.selected = flag
  }
}

function resetPlan() {
  items.value = JSON.parse(JSON.stringify(originalSnapshot.value || []))
  failedIds.value = []
  emit('toast', '已还原为初始预览方案')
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
  if (!rollbackPlan.value) return
  const ts = new Date().toISOString().replace(/[-:]/g, '').replace(/T/g, '').slice(0, 14)
  downloadTextFile(`rollback_${ts}.loom.plan`, rollbackPlan.value)
  emit('toast', '已导出备份撤回文件')
}

async function export115Tree() {
  if (exportBusy.value) return
  exportBusy.value = true
  truncateWarn.value = ''
  const depth = Number(exportDepth.value)
  const isCloudFull = Number.isNaN(depth) || depth === 0
  try {
    const res = await api('/api/v1/plans/export-115', {
      method: 'POST',
      body: {
        cid: scanCid.value || props.p115RootCid || '0',
        max_depth: isCloudFull ? 0 : depth,
        mode: isCloudFull ? 'cloud_full' : 'walk'
      },
      timeoutMs: isCloudFull ? 150000 : 90000
    })
    downloadTextFile(res.filename || 'loom.loom.tree', res.encoded)
    if (res.truncated && res.truncate_reason) {
      truncateWarn.value = res.truncate_reason
      emit('toast', `已导出 ${res.count} 项（已触发目录上限截断）`)
    } else {
      emit('toast', `已导出文件清单（共 ${res.count} 项，已隐去隐私信息）`)
    }
  } catch (e) {
    emit('toast', e.message)
  } finally {
    exportBusy.value = false
  }
}

async function onUploadTxtEncode(ev) {
  const file = ev.target.files?.[0]
  ev.target.value = ''
  if (!file) return
  try {
    const buf = await file.arrayBuffer()
    const bytes = new Uint8Array(buf)
    let encoding = 'utf-8'
    if (bytes.length >= 2 && bytes[0] === 0xff && bytes[1] === 0xfe) encoding = 'utf-16le'
    else if (bytes.length >= 2 && bytes[0] === 0xfe && bytes[1] === 0xff) encoding = 'utf-16be'
    const text = new TextDecoder(encoding).decode(buf)
    const res = await api('/api/v1/plans/encode-txt', {
      method: 'POST',
      body: { text, root_cid: scanCid.value || '' }
    })
    downloadTextFile(res.filename || 'tree.loom.tree', res.encoded)
    emit('toast', `外部目录树已转换导出（共 ${res.count} 项）`)
  } catch (e) {
    emit('toast', e.message)
  }
}

function applyImportedPlan(res, label) {
  items.value = tagItems(res.items)
  originalSnapshot.value = JSON.parse(JSON.stringify(items.value))
  sessionKey.value++
  if (res.source_cid && res.source_cid !== scanCid.value) {
    scanCid.value = res.source_cid
    scanName.value = ''
  }
  planSummary.value = res.summary || ''
  pendingRulePatch.value = res.rule_patch || null
  lastIndexMeta.value = res.index_cached ? { method: 'cache', from_cache: true, api_calls: 0 } : null
  truncateWarn.value = res.truncated ? res.truncate_reason || '方案内容因安全上限被截断' : ''
  errors.value = []
  failedIds.value = []
  rollbackPlan.value = ''
  canaryPausedCount.value = 0
  canaryHadFailed.value = false
  riskHaltedRemaining.value = 0
  lastCompletionReceipt.value = null
  externalPlanModalOpen.value = false
  const unmatched = res.unmatched_count || 0
  const deferred = res.deferred_fid_count || 0
  if (items.value.length === 0 && pendingRulePatch.value) {
    emit('toast', `${label}（发现新的自动分类建议，可点击上方按钮合并）`)
  } else if (deferred > 0) {
    emit('toast', `${label}（共 ${items.value.length} 项，已秒开预览，执行时自动批量同步 115 ID）`)
  } else if (res.index_cached) {
    emit('toast', `${label}（共 ${items.value.length} 项，已命中本地 115 索引缓存）`)
  } else {
    emit('toast', unmatched > 0 ? `${label}（共 ${items.value.length} 项，${unmatched} 项未找到已跳过）` : `${label}（共 ${items.value.length} 项）`)
  }
}

function normalizeLookupPath(p) {
  return String(p || '').trim().replace(/\\/g, '/').replace(/^\/+|\/+$/g, '')
}

async function resolveDeferredItems(priorityItems = [], forceRefresh = false) {
  const pendingPaths = []
  const seen = new Set()
  for (const it of items.value) {
    if (!it.fid && (it.deferred_fid || forceRefresh) && it.original_path) {
      const n = normalizeLookupPath(it.original_path)
      if (n && !seen.has(n)) {
        seen.add(n)
        pendingPaths.push(n)
      }
    }
  }
  const priorityPaths = []
  const prioSeen = new Set()
  for (const it of priorityItems || []) {
    if (!it.fid && it.original_path) {
      const n = normalizeLookupPath(it.original_path)
      if (n && !prioSeen.has(n)) {
        prioSeen.add(n)
        priorityPaths.push(n)
      }
    }
  }
  if (!pendingPaths.length && !priorityPaths.length) {
    return { matched: 0, method: 'cache', apiCalls: 0, fromCache: true }
  }
  resolvingIndex.value = true
  try {
    const srcRoot = scanCid.value || props.p115RootCid || '0'
    const res = await api('/api/v1/plans/resolve-items', {
      method: 'POST',
      body: {
        source_cid: srcRoot,
        paths: pendingPaths,
        priority_paths: priorityPaths,
        force_refresh: forceRefresh
      },
      timeoutMs: 180000
    })
    const resolvedMap = res.resolved || {}
    const checkedSet = new Set((res.checked_paths || []).map(normalizeLookupPath))
    const isComplete = !!res.complete
    const applyResolved = (list) => {
      for (const it of list) {
        if (it.fid || !it.original_path) continue
        const n = normalizeLookupPath(it.original_path)
        const hit = resolvedMap[n]
        if (hit && hit.fid) {
          it.fid = hit.fid
          it.cid = hit.fid
          if (hit.source_cid) it.source_cid = hit.source_cid
          if (hit.size > 0) it.size = hit.size
          it.deferred_fid = false
        } else if (isComplete || checkedSet.has(n)) {
          it.deferred_fid = false
          if (it.selected) {
            it.selected = false
            it.reason = '在当前 115 源目录中未找到此文件（请确认源目录是否选对，已自动跳过）'
          }
        }
      }
    }
    applyResolved(items.value)
    applyResolved(originalSnapshot.value)
    lastIndexMeta.value = {
      method: res.method || '',
      from_cache: !!res.from_cache,
      api_calls: res.api_calls || 0,
      complete: isComplete
    }
    if (res.truncated && res.truncate_reason) {
      truncateWarn.value = res.truncate_reason
    }
    return {
      matched: res.matched_count || 0,
      method: res.method || '',
      apiCalls: res.api_calls || 0,
      fromCache: !!res.from_cache
    }
  } finally {
    resolvingIndex.value = false
  }
}

async function syncDeferredIndexManual() {
  if (resolvingIndex.value || executing.value) return
  try {
    const info = await resolveDeferredItems([], false)
    const modeText = info.fromCache
      ? '命中本地缓存'
      : info.method === 'search_recursive'
        ? `批量跨层 ${info.apiCalls} 次请求`
        : `按批降级 ${info.apiCalls} 次请求`
    emit('toast', `115 索引同步完成（${modeText}，已匹配 ${info.matched} 项）`)
  } catch (e) {
    emit('toast', e.message)
  }
}

async function onUploadPlanFile(ev) {
  const file = ev.target.files?.[0]
  ev.target.value = ''
  if (!file) return
  try {
    const payload = await file.text()
    const res = await api('/api/v1/plans/import', {
      method: 'POST',
      body: { payload, root_cid: scanCid.value || '' },
      timeoutMs: 180000
    })
    activeGitPlanPath.value = ''
    applyImportedPlan(res, '已导入整理方案')
  } catch (e) {
    emit('toast', e.message)
  }
}

async function applyPendingRulePatch() {
  if (!pendingRulePatch.value || applyingRulePatch.value) return
  applyingRulePatch.value = true
  try {
    const res = await api('/api/v1/rules/apply-patch', {
      method: 'POST',
      body: { rule_patch: pendingRulePatch.value }
    })
    pendingRulePatch.value = null
    emit('reload-meta')
    emit('toast', res.message || '已合并新的自动分类规则')
    if (items.value.length > 0) {
      await recompute(true)
    }
  } catch (e) {
    emit('toast', e.message)
  } finally {
    applyingRulePatch.value = false
  }
}

async function onUploadRulePatchFile(ev) {
  const file = ev.target.files?.[0]
  ev.target.value = ''
  if (!file) return
  try {
    const payload = await file.text()
    const res = await api('/api/v1/rules/apply-patch', {
      method: 'POST',
      body: { payload }
    })
    externalPlanModalOpen.value = false
    emit('reload-meta')
    emit('toast', res.message || '已合并新的分类与规则')
    if (items.value.length > 0) {
      await recompute(true)
    }
  } catch (e) {
    emit('toast', e.message)
  }
}

async function openExternalPlanModal() {
  toolsMenuOpen.value = false
  confirmClearGit.value = false
  externalPlanModalOpen.value = true
  gitConfigExpanded.value = !props.gitPlanCfg?.repo
  if (props.gitPlanCfg?.repo) {
    await loadGitPlanList()
  }
}

async function saveGitPlanCfg(silentToast = false) {
  if (gitLoading.value) return
  gitLoading.value = true
  try {
    const res = await api('/api/v1/settings/gitplan', { method: 'PUT', body: props.gitPlanCfg })
    if (res.config) emit('update:gitPlanCfg', { ...res.config, token: '' })
    else emit('update:gitPlanCfg', { ...props.gitPlanCfg, token: '' })
    gitConfigExpanded.value = false
    if (!silentToast) emit('toast', 'Git 仓库配置已保存')
    if (externalPlanModalOpen.value && !silentToast) {
      gitLoading.value = false
      await loadGitPlanList()
    }
  } catch (e) {
    emit('toast', e.message)
  } finally {
    gitLoading.value = false
  }
}

async function onToggleAutoCleanGit(val) {
  const next = { ...props.gitPlanCfg, auto_clean_after_exec: !!val }
  emit('update:gitPlanCfg', next)
  try {
    const res = await api('/api/v1/settings/gitplan', { method: 'PUT', body: next })
    if (res.config) emit('update:gitPlanCfg', { ...res.config, token: '' })
    emit('toast', val ? '已开启：整理完成后自动清理本次 Git 方案与目录树' : '已关闭执行后自动清理')
  } catch (e) {
    emit('toast', e.message)
  }
}

async function loadGitPlanList(silent = false) {
  gitLoading.value = true
  try {
    const res = await api('/api/v1/plans/git-list')
    gitPlanFiles.value = res.files || []
    gitTreeFiles.value = res.trees || []
  } catch (e) {
    gitPlanFiles.value = []
    gitTreeFiles.value = []
    if (!silent) emit('toast', e.message)
  } finally {
    gitLoading.value = false
  }
}

async function quickPullGitPlan() {
  if (gitLoading.value || gitPulling.value) return
  if (!props.gitPlanCfg?.repo) {
    openExternalPlanModal()
    return
  }
  await loadGitPlanList()
  if (gitPlanFiles.value.length === 1) {
    await pullGitPlan(gitPlanFiles.value[0].path)
    return
  }
  confirmClearGit.value = false
  externalPlanModalOpen.value = true
  if (gitPlanFiles.value.length === 0) {
    emit('toast', '仓库 plans/ 下暂无待拉取方案，可先一键推送目录清单')
  }
}

async function pushTreeToGit() {
  if (gitPushing.value) return
  gitPushing.value = true
  gitPushResult.value = null
  const depth = Number(exportDepth.value)
  const isCloudFull = Number.isNaN(depth) || depth === 0
  try {
    const res = await api('/api/v1/plans/git-push-tree', {
      method: 'POST',
      body: {
        cid: scanCid.value || props.p115RootCid || '0',
        max_depth: isCloudFull ? 0 : depth,
        mode: isCloudFull ? 'cloud_full' : 'walk'
      },
      timeoutMs: isCloudFull ? 160000 : 100000
    })
    gitPushResult.value = res
    if (res.path) activeGitTreePath.value = res.path
    emit('toast', `已一键推送至仓库 ${res.path}（共 ${res.count} 项）`)
    loadGitPlanList(true)
  } catch (e) {
    emit('toast', e.message)
  } finally {
    gitPushing.value = false
  }
}

async function onUploadTxtPushGit(ev) {
  const file = ev.target.files?.[0]
  ev.target.value = ''
  if (!file || gitPushing.value) return
  gitPushing.value = true
  gitPushResult.value = null
  try {
    const buf = await file.arrayBuffer()
    const bytes = new Uint8Array(buf)
    let encoding = 'utf-8'
    if (bytes.length >= 2 && bytes[0] === 0xff && bytes[1] === 0xfe) encoding = 'utf-16le'
    else if (bytes.length >= 2 && bytes[0] === 0xfe && bytes[1] === 0xff) encoding = 'utf-16be'
    const text = new TextDecoder(encoding).decode(buf)
    const res = await api('/api/v1/plans/git-push-tree', {
      method: 'POST',
      body: { text, cid: scanCid.value || '' },
      timeoutMs: 90000
    })
    gitPushResult.value = res
    if (res.path) activeGitTreePath.value = res.path
    emit('toast', `外部目录树已转码并推送至 ${res.path}（共 ${res.count} 项）`)
    loadGitPlanList(true)
  } catch (e) {
    emit('toast', e.message)
  } finally {
    gitPushing.value = false
  }
}

async function copyText(str, okMsg = '已复制') {
  try {
    await navigator.clipboard.writeText(str)
    emit('toast', okMsg)
  } catch {
    emit('toast', '复制失败，请手动选中复制')
  }
}

async function pullGitPlan(filePath) {
  gitPulling.value = true
  try {
    const res = await api('/api/v1/plans/git-pull', {
      method: 'POST',
      body: { path: filePath, root_cid: scanCid.value || '' },
      timeoutMs: 180000
    })
    activeGitPlanPath.value = filePath
    applyImportedPlan(res, '已从 Git 拉取方案')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    gitPulling.value = false
  }
}

async function deleteGitFile(filePath) {
  if (!filePath || gitDeletingPath.value || gitClearingAll.value) return
  gitDeletingPath.value = filePath
  try {
    const res = await api('/api/v1/plans/git-delete', {
      method: 'POST',
      body: { paths: [filePath] },
      timeoutMs: 35000
    })
    if (res.failed > 0 && res.errors?.length) {
      emit('toast', `删除失败：${res.errors[0]}`)
    } else {
      gitPlanFiles.value = gitPlanFiles.value.filter((f) => f.path !== filePath)
      gitTreeFiles.value = gitTreeFiles.value.filter((f) => f.path !== filePath)
      if (activeGitPlanPath.value === filePath) activeGitPlanPath.value = ''
      if (activeGitTreePath.value === filePath) activeGitTreePath.value = ''
      if (gitPushResult.value?.path === filePath) gitPushResult.value = null
      emit('toast', `已从仓库删除 ${filePath}`)
    }
  } catch (e) {
    emit('toast', e.message)
  } finally {
    gitDeletingPath.value = ''
  }
}

async function clearAllGitFiles() {
  if (gitClearingAll.value) return
  gitClearingAll.value = true
  confirmClearGit.value = false
  try {
    const res = await api('/api/v1/plans/git-delete', {
      method: 'POST',
      body: { clear_all: true, scope: 'all' },
      timeoutMs: 120000
    })
    activeGitPlanPath.value = ''
    activeGitTreePath.value = ''
    gitPushResult.value = null
    await loadGitPlanList(true)
    if (res.failed > 0) {
      emit('toast', `已清理 ${res.deleted || 0} 个仓库文件，失败 ${res.failed} 个`)
    } else if ((res.deleted || 0) === 0) {
      emit('toast', '仓库 trees/ 与 plans/ 已经是空的')
    } else {
      emit('toast', `已清空仓库 ${res.deleted} 个清单与方案文件`)
    }
  } catch (e) {
    emit('toast', e.message)
  } finally {
    gitClearingAll.value = false
  }
}

async function cleanUsedGitFiles(pathsToClean = null) {
  const list = Array.isArray(pathsToClean)
    ? pathsToClean.filter(Boolean)
    : [activeGitPlanPath.value, activeGitTreePath.value].filter(Boolean)
  if (!list.length || gitClearingAll.value) return { deleted: 0, failed: 0 }
  gitClearingAll.value = true
  try {
    const res = await api('/api/v1/plans/git-delete', {
      method: 'POST',
      body: { paths: list },
      timeoutMs: 60000
    })
    for (const p of res.deleted_paths || []) {
      if (activeGitPlanPath.value === p) activeGitPlanPath.value = ''
      if (activeGitTreePath.value === p) activeGitTreePath.value = ''
      if (gitPushResult.value?.path === p) gitPushResult.value = null
    }
    if (lastCompletionReceipt.value?.usedGitPaths?.length) {
      const delSet = new Set(res.deleted_paths || [])
      lastCompletionReceipt.value.usedGitPaths = lastCompletionReceipt.value.usedGitPaths.filter((p) => !delSet.has(p))
      if (!lastCompletionReceipt.value.usedGitPaths.length) {
        lastCompletionReceipt.value.gitCleaned = true
      }
    }
    await loadGitPlanList(true)
    return res
  } catch (e) {
    emit('toast', '清理仓库文件失败：' + e.message)
    return { deleted: 0, failed: list.length }
  } finally {
    gitClearingAll.value = false
  }
}

function formatFileSize(bytes) {
  const n = Number(bytes) || 0
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / (1024 * 1024)).toFixed(1)} MB`
}

function applyMovedCidUpdates(updates) {
  if (!updates) return
  for (const it of items.value) {
    if (it.fid && updates[it.fid]) {
      it.source_cid = updates[it.fid]
    }
  }
}

function keepTrashInModal(item) {
  item.action_type = 'move'
  if (item.target_subdir === '待清理' || String(item.target_subdir || '').startsWith('待清理/')) {
    item.target_subdir = ''
  }
  item.selected = false
  item._manual = true
}

function openConfirmModal() {
  confirmTrash.value = false
  confirmReview.value = false
  canaryExpanded.value = false
  confirmExecOpen.value = true
}

async function execute(runCanary = canaryMode.value, retryFailedOnly = false) {
  confirmExecOpen.value = false
  if (collisionCount.value > 0) {
    emit('toast', '存在重名冲突，请先点击「一键加序号解决」')
    return
  }
  const failedFilter = new Set(failedIds.value)
  const initialChosen = items.value.filter(
    (x) => x.selected && isActionableItem(x) && (!retryFailedOnly || (x.fid && failedFilter.has(x.fid)))
  )
  if (!initialChosen.length || executing.value || resolvingIndex.value) return
  executing.value = true
  errors.value = []
  riskHaltedRemaining.value = 0
  lastCompletionReceipt.value = null
  execProgress.value = { done: 0, total: runCanary ? Math.min(initialChosen.length, canaryLimit.value) : initialChosen.length }

  const srcRoot = scanCid.value || props.p115RootCid || '0'
  const reuseCanaryRun = !retryFailedOnly && !runCanary && canaryPausedCount.value > 0 && lastUndoRunId.value
  const runId = reuseCanaryRun ? lastUndoRunId.value : `run_${Date.now()}_${Math.random().toString(36).slice(2, 6)}`
  try {
    if (initialChosen.some((x) => !x.fid && x.deferred_fid)) {
      const priorityBatch = runCanary ? initialChosen.slice(0, canaryLimit.value) : initialChosen.slice(0, 50)
      const info = await resolveDeferredItems(priorityBatch, false)
      if (!info.fromCache) {
        const modeText = info.method === 'search_recursive' ? `批量索引 ${info.apiCalls} 次请求` : `按批索引 ${info.apiCalls} 次请求`
        emit('toast', `已完成 115 ID 同步（${modeText}，匹配 ${info.matched} 项），开始执行整理...`)
      }
    }

    const chosen = items.value.filter(
      (x) => x.selected && isActionableItem(x) && (!retryFailedOnly || (x.fid && failedFilter.has(x.fid)))
    )
    if (!chosen.length) {
      emit('toast', '所选文件在 115 源目录中未找到，已自动跳过')
      return
    }
    execProgress.value = { done: 0, total: runCanary ? Math.min(chosen.length, canaryLimit.value) : chosen.length }

    if (runCanary && chosen.length > canaryLimit.value) {
      const canaryReady = chosen.filter((x) => x.fid)
      if (!canaryReady.length) {
        emit('toast', '试跑批次文件未找到 115 ID，已跳过')
        return
      }
      const res = await api('/api/v1/workbench/execute', {
        method: 'POST',
        body: {
          run_id: runId,
          source_cid: srcRoot,
          output_cid: outputCid.value,
          canary: true,
          canary_limit: canaryLimit.value,
          confirm_trash: confirmTrash.value,
          items: canaryReady
        },
        timeoutMs: 240000
      })
      applyMovedCidUpdates(res.moved_cid_updates)
      const doneSet = new Set(res.done_ids || [])
      items.value = items.value.filter((it) => !doneSet.has(it.fid))
      originalSnapshot.value = originalSnapshot.value.filter((it) => !doneSet.has(it.fid))
      errors.value = res.errors || []
      failedIds.value = res.failed_ids || []
      if (res.rollback_plan) rollbackPlan.value = res.rollback_plan
      if (res.undo_run_id) lastUndoRunId.value = res.undo_run_id
      if (res.risk_halted) {
        canaryPausedCount.value = 0
        canaryHadFailed.value = false
        riskHaltedRemaining.value = items.value.filter((x) => x.selected && isActionableItem(x)).length
        errors.value = [...errors.value, '115 接口触发防风控保护，已自动暂停试跑，建议等待 1~2 分钟后点「继续整理」']
        emit('toast', '115 接口触发防风控保护，已暂停剩余批次')
        return
      }
      canaryPausedCount.value = items.value.filter((x) => x.selected && isActionableItem(x)).length
      canaryHadFailed.value = (res.failed || 0) > 0
      emit('toast', `已先整理 ${res.succeeded || 0} 个文件，核对满意后可继续整理剩下的 ${canaryPausedCount.value} 个`)
      return
    }

    const chunkSize = 25
    let totalSucceeded = 0
    let totalFailed = 0
    const allErrors = []
    const allFailedIds = []
    let halted = false
    for (let i = 0; i < chosen.length; i += chunkSize) {
      const rawChunk = chosen.slice(i, i + chunkSize)
      if (rawChunk.some((x) => !x.fid && x.deferred_fid)) {
        await resolveDeferredItems(rawChunk, false)
      }
      const chunk = rawChunk.filter((x) => x.selected && x.fid)
      if (!chunk.length) {
        execProgress.value = { done: Math.min(i + rawChunk.length, chosen.length), total: chosen.length }
        continue
      }
      const res = await api('/api/v1/workbench/execute', {
        method: 'POST',
        body: {
          run_id: runId,
          source_cid: srcRoot,
          output_cid: outputCid.value,
          canary: false,
          confirm_trash: confirmTrash.value,
          items: chunk
        },
        timeoutMs: 240000
      })
      applyMovedCidUpdates(res.moved_cid_updates)
      const doneSet = new Set(res.done_ids || [])
      items.value = items.value.filter((it) => !doneSet.has(it.fid))
      originalSnapshot.value = originalSnapshot.value.filter((it) => !doneSet.has(it.fid))
      totalSucceeded += res.succeeded || 0
      totalFailed += res.failed || 0
      if (res.errors?.length) allErrors.push(...res.errors)
      if (res.failed_ids?.length) allFailedIds.push(...res.failed_ids)
      if (res.rollback_plan) rollbackPlan.value = res.rollback_plan
      if (res.undo_run_id) lastUndoRunId.value = res.undo_run_id
      execProgress.value = { done: Math.min(i + rawChunk.length, chosen.length), total: chosen.length }
      if (res.risk_halted) {
        halted = true
        riskHaltedRemaining.value = items.value.filter((x) => x.selected && isActionableItem(x)).length
        allErrors.push('115 接口触发防风控保护，已自动暂停剩余批次，建议等待 1~2 分钟后点「继续整理」')
        break
      }
    }
    errors.value = allErrors
    failedIds.value = allFailedIds
    canaryPausedCount.value = 0
    canaryHadFailed.value = false
    if (!halted) {
      const usedGitPaths = [activeGitPlanPath.value, activeGitTreePath.value].filter(Boolean)
      let gitCleaned = false
      if (totalFailed === 0 && totalSucceeded > 0 && usedGitPaths.length > 0 && props.gitPlanCfg?.auto_clean_after_exec) {
        const cRes = await cleanUsedGitFiles(usedGitPaths)
        if ((cRes?.deleted || 0) > 0 && (cRes?.failed || 0) === 0) {
          gitCleaned = true
        }
      }
      lastCompletionReceipt.value = {
        succeeded: totalSucceeded,
        failed: totalFailed,
        undoRunId: lastUndoRunId.value,
        targetLabel: outputDisplayLabel.value,
        usedGitPaths: gitCleaned ? [] : [activeGitPlanPath.value, activeGitTreePath.value].filter(Boolean),
        gitCleaned
      }
    }
    if (totalFailed > 0) {
      emit('toast', `整理部分完成：成功 ${totalSucceeded} 项，失败 ${totalFailed} 项`)
    } else if (!halted) {
      const suffix = lastCompletionReceipt.value?.gitCleaned ? '，并已自动清理 Git 仓库中的本次方案/清单' : '，随时可一键还原'
      emit('toast', `整理完成：共处理 ${totalSucceeded} 项${suffix}`)
    }
  } catch (e) {
    errors.value = [...errors.value, e.message]
    riskHaltedRemaining.value = items.value.filter((x) => x.selected && isActionableItem(x)).length
    emit('toast', e.message)
  } finally {
    executing.value = false
    execProgress.value = { done: 0, total: 0 }
    emit('reload-meta')
  }
}

async function triggerCloudExtract(item, pwd = '') {
  if (!item.pickcode) {
    emit('toast', '缺少文件提取码')
    return
  }
  if (extractingPickcode.value) return
  extractingPickcode.value = item.pickcode
  try {
    await api('/api/v1/extract/cloud', {
      method: 'POST',
      body: {
        pickcode: item.pickcode,
        output_cid: item.source_cid || '0',
        password: pwd,
        file_name: item.original_name || '',
        fid: item.fid || '',
        source_cid: item.source_cid || ''
      },
      timeoutMs: 35000
    })
    pwdModalItem.value = null
    pwdModalInput.value = ''
    emit('toast', '已开始解压，可在「任务中心」查看进度')
    emit('refresh-tasks')
  } catch (e) {
    if (String(e.message || '').includes('密码')) {
      pwdModalItem.value = item
      pwdModalInput.value = pwd
      return
    }
    emit('toast', e.message)
  } finally {
    extractingPickcode.value = ''
  }
}

async function triggerLocalExtract(item) {
  if (!item.pickcode || extractingPickcode.value) return
  extractingPickcode.value = item.pickcode
  try {
    await api('/api/v1/extract/local', {
      method: 'POST',
      body: {
        pickcode: item.pickcode,
        fid: item.fid || '',
        source_cid: item.source_cid || '',
        file_name: item.original_name || ''
      }
    })
    emit('toast', '已开始解压，可在「任务中心」查看进度')
    emit('refresh-tasks')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    extractingPickcode.value = ''
  }
}

async function rollbackUndoRun(id) {
  if (!id || undoBusyId.value) return
  undoBusyId.value = id
  try {
    const res = await api(`/api/v1/workbench/undo-runs/${id}/rollback`, { method: 'POST', timeoutMs: 120000 })
    emit('toast', `已还原 ${res.restored || 0} 项${res.failed ? `，失败 ${res.failed} 项` : ''}`)
    if (lastCompletionReceipt.value?.undoRunId === id) {
      lastCompletionReceipt.value = null
    }
    if (lastUndoRunId.value === id) {
      lastUndoRunId.value = ''
      canaryPausedCount.value = 0
    }
    emit('reload-meta')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    undoBusyId.value = ''
  }
}

function openAiTools() {
  openExternalPlanModal()
}

function setOutputRoot(cid, name = '') {
  outputCid.value = cid || ''
  outputName.value = name || ''
}

function onDocClick(e) {
  if (toolsMenuOpen.value && toolsWrapRef.value && !toolsWrapRef.value.contains(e.target)) {
    toolsMenuOpen.value = false
  }
}

watch(confirmExecOpen, (v) => {
  if (v) pushOverlay('wb-confirm-exec', () => { confirmExecOpen.value = false })
  else popOverlay('wb-confirm-exec')
})
watch(externalPlanModalOpen, (v) => {
  if (v) pushOverlay('wb-ext-plan', () => { externalPlanModalOpen.value = false })
  else popOverlay('wb-ext-plan')
})
watch(pwdModalItem, (v) => {
  if (v) pushOverlay('wb-pwd-modal', () => { pwdModalItem.value = null })
  else popOverlay('wb-pwd-modal')
})

function onKeydown(e) {
  if (e.key === 'Escape' && toolsMenuOpen.value) {
    toolsMenuOpen.value = false
  }
}

function bindWorkbenchListeners() {
  document.addEventListener('click', onDocClick)
  window.addEventListener('keydown', onKeydown, true)
}
function unbindWorkbenchListeners() {
  document.removeEventListener('click', onDocClick)
  window.removeEventListener('keydown', onKeydown, true)
}
onMounted(() => {
  loadSnapshotIfEmpty()
  if (props.gitPlanCfg?.repo) loadGitPlanList(true)
  bindWorkbenchListeners()
})
onActivated(bindWorkbenchListeners)
onDeactivated(unbindWorkbenchListeners)
onUnmounted(() => {
  unbindWorkbenchListeners()
  popOverlay('wb-confirm-exec')
  popOverlay('wb-ext-plan')
  popOverlay('wb-pwd-modal')
})

defineExpose({ scan, openAiTools, setOutputRoot, loadSnapshotIfEmpty })
</script>

<template>
  <div class="space-y-3">
    <!-- Clean Top Control Card -->
    <section class="loom-panel rounded-xl p-3 space-y-2.5">
      <div class="flex flex-col lg:flex-row lg:items-center justify-between gap-2.5">
        <!-- Step 1: Focused Source Folder Selector -->
        <div class="flex flex-col sm:flex-row sm:items-center gap-2 flex-1 min-w-0">
          <button
            type="button"
            class="flex items-center justify-between gap-2 px-3 h-10 rounded-lg bg-subtle/60 hover:bg-subtle border border-subtle flex-1 min-w-0 text-left transition-colors"
            @click="pickSourceFolder"
          >
            <div class="flex items-center gap-2 min-w-0">
              <PluginIcon icon="folder" class="w-4 h-4 text-accent shrink-0" />
              <span class="text-xs text-ink-muted shrink-0">要整理的文件夹</span>
              <span class="text-xs font-semibold truncate" :class="sourceDisplayLabel ? 'text-ink' : 'text-ink-muted'">
                {{ sourceDisplayLabel || '点击选择文件夹…' }}
              </span>
            </div>
            <span class="shrink-0 text-xs font-medium text-accent whitespace-nowrap">
              {{ sourceDisplayLabel ? '更换' : '选择' }}
            </span>
          </button>

          <!-- Compact Secondary Output Destination Line -->
          <div class="flex items-center justify-between gap-2 px-3 h-9 rounded-lg border border-subtle bg-surface/60 text-xs shrink-0 sm:max-w-[260px]">
            <span class="text-ink-muted shrink-0">整理到</span>
            <span class="font-medium text-ink truncate flex-1">{{ outputDisplayLabel }}</span>
            <button
              v-if="outputCid"
              type="button"
              class="text-ink-muted hover:text-ink shrink-0"
              @click="outputCid = ''; outputName = ''"
            >
              恢复默认
            </button>
            <button
              type="button"
              class="text-accent hover:underline font-medium shrink-0"
              @click="emit('open-picker', (f) => { outputCid = f.cid; outputName = f.name })"
            >
              更改
            </button>
          </div>
        </div>

        <!-- Clean Right Action Cluster -->
        <div class="flex items-center gap-2 shrink-0 flex-wrap justify-end">
          <!-- Mode Switcher (only shown once preview items exist) -->
          <div
            v-if="items.length"
            class="inline-flex p-0.5 rounded-lg bg-subtle border border-subtle h-9 items-center"
            role="group"
            aria-label="预览模式"
          >
            <button
              type="button"
              class="h-8 px-2.5 rounded-md text-xs font-medium whitespace-nowrap transition-colors"
              :class="workspaceMode === 'simple' ? 'bg-surface text-ink shadow-sm font-semibold' : 'text-ink-secondary hover:text-ink'"
              @click="setWorkspaceMode('simple')"
            >
              简洁清单
            </button>
            <button
              type="button"
              class="h-8 px-2.5 rounded-md text-xs font-medium whitespace-nowrap transition-colors"
              :class="workspaceMode === 'dual' ? 'bg-surface text-ink shadow-sm font-semibold' : 'text-ink-secondary hover:text-ink'"
              @click="setWorkspaceMode('dual')"
            >
              双栏对比
            </button>
          </div>

          <!-- Single View Switcher (only in dual mode on desktop) -->
          <div
            v-if="items.length && workspaceMode === 'dual'"
            class="hidden md:inline-flex p-0.5 rounded-lg bg-subtle border border-subtle h-9 items-center"
            role="group"
            aria-label="视图切换"
          >
            <button
              type="button"
              title="列表视图"
              class="h-8 px-2 rounded-md inline-flex items-center text-xs transition-colors"
              :class="previewViewMode === 'list' ? 'bg-accent text-accent-fg shadow-sm' : 'text-ink-secondary hover:text-ink'"
              @click="setPreviewViewMode('list')"
            >
              <PluginIcon icon="list" class="w-3.5 h-3.5" />
            </button>
            <button
              type="button"
              title="图标视图"
              class="h-8 px-2 rounded-md inline-flex items-center text-xs transition-colors"
              :class="previewViewMode === 'grid' ? 'bg-accent text-accent-fg shadow-sm' : 'text-ink-secondary hover:text-ink'"
              @click="setPreviewViewMode('grid')"
            >
              <PluginIcon icon="grid" class="w-3.5 h-3.5" />
            </button>
          </div>

          <!-- Always-Visible Git Plan Controls (replaces Undo History slot) -->
          <div class="inline-flex items-center rounded-lg border border-subtle bg-surface overflow-hidden divide-x divide-[var(--border-subtle)]">
            <button
              type="button"
              class="h-9 px-3 hover:bg-subtle/70 text-xs font-medium text-ink-secondary hover:text-ink inline-flex items-center gap-1.5 whitespace-nowrap transition-colors"
              @click="openExternalPlanModal"
            >
              <PluginIcon icon="sparkles" class="w-3.5 h-3.5 text-accent" />
              <span>Git 方案</span>
              <span v-if="gitPlanFiles.length" class="px-1.5 py-0.5 rounded-full bg-accent/15 font-mono num-tabular text-[11px] text-accent font-semibold">{{ gitPlanFiles.length }}</span>
            </button>
            <button
              type="button"
              :disabled="gitLoading || gitPulling"
              class="h-9 px-3 hover:bg-accent/10 text-xs font-semibold text-accent inline-flex items-center gap-1 whitespace-nowrap transition-colors disabled:opacity-50"
              @click="quickPullGitPlan"
            >
              <PluginIcon icon="import" class="w-3.5 h-3.5" />
              <span>{{ gitPulling ? '拉取中...' : gitLoading ? '刷新中...' : '拉取方案' }}</span>
            </button>
          </div>

          <!-- Advanced / Expert Tools Menu -->
          <div ref="toolsWrapRef" class="relative">
            <button
              type="button"
              :aria-expanded="toolsMenuOpen"
              class="h-9 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink-secondary hover:text-ink inline-flex items-center gap-1 whitespace-nowrap transition-colors"
              @click="toolsMenuOpen = !toolsMenuOpen"
            >
              <span>更多工具</span>
              <PluginIcon icon="chevronDown" class="w-3.5 h-3.5" />
            </button>
            <div
              v-if="toolsMenuOpen"
              class="loom-overlay absolute right-0 mt-1.5 w-48 rounded-lg bg-surface border border-subtle py-1 z-30 text-xs"
            >
              <button
                v-if="items.length"
                type="button"
                :disabled="recomputing"
                class="w-full px-3 py-2 text-left text-ink-secondary hover:bg-subtle hover:text-ink disabled:opacity-50"
                @click="toolsMenuOpen = false; recompute(true)"
              >
                {{ recomputing ? '排布中...' : '重新按规则排布' }}
              </button>
              <button
                v-if="items.length"
                type="button"
                class="w-full px-3 py-2 text-left text-ink-secondary hover:bg-subtle hover:text-ink"
                @click="toolsMenuOpen = false; resetPlan()"
              >
                重置手工微调
              </button>
              <button
                v-if="rollbackPlan"
                type="button"
                class="w-full px-3 py-2 text-left text-ink-secondary hover:bg-subtle hover:text-ink"
                @click="toolsMenuOpen = false; downloadRollbackPlan()"
              >
                导出本次撤回备份文件
              </button>
              <button
                type="button"
                class="w-full px-3 py-2 text-left text-ink-secondary hover:bg-subtle hover:text-ink flex items-center justify-between"
                @click="showRawCidInput = !showRawCidInput; toolsMenuOpen = false"
              >
                <span>按文件夹编号指定</span>
                <span class="text-accent">{{ showRawCidInput ? '已开' : '' }}</span>
              </button>
            </div>
          </div>

          <button
            type="button"
            :disabled="scanning || !scanCid"
            class="h-9 px-3.5 rounded-lg text-xs font-semibold whitespace-nowrap transition-colors disabled:opacity-45"
            :class="scanCid && !items.length ? 'bg-accent hover:bg-accent-hover text-accent-fg' : 'border border-subtle bg-surface hover:border-strong text-ink'"
            @click="scan()"
          >
            {{ scanning ? '扫描中...' : items.length ? '重新扫描' : '扫描预览' }}
          </button>

          <!-- Desktop Primary Execute Button -->
          <button
            v-if="items.length"
            type="button"
            :disabled="executing || !selectedCount || collisionCount > 0"
            class="hidden md:inline-flex items-center justify-center h-9 px-4 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold whitespace-nowrap transition-colors disabled:opacity-45"
            @click="openConfirmModal"
          >
            {{ executing ? (execProgress.total ? `整理中 ${execProgress.done}/${execProgress.total}` : '整理中...') : `开始整理 (${selectedCount})` }}
          </button>
        </div>
      </div>

      <!-- Optional Raw CID Input (Advanced) -->
      <div v-if="showRawCidInput" class="grid grid-cols-1 md:grid-cols-2 gap-2 pt-2 border-t border-subtle">
        <input
          v-model="scanCid"
          placeholder="输入要整理的文件夹编号（CID）"
          class="h-8 px-3 rounded-lg text-xs font-mono border border-subtle bg-subtle/50 focus:bg-surface focus:outline-none focus:border-accent"
          @input="scanName = ''"
        />
        <input
          v-model="outputCid"
          placeholder="输入目标归档库文件夹编号（CID）"
          class="h-8 px-3 rounded-lg text-xs font-mono border border-subtle bg-subtle/50 focus:bg-surface focus:outline-none focus:border-accent"
          @input="outputName = ''"
        />
      </div>
    </section>

    <!-- Gentle Warning if User Picked 115 Root Folder -->
    <div v-if="rootScanWarn" class="rounded-xl bg-amber-500/10 border border-amber-500/30 p-3.5 flex items-center justify-between gap-3 flex-wrap text-xs text-amber-800 dark:text-amber-200">
      <span>你选择了 115 网盘最顶层的「根目录」，里面文件通常很多。建议先选一个具体的子文件夹试试看。</span>
      <div class="flex items-center gap-2 shrink-0">
        <button type="button" class="h-7 px-3 rounded-md border border-amber-500/40 bg-surface font-medium" @click="pickSourceFolder">
          重新选子文件夹
        </button>
        <button type="button" class="h-7 px-3 rounded-md bg-amber-600 text-white font-semibold" @click="scan()">
          仍要预览根目录
        </button>
      </div>
    </div>

    <!-- Execution Progress Bar -->
    <div v-if="executing && execProgress.total > 0" class="rounded-xl bg-accent/10 border border-accent/25 px-4 py-3 space-y-2 text-xs">
      <div class="flex items-center justify-between text-accent font-semibold">
        <span>正在安全整理文件（已开启防风控限速，请勿关闭页面）</span>
        <span class="font-mono num-tabular">{{ execProgress.done }} / {{ execProgress.total }}</span>
      </div>
      <div class="h-1.5 rounded-full bg-accent/20 overflow-hidden">
        <div
          class="h-full bg-accent transition-all duration-300"
          :style="{ width: `${Math.min(100, Math.round((execProgress.done / execProgress.total) * 100))}%` }"
        />
      </div>
    </div>

    <!-- Single Prioritized Notice Slot (avoid stacking 6 banners) -->
    <div v-if="errors.length" class="rounded-xl bg-red-500/10 border border-red-500/25 p-3.5 space-y-2 text-xs text-red-700 dark:text-red-300">
      <div class="flex items-center justify-between gap-2 flex-wrap">
        <span class="font-semibold">本次整理遇到 {{ errors.length }} 条问题：</span>
        <div class="flex items-center gap-2">
          <button
            v-if="riskHaltedRemaining > 0"
            type="button"
            :disabled="executing"
            class="h-7 px-3 rounded-md bg-amber-600 text-white font-semibold disabled:opacity-50"
            @click="execute(false, false)"
          >
            继续整理剩余 {{ riskHaltedRemaining }} 项
          </button>
          <button
            v-else-if="failedIds.length"
            type="button"
            :disabled="executing"
            class="h-7 px-3 rounded-md bg-red-600 text-white font-semibold disabled:opacity-50"
            @click="execute(false, true)"
          >
            重试失败项
          </button>
          <button type="button" class="font-semibold" @click="errors = []">关闭</button>
        </div>
      </div>
      <ul class="space-y-1 list-disc pl-4">
        <li v-for="(err, i) in errors" :key="i" class="break-all">{{ err }}</li>
      </ul>
    </div>

    <div
      v-else-if="canaryPausedCount > 0"
      class="rounded-xl p-3.5 flex items-center justify-between gap-3 flex-wrap text-xs border"
      :class="canaryHadFailed ? 'bg-amber-500/10 border-amber-500/30 text-amber-800 dark:text-amber-200' : 'bg-emerald-500/10 border-emerald-500/30 text-emerald-800 dark:text-emerald-200'"
    >
      <span>
        {{ canaryHadFailed ? '先整理的那批里有部分失败，请检查后再决定是否继续；' : '已先整理了一小批文件，去 115 看看效果，满意再继续整理剩下的' }}
        <strong>{{ canaryPausedCount }}</strong> 项。
      </span>
      <div class="flex items-center gap-2">
        <button
          v-if="lastUndoRunId"
          type="button"
          :disabled="!!undoBusyId"
          class="h-8 px-3 rounded-lg border border-current/30 bg-surface/80 font-semibold disabled:opacity-50"
          @click="rollbackUndoRun(lastUndoRunId)"
        >
          {{ undoBusyId === lastUndoRunId ? '还原中...' : '不满意，一键还原' }}
        </button>
        <button
          type="button"
          :disabled="executing"
          class="h-8 px-3.5 rounded-lg text-white font-semibold disabled:opacity-50"
          :class="canaryHadFailed ? 'bg-amber-600' : 'bg-emerald-600 hover:bg-emerald-700'"
          @click="canaryMode = false; openConfirmModal()"
        >
          满意，继续整理剩下的 {{ canaryPausedCount }} 个
        </button>
      </div>
    </div>

    <div v-else-if="pendingRulePatch" class="rounded-xl bg-emerald-500/10 border border-emerald-500/30 p-3.5 space-y-2 text-xs">
      <div class="flex items-start justify-between gap-3 flex-wrap">
        <div class="space-y-1">
          <div class="font-semibold text-emerald-800 dark:text-emerald-200">
            发现新的自动分类建议（仅新增，不影响你现有的分类设置）
          </div>
          <div v-if="pendingRulePatch.summary" class="text-ink-secondary">{{ pendingRulePatch.summary }}</div>
        </div>
        <div class="flex items-center gap-2 shrink-0">
          <button type="button" class="h-7 px-2.5 rounded-md border border-subtle bg-surface text-ink-secondary font-medium" @click="pendingRulePatch = null">
            暂不需要
          </button>
          <button
            type="button"
            :disabled="applyingRulePatch"
            class="h-7 px-3 rounded-md bg-emerald-600 hover:bg-emerald-700 text-white font-semibold disabled:opacity-50"
            @click="applyPendingRulePatch"
          >
            {{ applyingRulePatch ? '合并中...' : '一键添加到自动分类' }}
          </button>
        </div>
      </div>
    </div>

    <div v-else-if="truncateWarn" class="rounded-xl bg-amber-500/10 border border-amber-500/25 px-3.5 py-2 flex items-center justify-between gap-2 text-xs text-amber-800 dark:text-amber-300">
      <span>{{ truncateWarn }}</span>
      <button type="button" class="shrink-0 font-semibold" @click="truncateWarn = ''">关闭</button>
    </div>

    <div v-else-if="planSummary" class="rounded-xl bg-accent/10 border border-accent/25 px-3.5 py-2 text-xs text-accent">
      <strong>方案说明：</strong>{{ planSummary }}
    </div>

    <div
      v-if="deferredFidCount > 0"
      class="rounded-xl bg-sky-500/8 border border-sky-500/25 px-3.5 py-2.5 flex items-center justify-between gap-3 flex-wrap text-xs"
    >
      <div class="text-sky-800 dark:text-sky-200 leading-relaxed">
        ⚡ 已秒开预览（<strong>{{ deferredFidCount }}</strong> 项尚未向 115 查 ID，零风控消耗）· 可先审阅或合并分类规则，点击试跑/开始整理时会自动批量同步并缓存
      </div>
      <button
        type="button"
        :disabled="resolvingIndex || executing"
        class="h-7 px-3 rounded-md bg-sky-600 hover:bg-sky-700 text-white font-semibold shrink-0 disabled:opacity-50"
        @click="syncDeferredIndexManual"
      >
        {{ resolvingIndex ? '批量同步中...' : '批量同步 115 ID' }}
      </button>
    </div>

    <!-- Completion Receipt Card (replaces blank jump after finishing) -->
    <div
      v-if="lastCompletionReceipt && items.length === 0"
      class="loom-panel rounded-xl p-6 text-center space-y-3"
    >
      <div class="w-11 h-11 mx-auto rounded-full bg-emerald-500/15 text-emerald-600 dark:text-emerald-400 flex items-center justify-center">
        <PluginIcon icon="check" class="w-5 h-5" />
      </div>
      <div class="space-y-1">
        <h3 class="text-base font-semibold text-ink">
          整理完成，共处理 {{ lastCompletionReceipt.succeeded }} 个文件
        </h3>
        <p class="text-xs text-ink-muted">
          文件已整理至「{{ lastCompletionReceipt.targetLabel }}」。如果觉得不合适，随时可以一键还原到整理前的位置。
        </p>
      </div>
      <div class="flex items-center justify-center gap-2.5 flex-wrap pt-1">
        <button
          v-if="lastCompletionReceipt.usedGitPaths?.length"
          type="button"
          :disabled="gitClearingAll"
          class="h-9 px-4 rounded-lg border border-rose-500/35 bg-rose-500/10 text-rose-700 dark:text-rose-300 text-xs font-semibold disabled:opacity-50"
          @click="cleanUsedGitFiles(lastCompletionReceipt.usedGitPaths).then((r) => emit('toast', `已清理仓库中本次使用的 ${r.deleted || 0} 个文件`))"
        >
          {{ gitClearingAll ? '清理中...' : '清理仓库中的本次方案/清单' }}
        </button>
        <button
          v-if="lastCompletionReceipt.undoRunId"
          type="button"
          :disabled="!!undoBusyId"
          class="h-9 px-4 rounded-lg border border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300 text-xs font-semibold disabled:opacity-50"
          @click="rollbackUndoRun(lastCompletionReceipt.undoRunId)"
        >
          {{ undoBusyId === lastCompletionReceipt.undoRunId ? '正在还原...' : '一键撤销刚才的整理' }}
        </button>
        <button
          type="button"
          class="h-9 px-4 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold"
          @click="pickSourceFolder"
        >
          整理下一个文件夹
        </button>
      </div>
    </div>

    <!-- Beginner-Friendly 3-Step Empty State -->
    <div v-else-if="!items.length" class="loom-panel rounded-xl py-12 px-5 text-center space-y-5">
      <div class="space-y-1.5">
        <div class="w-11 h-11 mx-auto rounded-xl bg-accent/10 text-accent flex items-center justify-center">
          <PluginIcon icon="workbench" class="w-5 h-5" />
        </div>
        <h2 class="text-base font-semibold text-ink">三步轻松整理 115 网盘</h2>
        <p class="text-xs text-ink-muted max-w-md mx-auto">
          仅移动和清理文件名，不会永久删除文件；整理后随时可一键还原。
        </p>
      </div>

      <div class="grid grid-cols-1 sm:grid-cols-3 gap-2.5 max-w-2xl mx-auto text-left text-xs">
        <div class="p-3 rounded-lg bg-subtle/50 border border-subtle space-y-1">
          <div class="font-semibold text-ink">1. 选文件夹并扫描预览</div>
          <div class="text-ink-muted">选好文件夹后点击「扫描预览」，不会马上改动网盘。</div>
        </div>
        <div class="p-3 rounded-lg bg-subtle/50 border border-subtle space-y-1">
          <div class="font-semibold text-ink">2. 看看会怎么整理</div>
          <div class="text-ink-muted">清楚列出移动、改名与广告清理项，不想动的取消勾选。</div>
        </div>
        <div class="p-3 rounded-lg bg-subtle/50 border border-subtle space-y-1">
          <div class="font-semibold text-ink">3. 放心开始整理</div>
          <div class="text-ink-muted">默认先整理前 10 个看看效果，不满意一键还原。</div>
        </div>
      </div>

      <div class="flex items-center justify-center gap-2.5 flex-wrap">
        <button
          v-if="scanCid"
          type="button"
          :disabled="scanning"
          class="h-10 px-5 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold transition-colors disabled:opacity-50"
          @click="scan()"
        >
          {{ scanning ? '正在扫描文件夹...' : `扫描预览「${sourceDisplayLabel}」` }}
        </button>
        <button
          type="button"
          :disabled="scanning"
          class="h-10 px-4 rounded-lg text-xs font-semibold transition-colors disabled:opacity-50"
          :class="scanCid ? 'border border-subtle bg-surface hover:border-strong text-ink' : 'bg-accent hover:bg-accent-hover text-accent-fg'"
          @click="pickSourceFolder"
        >
          {{ scanCid ? '更换文件夹' : '选择要整理的文件夹' }}
        </button>
        <button
          v-if="defaultScanCid && scanCid !== defaultScanCid"
          type="button"
          :disabled="scanning"
          class="h-10 px-4 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink disabled:opacity-50"
          @click="scanCid = defaultScanCid; scanName = defaultScanName || '解压输出'; rootScanWarn = false"
        >
          选中「{{ defaultScanName || '解压输出' }}」
        </button>
        <button
          type="button"
          :disabled="gitLoading || gitPulling"
          class="h-10 px-4 rounded-lg border border-accent/30 bg-accent/10 hover:bg-accent hover:text-accent-fg text-accent text-xs font-semibold inline-flex items-center gap-1.5 transition-colors disabled:opacity-50"
          @click="quickPullGitPlan"
        >
          <PluginIcon icon="import" class="w-3.5 h-3.5" />
          <span>{{ gitPulling ? '拉取中...' : '从 Git 拉取 AI 方案' }}</span>
        </button>
      </div>
    </div>

    <!-- Active Preview Area: Simple List (default) or Dual-Pane (power users) -->
    <template v-else>
      <SimplePlanList
        v-if="workspaceMode === 'simple'"
        :key="'simple-' + sessionKey"
        ref="activePreviewRef"
        :items="items"
        :categories="rules?.categories || []"
        :extracting-pickcode="extractingPickcode"
        :failed-ids="failedIds"
        :output-label="outputDisplayLabel"
        @reset="resetPlan"
        @extract="triggerCloudExtract"
        @local-extract="triggerLocalExtract"
      />
      <DualTreePreview
        v-else
        :key="'dual-' + sessionKey"
        ref="activePreviewRef"
        v-model:view-mode="previewViewMode"
        :items="items"
        :categories="rules?.categories || []"
        :bundle-labels="BUNDLE_LABELS"
        :extracting-pickcode="extractingPickcode"
        :failed-ids="failedIds"
        @reset="resetPlan"
        @extract="triggerCloudExtract"
        @local-extract="triggerLocalExtract"
        @select-all="setAllSelected"
      />

      <!-- Mobile Sticky Bottom Primary Execute Bar -->
      <div class="md:hidden fixed bottom-[calc(3.75rem+env(safe-area-inset-bottom))] inset-x-0 z-20 px-4 py-2 bg-surface/95 backdrop-blur border-t border-subtle flex items-center justify-between gap-3">
        <div class="text-xs text-ink-secondary min-w-0 truncate">
          已选 <strong class="text-ink">{{ selectedCount }}</strong> 项 · 可一键还原
        </div>
        <button
          type="button"
          :disabled="executing || !selectedCount || collisionCount > 0"
          class="shrink-0 h-9 px-4 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold disabled:opacity-45"
          @click="openConfirmModal"
        >
          {{ executing ? `整理中 ${execProgress.done}/${execProgress.total}` : `开始整理 (${selectedCount})` }}
        </button>
      </div>
    </template>

    <!-- Confirm Execute Modal (Clear, Reassuring, Beginner-Friendly) -->
    <div
      v-if="confirmExecOpen"
      role="dialog"
      aria-modal="true"
      aria-labelledby="confirm-exec-title"
      class="fixed inset-0 z-50 flex items-end sm:items-center justify-center bg-slate-950/50 backdrop-blur-[2px] p-0 sm:p-6 overflow-y-auto"
      @click.self="confirmExecOpen = false"
    >
      <div class="loom-overlay w-full sm:max-w-lg bg-surface rounded-t-xl sm:rounded-xl border border-subtle overflow-hidden">
        <div class="px-5 py-3.5 border-b border-subtle flex items-center justify-between gap-3">
          <div>
            <h3 id="confirm-exec-title" class="font-semibold text-base text-ink">确认开始整理</h3>
            <p class="text-xs text-ink-muted mt-0.5">移动和改名随时可在「撤回记录」中一键还原</p>
          </div>
          <button type="button" aria-label="关闭确认弹窗" class="w-7 h-7 rounded-md border border-subtle text-ink-secondary hover:text-ink flex items-center justify-center" @click="confirmExecOpen = false">
            <PluginIcon icon="x" class="w-4 h-4" />
          </button>
        </div>

        <div class="p-5 space-y-3.5 text-xs">
          <div class="grid grid-cols-3 gap-2.5 text-center">
            <div class="p-2.5 rounded-lg bg-subtle/60 border border-subtle">
              <div class="text-lg font-semibold font-mono num-tabular text-accent">{{ execStats.moveCount }}</div>
              <div class="text-ink-muted mt-0.5">移动分类</div>
            </div>
            <div class="p-2.5 rounded-lg bg-subtle/60 border border-subtle">
              <div class="text-lg font-semibold font-mono num-tabular text-ink">{{ execStats.renameOnlyCount }}</div>
              <div class="text-ink-muted mt-0.5">仅改名</div>
            </div>
            <div class="p-2.5 rounded-lg bg-subtle/60 border border-subtle">
              <div class="text-lg font-semibold font-mono num-tabular" :class="execStats.trashCount > 0 ? 'text-red-600 dark:text-red-400' : 'text-ink'">{{ execStats.trashCount }}</div>
              <div class="text-ink-muted mt-0.5">移入回收站</div>
            </div>
          </div>

          <div class="rounded-lg bg-subtle/45 border border-subtle px-3.5 py-2.5 text-ink-secondary">
            目标位置：<strong class="text-ink">{{ outputDisplayLabel }}</strong>
          </div>

          <!-- Collapsed Safe Canary Strategy -->
          <div v-if="selectedCount > 10" class="rounded-lg bg-subtle/50 border border-subtle p-3 space-y-2">
            <button
              type="button"
              class="w-full flex items-center justify-between gap-2 text-left font-medium text-ink"
              @click="canaryExpanded = !canaryExpanded"
            >
              <span>
                安全策略：{{ canaryMode ? `先整理前 ${canaryLimit} 个看看效果（推荐）` : '一次性全部整理' }}
              </span>
              <span class="text-accent shrink-0">{{ canaryExpanded ? '收起' : '修改' }}</span>
            </button>
            <div v-if="canaryExpanded" class="pt-2 border-t border-subtle flex items-center gap-2 flex-wrap">
              <button
                type="button"
                class="px-2.5 py-1 rounded-md border font-medium"
                :class="canaryMode && canaryLimit === 10 ? 'border-accent bg-accent text-accent-fg' : 'border-subtle bg-surface text-ink-secondary'"
                @click="canaryMode = true; canaryLimit = 10"
              >
                先整理前 10 个（推荐）
              </button>
              <button
                type="button"
                class="px-2.5 py-1 rounded-md border font-medium"
                :class="canaryMode && canaryLimit === 50 ? 'border-accent bg-accent text-accent-fg' : 'border-subtle bg-surface text-ink-secondary'"
                @click="canaryMode = true; canaryLimit = 50"
              >
                先整理前 50 个
              </button>
              <button
                type="button"
                class="px-2.5 py-1 rounded-md border font-medium"
                :class="!canaryMode ? 'border-accent bg-accent text-accent-fg' : 'border-subtle bg-surface text-ink-secondary'"
                @click="canaryMode = false"
              >
                一次性全部整理
              </button>
            </div>
          </div>

          <!-- Trash Preview & Inline Keep Override -->
          <div v-if="selectedTrashItems.length > 0" class="rounded-lg bg-red-500/10 border border-red-500/25 p-3 space-y-2 text-red-700 dark:text-red-300">
            <div class="font-semibold">以下 {{ selectedTrashItems.length }} 个疑似广告/无用文件将移入 115 回收站：</div>
            <div class="space-y-1 max-h-28 overflow-y-auto">
              <div v-for="t in selectedTrashItems.slice(0, 5)" :key="t._uid" class="flex items-center justify-between gap-2 bg-surface/80 rounded px-2 py-1 text-ink">
                <span class="truncate">{{ t.original_name }}</span>
                <button type="button" class="shrink-0 text-accent hover:underline font-medium" @click="keepTrashInModal(t)">
                  保留不删
                </button>
              </div>
              <div v-if="selectedTrashItems.length > 5" class="text-[11px] opacity-80">
                另有 {{ selectedTrashItems.length - 5 }} 个文件…
              </div>
            </div>
            <label class="flex items-start gap-2 pt-1 cursor-pointer">
              <input type="checkbox" v-model="confirmTrash" class="w-4 h-4 mt-0.5 shrink-0" />
              <span>确认移入 115 回收站（以后遇到同款广告会自动识别，可在 115 回收站找回）</span>
            </label>
          </div>

          <!-- Review-Required Notice -->
          <label
            v-if="execStats.reviewCount > 0"
            class="flex items-start gap-2 rounded-lg bg-amber-500/10 border border-amber-500/25 p-3 text-amber-800 dark:text-amber-200 cursor-pointer"
          >
            <input type="checkbox" v-model="confirmReview" class="w-4 h-4 mt-0.5 shrink-0" />
            <span>包含 <strong>{{ execStats.reviewCount }}</strong> 个「拿不准年份/分类」的文件，确认按当前预览位置整理</span>
          </label>
        </div>

        <div class="px-5 pt-3 pb-[calc(0.75rem+env(safe-area-inset-bottom))] sm:pb-3 border-t border-subtle bg-subtle/35 flex justify-end gap-2">
          <button type="button" class="h-8 px-3.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink-secondary" @click="confirmExecOpen = false">
            取消
          </button>
          <button
            type="button"
            :disabled="(selectedTrashItems.length > 0 && !confirmTrash) || (execStats.reviewCount > 0 && !confirmReview) || !selectedCount"
            class="h-8 px-4 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold disabled:opacity-45 transition-colors"
            @click="execute(canaryMode)"
          >
            确认开始整理
          </button>
        </div>
      </div>
    </div>

    <!-- Unified External AI / Git Plan Modal (All Power Features Preserved, Zero Main-Canvas Clutter) -->
    <div
      v-if="externalPlanModalOpen"
      role="dialog"
      aria-modal="true"
      aria-labelledby="ext-plan-title"
      class="fixed inset-0 z-50 flex items-end sm:items-center justify-center bg-slate-950/50 backdrop-blur-[2px] p-0 sm:p-6"
      @click.self="externalPlanModalOpen = false"
    >
      <div class="loom-overlay w-full sm:max-w-2xl max-h-[86vh] bg-surface rounded-t-xl sm:rounded-xl border border-subtle overflow-hidden flex flex-col">
        <div class="px-5 py-3.5 border-b border-subtle flex items-center justify-between gap-3 shrink-0">
          <div>
            <h3 id="ext-plan-title" class="font-semibold text-base text-ink">外部 AI / Git 整理方案</h3>
            <p class="text-xs text-ink-muted mt-0.5">导出脱敏文件清单交给 AI 分析，或导入整理方案与自动分类规则</p>
          </div>
          <button type="button" aria-label="关闭外部方案弹窗" class="w-7 h-7 rounded-md border border-subtle text-ink-secondary hover:text-ink flex items-center justify-center" @click="externalPlanModalOpen = false">
            <PluginIcon icon="x" class="w-4 h-4" />
          </button>
        </div>

        <div class="p-5 space-y-5 overflow-y-auto loom-scroll flex-1 text-xs">
          <!-- Git Repository Config & Cleanup Header -->
          <div class="space-y-2.5">
            <div class="flex items-center justify-between gap-2 flex-wrap">
              <div class="font-semibold text-ink">Git 协作仓库</div>
              <div class="flex items-center gap-3">
                <button
                  type="button"
                  class="text-accent hover:underline font-medium"
                  @click="gitConfigExpanded = !gitConfigExpanded"
                >
                  {{ gitConfigExpanded ? '收起仓库配置' : (gitPlanCfg.repo ? `${gitPlanCfg.repo} (${gitPlanCfg.branch || 'main'}) · 修改配置` : '配置仓库') }}
                </button>
              </div>
            </div>
            <div v-if="gitConfigExpanded" class="rounded-lg border border-subtle bg-subtle/25 p-3 space-y-2">
              <div class="grid grid-cols-1 sm:grid-cols-12 gap-2">
                <input v-model="gitPlanCfg.repo" placeholder="仓库名，如 zaiwuli/loom-plans" class="sm:col-span-5 h-9 px-3 rounded-lg border border-subtle bg-surface focus:outline-none focus:border-accent" />
                <input v-model="gitPlanCfg.branch" placeholder="分支 (main)" class="sm:col-span-2 h-9 px-3 rounded-lg border border-subtle bg-surface focus:outline-none focus:border-accent" />
                <input v-model="gitPlanCfg.trees_dir" placeholder="清单目录 (trees)" class="sm:col-span-2 h-9 px-3 rounded-lg border border-subtle bg-surface focus:outline-none focus:border-accent" />
                <input v-model="gitPlanCfg.plans_dir" placeholder="方案目录 (plans)" class="sm:col-span-3 h-9 px-3 rounded-lg border border-subtle bg-surface focus:outline-none focus:border-accent" />
              </div>
              <div class="grid grid-cols-1 sm:grid-cols-12 gap-2">
                <input v-model="gitPlanCfg.token" type="password" :placeholder="gitPlanCfg.has_token ? '已保存加密 Token（留空不变；一键推送/清理需读写权限）' : 'GitHub Token（一键推送/清理需 Contents 读写权限）'" class="sm:col-span-6 h-9 px-3 rounded-lg border border-subtle bg-surface focus:outline-none focus:border-accent" />
                <input v-model="gitPlanCfg.proxy_url" :placeholder="gitPlanCfg.effective_proxy_url ? `代理：留空复用 TG (${gitPlanCfg.effective_proxy_url})` : '代理（留空复用 TG 代理，仅 Git 生效）'" class="sm:col-span-4 h-9 px-3 rounded-lg font-mono border border-subtle bg-surface focus:outline-none focus:border-accent" />
                <button type="button" :disabled="gitLoading" class="sm:col-span-2 h-9 px-3 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg font-semibold disabled:opacity-50" @click="saveGitPlanCfg(false)">
                  {{ gitLoading ? '刷新中...' : '保存并刷新' }}
                </button>
              </div>
            </div>

            <!-- Auto-clean Switch + One-Click Wipe Bar -->
            <div class="rounded-lg border border-subtle bg-subtle/35 px-3 py-2.5 flex items-center justify-between gap-3 flex-wrap">
              <label class="inline-flex items-center gap-2 cursor-pointer text-ink-secondary">
                <ToggleSwitch :model-value="!!gitPlanCfg.auto_clean_after_exec" @update:model-value="onToggleAutoCleanGit" />
                <span>执行完成后自动清理本次使用的仓库方案与目录树</span>
              </label>
              <div class="flex items-center gap-1.5 shrink-0">
                <template v-if="confirmClearGit">
                  <span class="text-rose-600 dark:text-rose-400 font-medium">确认清空？</span>
                  <button
                    type="button"
                    :disabled="gitClearingAll"
                    class="h-7 px-2.5 rounded-md bg-rose-600 hover:bg-rose-700 text-white font-semibold disabled:opacity-50"
                    @click="clearAllGitFiles"
                  >
                    {{ gitClearingAll ? '清空中...' : '确认清空' }}
                  </button>
                  <button
                    type="button"
                    class="h-7 px-2 rounded-md border border-subtle bg-surface text-ink-secondary"
                    @click="confirmClearGit = false"
                  >
                    取消
                  </button>
                </template>
                <button
                  v-else
                  type="button"
                  :disabled="gitClearingAll || (!gitPlanFiles.length && !gitTreeFiles.length)"
                  class="h-7 px-2.5 rounded-md border border-rose-500/30 bg-rose-500/10 text-rose-700 dark:text-rose-300 hover:bg-rose-600 hover:text-white font-semibold transition-colors disabled:opacity-40"
                  @click="confirmClearGit = true"
                >
                  一键清空 trees/ &amp; plans/ ({{ gitTreeFiles.length + gitPlanFiles.length }})
                </button>
              </div>
            </div>
          </div>

          <!-- Step 1: Push Directory Tree to Repo (One-Click) -->
          <div class="space-y-2.5 pt-4 border-t border-subtle">
            <div class="font-semibold text-ink">第 1 步：把当前目录清单推送到仓库（自动附带当前规则）</div>
            <div class="flex items-center gap-2 flex-wrap">
              <div class="inline-flex items-center gap-1.5 rounded-lg border border-subtle bg-subtle/50 px-2.5 h-8">
                <span class="text-ink-muted">导出层级</span>
                <select v-model="exportDepth" class="bg-transparent font-semibold text-ink focus:outline-none">
                  <option :value="0">全部层级（云端）</option>
                  <option :value="1">1 层</option>
                  <option :value="2">2 层</option>
                  <option :value="3">3 层</option>
                  <option :value="4">4 层</option>
                  <option :value="5">5 层</option>
                </select>
              </div>
              <button
                type="button"
                :disabled="gitPushing"
                class="h-8 px-3.5 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg font-semibold whitespace-nowrap disabled:opacity-50"
                @click="pushTreeToGit"
              >
                {{ gitPushing ? '推送中...' : '一键推送清单到仓库' }}
              </button>
              <label class="h-8 px-3 rounded-lg border border-accent/30 bg-accent/10 text-accent hover:bg-accent hover:text-accent-fg font-medium inline-flex items-center cursor-pointer transition-colors">
                转码外部 .txt 并推送
                <input type="file" accept=".txt" class="hidden" @change="onUploadTxtPushGit" />
              </label>
              <button
                type="button"
                :disabled="exportBusy"
                class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-ink-secondary font-medium disabled:opacity-50"
                @click="export115Tree"
              >
                {{ exportBusy ? '导出中...' : '仅下载到本地' }}
              </button>
              <label class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-ink-secondary font-medium inline-flex items-center cursor-pointer">
                仅转码 .txt 下载
                <input type="file" accept=".txt" class="hidden" @change="onUploadTxtEncode" />
              </label>
            </div>

            <div v-if="gitPushResult" class="rounded-lg bg-emerald-500/10 border border-emerald-500/30 p-3 space-y-2 text-emerald-800 dark:text-emerald-200">
              <div class="flex items-center justify-between gap-2 flex-wrap">
                <span class="font-semibold">已推送：{{ gitPushResult.path }}（共 {{ gitPushResult.count }} 项）</span>
                <div class="flex items-center gap-2">
                  <a
                    v-if="gitPushResult.html_url"
                    :href="gitPushResult.html_url"
                    target="_blank"
                    rel="noopener noreferrer"
                    class="underline font-medium"
                  >
                    在 GitHub 查看
                  </a>
                  <button
                    v-if="gitPushResult.ai_prompt"
                    type="button"
                    class="h-7 px-2.5 rounded-md bg-emerald-600 hover:bg-emerald-700 text-white font-semibold"
                    @click="copyText(gitPushResult.ai_prompt, '已复制给 AI 的指令')"
                  >
                    复制给 AI 的指令
                  </button>
                </div>
              </div>
              <div v-if="gitPushResult.ai_prompt" class="rounded bg-surface/80 px-2.5 py-1.5 text-[11px] text-ink-secondary select-all">
                {{ gitPushResult.ai_prompt }}
              </div>
            </div>

            <!-- Uploaded Trees List in Repo -->
            <div v-if="gitTreeFiles.length" class="space-y-1.5 pt-1">
              <div class="text-[11px] font-medium text-ink-muted">仓库 {{ gitPlanCfg.trees_dir || 'trees' }}/ 已有目录清单（{{ gitTreeFiles.length }}）</div>
              <div class="divide-y divide-[var(--border-subtle)] rounded-lg border border-subtle overflow-hidden">
                <div v-for="t in gitTreeFiles" :key="t.path" class="flex items-center justify-between gap-2 px-3 py-2 bg-surface hover:bg-subtle/40">
                  <div class="min-w-0 flex items-center gap-2">
                    <span class="font-mono text-ink truncate">{{ t.name }}</span>
                    <span class="text-[11px] text-ink-muted shrink-0">{{ formatFileSize(t.size) }}</span>
                  </div>
                  <button
                    type="button"
                    :disabled="gitDeletingPath === t.path || gitClearingAll"
                    class="shrink-0 h-7 px-2.5 rounded-md border border-rose-500/30 text-rose-600 dark:text-rose-400 hover:bg-rose-500/10 font-medium disabled:opacity-50"
                    @click="deleteGitFile(t.path)"
                  >
                    {{ gitDeletingPath === t.path ? '删除中...' : '删除' }}
                  </button>
                </div>
              </div>
            </div>
          </div>

          <!-- Step 2: Pull AI Plan from Repo (or Local Import) -->
          <div class="space-y-3 pt-4 border-t border-subtle">
            <div class="flex items-center justify-between gap-2 flex-wrap">
              <div class="font-semibold text-ink">第 2 步：从仓库 {{ gitPlanCfg.plans_dir || 'plans' }}/ 一键拉取 AI 方案</div>
              <div class="flex items-center gap-2">
                <button type="button" :disabled="gitLoading" class="h-7 px-3 rounded-md bg-accent/10 border border-accent/30 text-accent hover:bg-accent hover:text-accent-fg font-semibold transition-colors disabled:opacity-50" @click="loadGitPlanList(false)">
                  {{ gitLoading ? '刷新中...' : '刷新并检查方案' }}
                </button>
                <label class="h-7 px-2.5 rounded-md border border-subtle bg-surface hover:border-strong text-ink-secondary font-medium inline-flex items-center cursor-pointer">
                  导入本地文件
                  <input type="file" accept=".plan,.json,.txt,.loom.plan" class="hidden" @change="onUploadPlanFile" />
                </label>
                <label class="h-7 px-2.5 rounded-md border border-accent/30 bg-accent/10 text-accent font-medium inline-flex items-center cursor-pointer">
                  仅导入规则补丁
                  <input type="file" accept=".plan,.json,.txt,.loom.plan" class="hidden" @change="onUploadRulePatchFile" />
                </label>
              </div>
            </div>

            <div v-if="gitLoading" class="py-8 text-center text-ink-muted">正在读取方案列表...</div>
            <div v-else-if="!gitPlanFiles.length" class="py-7 px-4 text-center text-ink-muted rounded-lg border border-dashed border-subtle space-y-1">
              <div class="font-medium text-ink-secondary">仓库 {{ gitPlanCfg.plans_dir || 'plans' }}/ 下暂无整理方案</div>
              <div>先点上方「一键推送清单到仓库」并交给 AI 生成方案，写回仓库后点「刷新并检查方案」即可一键拉取预览。</div>
            </div>
            <div v-else class="divide-y divide-[var(--border-subtle)] rounded-lg border border-subtle overflow-hidden">
              <div v-for="f in gitPlanFiles" :key="f.path" class="flex items-center justify-between gap-2 px-3.5 py-2.5 bg-surface hover:bg-subtle/40">
                <div class="min-w-0 flex items-center gap-2">
                  <span class="font-mono text-ink truncate">{{ f.name }}</span>
                  <span class="text-[11px] text-ink-muted shrink-0">{{ formatFileSize(f.size) }}</span>
                </div>
                <div class="flex items-center gap-1.5 shrink-0">
                  <button
                    type="button"
                    :disabled="gitPulling || gitDeletingPath === f.path"
                    class="h-7 px-3 rounded-md bg-accent hover:bg-accent-hover text-accent-fg font-semibold disabled:opacity-50"
                    @click="pullGitPlan(f.path)"
                  >
                    {{ gitPulling ? '拉取中...' : '拉取预览' }}
                  </button>
                  <button
                    type="button"
                    :disabled="gitDeletingPath === f.path || gitClearingAll"
                    class="h-7 px-2.5 rounded-md border border-rose-500/30 text-rose-600 dark:text-rose-400 hover:bg-rose-500/10 font-medium disabled:opacity-50"
                    @click="deleteGitFile(f.path)"
                  >
                    {{ gitDeletingPath === f.path ? '删...' : '删除' }}
                  </button>
                </div>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- Cloud Extract Password Modal -->
    <div
      v-if="pwdModalItem"
      role="dialog"
      aria-modal="true"
      aria-labelledby="pwd-modal-title"
      class="fixed inset-0 z-50 flex items-end sm:items-center justify-center bg-slate-950/50 backdrop-blur-[2px] p-0 sm:p-6"
      @click.self="pwdModalItem = null"
    >
      <div class="loom-overlay w-full sm:max-w-lg bg-surface rounded-t-xl sm:rounded-xl border border-subtle overflow-hidden">
        <div class="px-5 py-3.5 border-b border-subtle flex items-center justify-between gap-3">
          <h3 id="pwd-modal-title" class="font-semibold text-base text-ink">输入压缩包解压密码</h3>
          <button type="button" aria-label="关闭密码输入框" class="w-7 h-7 rounded-md border border-subtle text-ink-secondary hover:text-ink flex items-center justify-center" @click="pwdModalItem = null">
            <PluginIcon icon="x" class="w-4 h-4" />
          </button>
        </div>
        <div class="p-5 space-y-3.5">
          <div class="rounded-lg bg-subtle/60 border border-subtle px-3 py-2 text-xs font-mono text-ink-secondary break-all">
            {{ pwdModalItem.original_name }}
          </div>
          <div class="space-y-1.5">
            <label for="cloud-extract-pwd" class="text-xs font-medium text-ink">解压密码</label>
            <input
              id="cloud-extract-pwd"
              v-model="pwdModalInput"
              type="text"
              placeholder="请输入密码，按回车重试"
              class="w-full h-9 px-3 rounded-lg text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent text-ink"
              @keyup.enter="!extractingPickcode && triggerCloudExtract(pwdModalItem, pwdModalInput)"
            />
          </div>
        </div>
        <div class="px-5 pt-3 pb-[calc(0.75rem+env(safe-area-inset-bottom))] sm:pb-3 border-t border-subtle bg-subtle/35 flex justify-end gap-2">
          <button type="button" class="h-8 px-3.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink-secondary" @click="pwdModalItem = null">
            取消
          </button>
          <button type="button" :disabled="!!extractingPickcode" class="h-8 px-4 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold disabled:opacity-50 transition-colors" @click="triggerCloudExtract(pwdModalItem, pwdModalInput)">
            {{ extractingPickcode ? '提交中...' : '重试解压' }}
          </button>
        </div>
      </div>
    </div>
  </div>
</template>
