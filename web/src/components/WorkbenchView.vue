<script setup>
import { ref, computed, watch, onMounted, onUnmounted, onActivated, onDeactivated } from 'vue'
import { api } from '../api/client'
import { displayCIDName } from '../api/cidNames'
import DualTreePreview from './DualTreePreview.vue'
import PluginIcon from './PluginIcon.vue'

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
const dualTreeRef = ref(null)

const scanning = ref(false)
const executing = ref(false)
const recomputing = ref(false)
const exportBusy = ref(false)
const execProgress = ref({ done: 0, total: 0 })

const canaryMode = ref(true)
const canaryLimit = ref(10)
const canaryPausedCount = ref(0)
const canaryHadFailed = ref(false)
const confirmExecOpen = ref(false)
const confirmTrash = ref(false)

const planSummary = ref('')
const pendingRulePatch = ref(null)
const applyingRulePatch = ref(false)
const truncateWarn = ref('')
const errors = ref([])
const failedIds = ref([])
const rollbackPlan = ref('')

const toolsMenuOpen = ref(false)
const toolsWrapRef = ref(null)
const aiDrawerOpen = ref(false)
const showRawCidInput = ref(false)
const exportDepth = ref(0)
const previewViewMode = ref('list') // list | grid

try {
  const savedView = localStorage.getItem('loom_wb_dst_view')
  if (savedView === 'list' || savedView === 'grid') previewViewMode.value = savedView
} catch {}

function setPreviewViewMode(mode) {
  previewViewMode.value = mode
  try {
    localStorage.setItem('loom_wb_dst_view', mode)
  } catch {}
}

const gitModalOpen = ref(false)
const gitLoading = ref(false)
const gitPulling = ref(false)
const gitPlanFiles = ref([])

const undoModalOpen = ref(false)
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

const selectedCount = computed(() => items.value.filter((x) => x.selected && x.fid).length)
const unmatchedCount = computed(() => items.value.filter((x) => !x.fid).length)
const collisionCount = computed(() => dualTreeRef.value?.collisionCount || 0)

const execStats = computed(() => {
  const outRoot = (outputCid.value || props.rules?.default_output_root_cid || '').trim()
  let moveCount = 0
  let renameOnlyCount = 0
  let trashCount = 0
  const dirs = new Set()
  for (const it of items.value) {
    if (!it.selected || !it.fid || it.locked) continue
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
  return { moveCount, renameOnlyCount, trashCount, newDirCount: dirs.size, hasOutputRoot: !!outRoot }
})

async function loadSnapshotIfEmpty() {
  if (items.value.length) return
  try {
    const sRes = await api('/api/v1/workbench/snapshot')
    if (sRes.has_snapshot && Array.isArray(sRes.items) && sRes.items.length) {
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
  if (scanning.value) return
  scanning.value = true
  errors.value = []
  failedIds.value = []
  planSummary.value = ''
  truncateWarn.value = ''
  try {
    const res = await api('/api/v1/workbench/scan', {
      method: 'POST',
      body: { cid: scanCid.value },
      timeoutMs: 60000
    })
    items.value = tagItems(res.items)
    originalSnapshot.value = JSON.parse(JSON.stringify(items.value))
    sessionKey.value++
    canaryPausedCount.value = 0
    canaryHadFailed.value = false
    emit('toast', `扫描完成，共 ${items.value.length} 项`)
  } catch (e) {
    emit('toast', e.message)
  } finally {
    scanning.value = false
  }
}

async function recompute() {
  if (recomputing.value) return
  recomputing.value = true
  try {
    const res = await api('/api/v1/workbench/recompute', { method: 'POST' })
    items.value = tagItems(res.items)
    originalSnapshot.value = JSON.parse(JSON.stringify(items.value))
    sessionKey.value++
    emit('toast', `零请求重算完成（共 ${items.value.length} 项）`)
  } catch (e) {
    emit('toast', e.message)
  } finally {
    recomputing.value = false
  }
}

function setAllSelected(flag) {
  for (const it of items.value) {
    if (flag && !it.fid) continue
    it.selected = flag
  }
}

function resetPlan() {
  items.value = JSON.parse(JSON.stringify(originalSnapshot.value || []))
  failedIds.value = []
  emit('toast', '已重置为初始整理方案')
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
  emit('toast', '已导出回滚方案，重新导入即可恢复本批文件')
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
      emit('toast', `已导出 ${res.count} 项（已触发目录上限截断，请看页面提示）`)
    } else if (res.mode === 'cloud_full') {
      emit('toast', `已通过 115 云端导出全部层级目录清单（共 ${res.count} 项）`)
    } else {
      emit('toast', `已导出脱敏目录清单（共 ${res.count} 项）`)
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
    emit('toast', `外部目录树已转码导出（共 ${res.count} 项）`)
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
  truncateWarn.value = res.truncated ? res.truncate_reason || '方案内容因安全上限被截断' : ''
  errors.value = []
  failedIds.value = []
  rollbackPlan.value = ''
  canaryPausedCount.value = 0
  canaryHadFailed.value = false
  aiDrawerOpen.value = false
  const unmatched = res.unmatched_count || 0
  if (items.value.length === 0 && pendingRulePatch.value) {
    emit('toast', `${label}（含 AI 分类与规则补充建议，请点击上方卡片合并）`)
  } else {
    const patchHint = pendingRulePatch.value ? '，含分类/规则补充建议' : ''
    emit('toast', unmatched > 0 ? `${label}（共 ${items.value.length} 项，${unmatched} 项未匹配已跳过${patchHint}）` : `${label}（共 ${items.value.length} 项${patchHint}）`)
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
      timeoutMs: 60000
    })
    applyImportedPlan(res, '已导入执行方案')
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
    emit('toast', res.message || '分类与规则补充已合并生效')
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
    emit('reload-meta')
    emit('toast', res.message || '已从文件合并分类与规则补丁')
  } catch (e) {
    emit('toast', e.message)
  }
}

async function openGitPlanModal() {
  gitModalOpen.value = true
  await loadGitPlanList()
}

async function saveGitPlanCfg() {
  try {
    const res = await api('/api/v1/settings/gitplan', { method: 'PUT', body: props.gitPlanCfg })
    if (res.config) emit('update:gitPlanCfg', { ...res.config, token: '' })
    else emit('update:gitPlanCfg', { ...props.gitPlanCfg, token: '' })
    emit('toast', 'Git 仓库配置已保存')
    if (gitModalOpen.value) await loadGitPlanList()
  } catch (e) {
    emit('toast', e.message)
  }
}

async function loadGitPlanList() {
  gitLoading.value = true
  try {
    const res = await api('/api/v1/plans/git-list')
    gitPlanFiles.value = res.files || []
  } catch (e) {
    gitPlanFiles.value = []
    emit('toast', e.message)
  } finally {
    gitLoading.value = false
  }
}

async function pullGitPlan(filePath) {
  gitPulling.value = true
  try {
    const res = await api('/api/v1/plans/git-pull', {
      method: 'POST',
      body: { path: filePath, root_cid: scanCid.value || '' },
      timeoutMs: 60000
    })
    gitModalOpen.value = false
    applyImportedPlan(res, '已从 Git 拉取方案')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    gitPulling.value = false
  }
}

function applyMovedCidUpdates(updates) {
  if (!updates) return
  for (const it of items.value) {
    if (it.fid && updates[it.fid]) {
      it.source_cid = updates[it.fid]
    }
  }
}

async function execute(runCanary = canaryMode.value, retryFailedOnly = false) {
  confirmExecOpen.value = false
  if (collisionCount.value > 0) {
    emit('toast', '存在目标重名冲突，请先点击「定位冲突项」修正')
    return
  }
  const failedFilter = new Set(failedIds.value)
  const chosen = items.value.filter((x) => x.selected && x.fid && (!retryFailedOnly || failedFilter.has(x.fid)))
  if (!chosen.length || executing.value) return
  executing.value = true
  errors.value = []
  execProgress.value = { done: 0, total: runCanary ? Math.min(chosen.length, canaryLimit.value) : chosen.length }

  const srcRoot = scanCid.value || props.p115RootCid || '0'
  try {
    if (runCanary && chosen.length > canaryLimit.value) {
      const res = await api('/api/v1/workbench/execute', {
        method: 'POST',
        body: {
          source_cid: srcRoot,
          output_cid: outputCid.value,
          canary: true,
          canary_limit: canaryLimit.value,
          confirm_trash: confirmTrash.value,
          items: chosen
        },
        timeoutMs: 120000
      })
      applyMovedCidUpdates(res.moved_cid_updates)
      const doneSet = new Set(res.done_ids || [])
      items.value = items.value.filter((it) => !doneSet.has(it.fid))
      originalSnapshot.value = originalSnapshot.value.filter((it) => !doneSet.has(it.fid))
      errors.value = res.errors || []
      failedIds.value = res.failed_ids || []
      if (res.rollback_plan) rollbackPlan.value = res.rollback_plan
      canaryPausedCount.value = items.value.filter((x) => x.selected && x.fid).length
      canaryHadFailed.value = (res.failed || 0) > 0
      emit('toast', `第 1 批试跑完成（成功 ${res.succeeded} / 失败 ${res.failed}），核对后可继续余下 ${canaryPausedCount.value} 项`)
      return
    }

    const chunkSize = 50
    let totalSucceeded = 0
    let totalFailed = 0
    const allErrors = []
    const allFailedIds = []
    for (let i = 0; i < chosen.length; i += chunkSize) {
      const chunk = chosen.slice(i, i + chunkSize)
      const res = await api('/api/v1/workbench/execute', {
        method: 'POST',
        body: {
          source_cid: srcRoot,
          output_cid: outputCid.value,
          canary: false,
          confirm_trash: confirmTrash.value,
          items: chunk
        },
        timeoutMs: 120000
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
      execProgress.value = { done: Math.min(i + chunk.length, chosen.length), total: chosen.length }
      if (res.risk_halted) {
        allErrors.push('触发 115 风控/限流保护，已立即停止后续批次，请等待冷却后重试')
        break
      }
    }
    errors.value = allErrors
    failedIds.value = allFailedIds
    canaryPausedCount.value = 0
    canaryHadFailed.value = false
    if (totalFailed > 0) {
      emit('toast', `归档部分完成: 成功 ${totalSucceeded}，失败 ${totalFailed}（已标红失败项可直接重试）`)
    } else {
      emit('toast', `归档全部完成: 共成功 ${totalSucceeded} 项`)
      if (items.value.length === 0) await scan()
    }
  } catch (e) {
    errors.value = [...errors.value, e.message]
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
    emit('toast', '已提交 115 云端解压，可在「任务中心」查看进度')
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
  if (!item.pickcode) return
  try {
    await api('/api/v1/extract/local', {
      method: 'POST',
      body: { pickcode: item.pickcode, file_name: item.original_name || '' }
    })
    emit('toast', '已启动本地 7z 流式兜底解压，可在「任务中心」查看进度')
    emit('refresh-tasks')
  } catch (e) {
    emit('toast', e.message)
  }
}

async function rollbackUndoRun(id) {
  if (undoBusyId.value) return
  undoBusyId.value = id
  try {
    const res = await api(`/api/v1/workbench/undo-runs/${id}/rollback`, { method: 'POST', timeoutMs: 120000 })
    emit('toast', `撤回完成: 已还原 ${res.restored || 0} 项，失败 ${res.failed || 0} 项`)
    emit('reload-meta')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    undoBusyId.value = ''
  }
}

function formatTimeShort(ts) {
  if (!ts) return '--'
  const d = new Date(ts * 1000)
  return d.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
}

function openAiTools() {
  aiDrawerOpen.value = true
  toolsMenuOpen.value = false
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

function onKeydown(e) {
  if (e.key === 'Escape') {
    if (pwdModalItem.value) { e.stopImmediatePropagation(); pwdModalItem.value = null; return }
    if (gitModalOpen.value) { e.stopImmediatePropagation(); gitModalOpen.value = false; return }
    if (undoModalOpen.value) { e.stopImmediatePropagation(); undoModalOpen.value = false; return }
    if (confirmExecOpen.value) { e.stopImmediatePropagation(); confirmExecOpen.value = false; return }
    if (toolsMenuOpen.value) { toolsMenuOpen.value = false }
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
  bindWorkbenchListeners()
})
onActivated(bindWorkbenchListeners)
onDeactivated(unbindWorkbenchListeners)
onUnmounted(unbindWorkbenchListeners)

defineExpose({ scan, openAiTools, setOutputRoot, loadSnapshotIfEmpty })
</script>

<template>
  <div class="space-y-3">
    <!-- Tier 1: Streamlined Directory Flow & Primary Actions -->
    <section class="loom-panel rounded-xl p-3 space-y-2.5">
      <div class="flex flex-col xl:flex-row xl:items-center justify-between gap-2.5">
        <!-- Connected Path Flow Bar -->
        <div class="flex flex-col sm:flex-row sm:items-center gap-2 flex-1 min-w-0">
          <div class="flex items-center justify-between gap-2 px-3 h-9 rounded-lg bg-subtle/60 border border-subtle flex-1 min-w-0">
            <div class="flex items-center gap-2 min-w-0">
              <PluginIcon icon="folder" class="w-4 h-4 text-amber-600 dark:text-amber-400 shrink-0" />
              <span class="text-xs text-ink-muted shrink-0">源目录</span>
              <span class="text-xs font-semibold text-ink truncate">
                {{ displayCIDName(scanCid, scanName, '根目录（默认）') }}
              </span>
            </div>
            <button
              type="button"
              class="shrink-0 text-xs font-medium text-accent hover:underline whitespace-nowrap"
              @click="emit('open-picker', (f) => { scanCid = f.cid; scanName = f.name; items = [] })"
            >
              更改
            </button>
          </div>

          <PluginIcon icon="arrowRight" class="w-4 h-4 text-ink-muted shrink-0 hidden sm:block" />

          <div class="flex items-center justify-between gap-2 px-3 h-9 rounded-lg bg-subtle/60 border border-subtle flex-1 min-w-0">
            <div class="flex items-center gap-2 min-w-0">
              <PluginIcon icon="archive" class="w-4 h-4 text-accent shrink-0" />
              <span class="text-xs text-ink-muted shrink-0">目标库</span>
              <span class="text-xs font-semibold text-ink truncate">
                {{ displayCIDName(outputCid || rules?.default_output_root_cid, outputName, '按预览结构整理') }}
              </span>
            </div>
            <div class="flex items-center gap-2 shrink-0">
              <button
                v-if="outputCid"
                type="button"
                class="text-xs text-ink-muted hover:text-ink"
                @click="outputCid = ''; outputName = ''"
              >
                清空
              </button>
              <button
                type="button"
                class="text-xs font-medium text-accent hover:underline whitespace-nowrap"
                @click="emit('open-picker', (f) => { outputCid = f.cid; outputName = f.name })"
              >
                更改
              </button>
            </div>
          </div>
        </div>

        <!-- Primary Action Cluster -->
        <div class="flex items-center gap-2 shrink-0 flex-wrap justify-end">
          <div class="inline-flex p-0.5 rounded-lg bg-subtle border border-subtle h-9 items-center" role="group" aria-label="视图切换">
            <button
              type="button"
              title="列表视图"
              class="h-8 px-2.5 rounded-md inline-flex items-center gap-1.5 text-xs font-medium whitespace-nowrap transition-colors"
              :class="previewViewMode === 'list' ? 'bg-accent text-accent-fg shadow-sm font-semibold' : 'text-ink-secondary hover:text-ink'"
              @click="setPreviewViewMode('list')"
            >
              <PluginIcon icon="list" class="w-3.5 h-3.5" />
              <span>列表</span>
            </button>
            <button
              type="button"
              title="图标视图"
              class="h-8 px-2.5 rounded-md inline-flex items-center gap-1.5 text-xs font-medium whitespace-nowrap transition-colors"
              :class="previewViewMode === 'grid' ? 'bg-accent text-accent-fg shadow-sm font-semibold' : 'text-ink-secondary hover:text-ink'"
              @click="setPreviewViewMode('grid')"
            >
              <PluginIcon icon="grid" class="w-3.5 h-3.5" />
              <span>图标</span>
            </button>
          </div>

          <div ref="toolsWrapRef" class="relative">
            <button
              type="button"
              :aria-expanded="toolsMenuOpen"
              class="h-9 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink-secondary hover:text-ink inline-flex items-center gap-1.5 whitespace-nowrap transition-colors"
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
                type="button"
                class="w-full px-3 py-2 text-left text-ink-secondary hover:bg-subtle hover:text-ink flex items-center justify-between"
                @click="aiDrawerOpen = !aiDrawerOpen; toolsMenuOpen = false"
              >
                <span>AI 外部方案工具栏</span>
                <span class="text-accent">{{ aiDrawerOpen ? '已开' : '' }}</span>
              </button>
              <button
                v-if="items.length"
                type="button"
                :disabled="recomputing"
                class="w-full px-3 py-2 text-left text-ink-secondary hover:bg-subtle hover:text-ink disabled:opacity-50"
                @click="toolsMenuOpen = false; recompute()"
              >
                {{ recomputing ? '重算中...' : '0 请求重算规则' }}
              </button>
              <button
                type="button"
                class="w-full px-3 py-2 text-left text-ink-secondary hover:bg-subtle hover:text-ink flex items-center justify-between"
                @click="toolsMenuOpen = false; undoModalOpen = true"
              >
                <span>服务端撤回历史</span>
                <span v-if="undoRuns.length" class="font-mono num-tabular text-ink-muted">{{ undoRuns.length }}</span>
              </button>
              <button
                type="button"
                class="w-full px-3 py-2 text-left text-ink-secondary hover:bg-subtle hover:text-ink flex items-center justify-between"
                @click="showRawCidInput = !showRawCidInput; toolsMenuOpen = false"
              >
                <span>手动输入目录 CID</span>
                <span class="text-accent">{{ showRawCidInput ? '已开' : '' }}</span>
              </button>
            </div>
          </div>

          <button
            type="button"
            :disabled="scanning"
            class="h-9 px-3.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold text-ink whitespace-nowrap transition-colors disabled:opacity-50"
            @click="scan()"
          >
            {{ scanning ? '扫描中...' : '扫描预览' }}
          </button>

          <button
            type="button"
            :disabled="executing || !selectedCount || collisionCount > 0"
            class="h-9 px-4 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold whitespace-nowrap transition-colors disabled:opacity-45"
            @click="confirmTrash = false; confirmExecOpen = true"
          >
            {{ executing ? (execProgress.total ? `执行中 ${execProgress.done}/${execProgress.total}` : '执行中...') : `执行归档 (${selectedCount})` }}
          </button>
        </div>
      </div>

      <!-- Optional Raw CID Input -->
      <div v-if="showRawCidInput" class="grid grid-cols-1 md:grid-cols-2 gap-2 pt-2 border-t border-subtle">
        <input
          v-model="scanCid"
          placeholder="手动输入源目录 CID"
          class="h-8 px-3 rounded-lg text-xs font-mono border border-subtle bg-subtle/50 focus:bg-surface focus:outline-none focus:border-accent"
          @input="scanName = ''"
        />
        <input
          v-model="outputCid"
          placeholder="手动输入目标归档分类库 CID"
          class="h-8 px-3 rounded-lg text-xs font-mono border border-subtle bg-subtle/50 focus:bg-surface focus:outline-none focus:border-accent"
          @input="outputName = ''"
        />
      </div>

      <!-- Optional AI External Plan Toolbar -->
      <div v-if="aiDrawerOpen" class="pt-2.5 border-t border-subtle flex items-center gap-2 flex-wrap text-xs">
        <div class="inline-flex items-center gap-1.5 rounded-lg border border-subtle bg-subtle/50 px-2.5 h-8">
          <span class="text-ink-muted">导出深度</span>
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
          :disabled="exportBusy"
          class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong font-medium whitespace-nowrap disabled:opacity-50"
          @click="export115Tree"
        >
          {{ exportBusy ? (Number(exportDepth) === 0 ? '云端导出中...' : '导出中...') : '导出脱敏目录清单' }}
        </button>
        <label class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong font-medium inline-flex items-center cursor-pointer whitespace-nowrap">
          转码外部 .txt
          <input type="file" accept=".txt" class="hidden" @change="onUploadTxtEncode" />
        </label>
        <label class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong font-medium inline-flex items-center cursor-pointer whitespace-nowrap">
          导入本地方案
          <input type="file" accept=".plan,.json,.txt,.loom.plan" class="hidden" @change="onUploadPlanFile" />
        </label>
        <label class="h-8 px-3 rounded-lg border border-accent/30 bg-accent/10 text-accent hover:bg-accent hover:text-accent-fg font-medium inline-flex items-center cursor-pointer whitespace-nowrap transition-colors">
          导入分类/规则补丁
          <input type="file" accept=".plan,.json,.txt,.loom.plan" class="hidden" @change="onUploadRulePatchFile" />
        </label>
        <button
          type="button"
          class="h-8 px-3 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg font-semibold whitespace-nowrap"
          @click="openGitPlanModal"
        >
          从 Git 拉取
        </button>
      </div>
    </section>

    <!-- Contextual Notices -->
    <div v-if="planSummary" class="rounded-lg bg-accent/10 border border-accent/25 px-3.5 py-2 text-xs text-accent">
      <strong>方案说明:</strong> {{ planSummary }}
    </div>
    <div v-if="pendingRulePatch" class="rounded-lg bg-emerald-500/10 border border-emerald-500/30 p-3.5 space-y-2.5 text-xs">
      <div class="flex items-start justify-between gap-3 flex-wrap">
        <div class="space-y-1">
          <div class="font-semibold text-emerald-800 dark:text-emerald-200">
            检测到 AI 分类与规则补充建议（仅追加去重，不覆盖已有规则）
          </div>
          <div v-if="pendingRulePatch.summary" class="text-ink-secondary">{{ pendingRulePatch.summary }}</div>
        </div>
        <div class="flex items-center gap-2 shrink-0">
          <button
            type="button"
            class="h-7 px-2.5 rounded-md border border-subtle bg-surface text-ink-secondary font-medium"
            @click="pendingRulePatch = null"
          >
            暂不合并
          </button>
          <button
            type="button"
            :disabled="applyingRulePatch"
            class="h-7 px-3 rounded-md bg-emerald-600 hover:bg-emerald-700 text-white font-semibold disabled:opacity-50 transition-colors"
            @click="applyPendingRulePatch"
          >
            {{ applyingRulePatch ? '合并中...' : '一键合并到分类与规则库' }}
          </button>
        </div>
      </div>
      <div class="flex flex-wrap gap-1.5 text-[11px]">
        <span v-if="pendingRulePatch.add_categories?.length" class="px-2 py-0.5 rounded bg-surface border border-emerald-500/30 text-emerald-700 dark:text-emerald-300 font-medium">
          新增一级分类 {{ pendingRulePatch.add_categories.length }} 个：{{ pendingRulePatch.add_categories.map((c) => c.name || c.target_path).join('、') }}
        </span>
        <span v-if="pendingRulePatch.category_patches?.length" class="px-2 py-0.5 rounded bg-surface border border-emerald-500/30 text-emerald-700 dark:text-emerald-300 font-medium">
          补充分类/作者规则 {{ pendingRulePatch.category_patches.length }} 项
        </span>
        <span v-if="pendingRulePatch.add_strip_prefixes?.length" class="px-2 py-0.5 rounded bg-surface border border-subtle text-ink-secondary">
          清洗前缀 +{{ pendingRulePatch.add_strip_prefixes.length }}
        </span>
        <span v-if="pendingRulePatch.add_regex_rules?.length" class="px-2 py-0.5 rounded bg-surface border border-subtle text-ink-secondary">
          正则规则 +{{ pendingRulePatch.add_regex_rules.length }}
        </span>
        <span v-if="(pendingRulePatch.add_ad_exts?.length || 0) + (pendingRulePatch.add_ad_keywords?.length || 0) > 0" class="px-2 py-0.5 rounded bg-surface border border-subtle text-ink-secondary">
          垃圾/广告规则 +{{ (pendingRulePatch.add_ad_exts?.length || 0) + (pendingRulePatch.add_ad_keywords?.length || 0) }}
        </span>
      </div>
    </div>
    <div v-if="truncateWarn" class="rounded-lg bg-amber-500/10 border border-amber-500/25 px-3.5 py-2 flex items-center justify-between gap-2 text-xs text-amber-700 dark:text-amber-300">
      <span>{{ truncateWarn }}</span>
      <button type="button" class="shrink-0 font-semibold" @click="truncateWarn = ''">关闭</button>
    </div>
    <div v-if="unmatchedCount > 0" class="rounded-lg bg-amber-500/10 border border-amber-500/25 px-3.5 py-2 text-xs text-amber-700 dark:text-amber-300">
      有 <strong>{{ unmatchedCount }}</strong> 项未在当前源目录匹配到文件，已自动跳过。
    </div>
    <div v-if="errors.length" class="rounded-lg bg-red-500/10 border border-red-500/25 p-3.5 space-y-2 text-xs text-red-700 dark:text-red-300">
      <div class="flex items-center justify-between gap-2">
        <span class="font-semibold">上次执行有 {{ errors.length }} 条报错:</span>
        <div class="flex items-center gap-2">
          <button
            v-if="failedIds.length"
            type="button"
            :disabled="executing"
            class="h-7 px-2.5 rounded-md bg-red-600 text-white font-semibold disabled:opacity-50"
            @click="execute(false, true)"
          >
            仅重试失败项
          </button>
          <button type="button" class="font-semibold" @click="errors = []">关闭</button>
        </div>
      </div>
      <ul class="space-y-1 list-disc pl-4">
        <li v-for="(err, i) in errors" :key="i" class="break-all">{{ err }}</li>
      </ul>
    </div>

    <div
      v-if="canaryPausedCount > 0"
      class="rounded-lg p-3 flex items-center justify-between gap-3 flex-wrap text-xs border"
      :class="canaryHadFailed ? 'bg-amber-500/10 border-amber-500/30 text-amber-700 dark:text-amber-200' : 'bg-emerald-500/10 border-emerald-500/30 text-emerald-700 dark:text-emerald-200'"
    >
      <span>
        {{ canaryHadFailed ? '第 1 批试跑存在部分失败，请检查后再继续；' : '第 1 批试跑完成，核对 115 效果后可继续余下' }}
        <strong>{{ canaryPausedCount }}</strong> 项。
      </span>
      <div class="flex items-center gap-2">
        <button v-if="rollbackPlan" type="button" class="h-7 px-2.5 rounded-md border border-current/30 font-semibold" @click="downloadRollbackPlan">
          导出回滚方案
        </button>
        <button
          type="button"
          :disabled="executing"
          class="h-7 px-3 rounded-md text-white font-semibold disabled:opacity-50"
          :class="canaryHadFailed ? 'bg-amber-600' : 'bg-emerald-600'"
          @click="canaryMode = false; confirmExecOpen = true"
        >
          继续余下批次
        </button>
      </div>
    </div>
    <div
      v-else-if="rollbackPlan"
      class="rounded-lg bg-subtle/60 border border-subtle px-3.5 py-2 flex items-center justify-between gap-2 text-xs text-ink-secondary"
    >
      <span>刚完成一批归档，如需撤回可导出回滚方案。</span>
      <button type="button" class="h-7 px-2.5 rounded-md border border-subtle bg-surface font-semibold" @click="downloadRollbackPlan">
        导出回滚方案
      </button>
    </div>

    <!-- Empty / Dual-Pane Preview -->
    <div v-if="!items.length" class="loom-panel rounded-xl py-16 px-4 text-center space-y-2.5">
      <div class="w-10 h-10 mx-auto rounded-lg bg-subtle border border-subtle flex items-center justify-center text-ink-muted">
        <PluginIcon icon="workbench" class="w-5 h-5" />
      </div>
      <div class="text-sm font-semibold text-ink">准备预览整理方案</div>
      <p class="text-xs text-ink-muted max-w-md mx-auto">
        选好源目录后点击右上角「扫描预览」，或点击「更多工具」导入外部 AI / Git 整理计划。
      </p>
    </div>
    <DualTreePreview
      v-else
      :key="sessionKey"
      ref="dualTreeRef"
      v-model:view-mode="previewViewMode"
      :items="items"
      :bundle-labels="BUNDLE_LABELS"
      :extracting-pickcode="extractingPickcode"
      :failed-ids="failedIds"
      @reset="resetPlan"
      @extract="triggerCloudExtract"
      @local-extract="triggerLocalExtract"
      @select-all="setAllSelected"
    />

    <!-- Confirm Execute Safe Archive Modal -->
    <div
      v-if="confirmExecOpen"
      role="dialog"
      aria-modal="true"
      aria-labelledby="confirm-exec-title"
      class="fixed inset-0 z-50 flex items-end sm:items-center justify-center bg-slate-950/50 backdrop-blur-[2px] p-0 sm:p-6 overflow-y-auto"
      @click.self="confirmExecOpen = false"
    >
      <div class="loom-overlay w-full sm:max-w-xl bg-surface rounded-t-xl sm:rounded-xl border border-subtle overflow-hidden">
        <div class="px-5 py-3.5 border-b border-subtle flex items-center justify-between gap-3">
          <div>
            <h3 id="confirm-exec-title" class="font-semibold text-lg text-ink">确认执行安全归档</h3>
            <p class="text-xs text-ink-muted mt-0.5">按每批不超过 50 项限速执行，支持服务端一键撤回</p>
          </div>
          <button type="button" aria-label="关闭确认执行弹窗" class="w-7 h-7 rounded-md border border-subtle text-ink-secondary hover:text-ink flex items-center justify-center" @click="confirmExecOpen = false">
            <PluginIcon icon="x" class="w-4 h-4" />
          </button>
        </div>
        <div class="p-5 space-y-4">
          <div class="grid grid-cols-3 gap-2.5 text-center">
            <div class="p-3 rounded-lg bg-subtle/60 border border-subtle">
              <div class="text-lg font-semibold font-mono num-tabular text-accent">{{ execStats.moveCount }}</div>
              <div class="text-xs text-ink-muted mt-0.5">移动文件</div>
            </div>
            <div class="p-3 rounded-lg bg-subtle/60 border border-subtle">
              <div class="text-lg font-semibold font-mono num-tabular text-ink">{{ execStats.renameOnlyCount }}</div>
              <div class="text-xs text-ink-muted mt-0.5">仅改名</div>
            </div>
            <div class="p-3 rounded-lg bg-subtle/60 border border-subtle">
              <div class="text-lg font-semibold font-mono num-tabular text-ink">{{ execStats.newDirCount }}</div>
              <div class="text-xs text-ink-muted mt-0.5">涉及目录</div>
            </div>
          </div>
          <div class="rounded-lg bg-subtle/45 border border-subtle px-3.5 py-2.5 text-xs text-ink-secondary leading-relaxed">
            将对已勾选的 <strong class="text-ink">{{ selectedCount }}</strong> 项安全执行；目标位置:
            <strong class="text-ink">{{ displayCIDName(outputCid || rules?.default_output_root_cid, outputName, '在源目录下按预览结构整理') }}</strong>。
          </div>
          <div v-if="selectedCount > 10" class="space-y-2.5 rounded-lg bg-subtle/50 border border-subtle p-3.5 text-xs">
            <label class="flex items-center gap-2 font-medium text-ink cursor-pointer">
              <input type="checkbox" v-model="canaryMode" class="w-4 h-4" />
              <span>分批试跑: 先动前几项核对效果后再继续全量执行</span>
            </label>
            <div v-if="canaryMode" class="flex items-center gap-2 pl-6">
              <span class="text-ink-muted">首批试跑数量:</span>
              <button
                type="button"
                class="px-2.5 py-1 rounded-md border text-xs font-semibold transition-colors"
                :class="canaryLimit === 10 ? 'border-accent bg-accent text-accent-fg' : 'border-subtle bg-surface text-ink-secondary'"
                @click="canaryLimit = 10"
              >
                10 项
              </button>
              <button
                type="button"
                class="px-2.5 py-1 rounded-md border text-xs font-semibold transition-colors"
                :class="canaryLimit === 50 ? 'border-accent bg-accent text-accent-fg' : 'border-subtle bg-surface text-ink-secondary'"
                @click="canaryLimit = 50"
              >
                50 项
              </button>
            </div>
          </div>
          <label
            v-if="execStats.trashCount > 0"
            class="flex items-start gap-2.5 rounded-lg bg-red-500/10 border border-red-500/25 p-3.5 text-xs text-red-700 dark:text-red-300 cursor-pointer"
          >
            <input type="checkbox" v-model="confirmTrash" class="w-4 h-4 mt-0.5 shrink-0" />
            <span>
              确认将 <strong>{{ execStats.trashCount }}</strong> 个广告/垃圾文件直接移入 115 回收站（同时加入 SHA1 黑名单，不进入回滚方案）
            </span>
          </label>
        </div>
        <div class="px-5 pt-3 pb-[calc(0.75rem+env(safe-area-inset-bottom))] sm:pb-3 border-t border-subtle bg-subtle/35 flex justify-end gap-2">
          <button type="button" class="h-8 px-3.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink-secondary" @click="confirmExecOpen = false">
            取消
          </button>
          <button
            type="button"
            :disabled="execStats.trashCount > 0 && !confirmTrash"
            class="h-8 px-4 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold disabled:opacity-45 transition-colors"
            @click="execute(canaryMode)"
          >
            确认执行
          </button>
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
          <h3 id="pwd-modal-title" class="font-semibold text-lg text-ink">输入压缩包解压密码</h3>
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
              placeholder="请输入压缩包密码，按回车直接重试"
              class="w-full h-9 px-3 rounded-lg text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent text-ink"
              @keyup.enter="triggerCloudExtract(pwdModalItem, pwdModalInput)"
            />
          </div>
        </div>
        <div class="px-5 pt-3 pb-[calc(0.75rem+env(safe-area-inset-bottom))] sm:pb-3 border-t border-subtle bg-subtle/35 flex justify-end gap-2">
          <button type="button" class="h-8 px-3.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink-secondary" @click="pwdModalItem = null">
            取消
          </button>
          <button type="button" class="h-8 px-4 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold transition-colors" @click="triggerCloudExtract(pwdModalItem, pwdModalInput)">
            重试云解压
          </button>
        </div>
      </div>
    </div>

    <!-- Git Plan Pull Modal -->
    <div
      v-if="gitModalOpen"
      role="dialog"
      aria-modal="true"
      aria-labelledby="git-modal-title"
      class="fixed inset-0 z-50 flex items-end sm:items-center justify-center bg-slate-950/50 backdrop-blur-[2px] p-0 sm:p-6"
      @click.self="gitModalOpen = false"
    >
      <div class="loom-overlay w-full sm:max-w-2xl max-h-[85vh] sm:max-h-[80vh] bg-surface rounded-t-xl sm:rounded-xl border border-subtle overflow-hidden flex flex-col">
        <div class="px-5 py-3.5 border-b border-subtle flex items-center justify-between gap-3 shrink-0">
          <div>
            <h3 id="git-modal-title" class="font-semibold text-lg text-ink">从 Git 仓库拉取执行方案</h3>
            <p class="text-xs text-ink-muted mt-0.5">支持公开或私有仓库的 .loom.plan 与 .json 归档方案</p>
          </div>
          <button type="button" aria-label="关闭 Git 方案弹窗" class="w-7 h-7 rounded-md border border-subtle text-ink-secondary hover:text-ink flex items-center justify-center" @click="gitModalOpen = false">
            <PluginIcon icon="x" class="w-4 h-4" />
          </button>
        </div>
        <div class="p-5 space-y-4 overflow-y-auto loom-scroll flex-1">
          <div class="rounded-lg bg-subtle/50 border border-subtle px-3.5 py-2 text-xs text-ink-secondary flex items-center justify-between gap-3">
            <span class="truncate">匹配源目录: <strong class="text-ink">{{ displayCIDName(scanCid, scanName, '根目录（默认）') }}</strong></span>
            <span v-if="gitPlanCfg.has_token" class="shrink-0 px-2 py-0.5 rounded-full bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 text-xs font-medium">Token 已保存</span>
          </div>
          <div class="rounded-lg border border-subtle bg-subtle/25 p-3.5 space-y-2.5">
            <div class="grid grid-cols-1 sm:grid-cols-12 gap-2">
              <input v-model="gitPlanCfg.repo" placeholder="仓库名，如 zaiwuli/loom-plans" class="sm:col-span-6 h-9 px-3 rounded-lg text-xs border border-subtle bg-surface focus:outline-none focus:border-accent" />
              <input v-model="gitPlanCfg.branch" placeholder="分支 (main)" class="sm:col-span-3 h-9 px-3 rounded-lg text-xs border border-subtle bg-surface focus:outline-none focus:border-accent" />
              <input v-model="gitPlanCfg.plans_dir" placeholder="方案目录 (plans)" class="sm:col-span-3 h-9 px-3 rounded-lg text-xs border border-subtle bg-surface focus:outline-none focus:border-accent" />
            </div>
            <div class="flex flex-col sm:flex-row gap-2">
              <input v-model="gitPlanCfg.token" type="password" :placeholder="gitPlanCfg.has_token ? '已保存加密 Token（留空不变）' : '私有库只读 Token（公开库留空）'" class="flex-1 h-9 px-3 rounded-lg text-xs border border-subtle bg-surface focus:outline-none focus:border-accent" />
              <button type="button" :disabled="gitLoading" class="shrink-0 h-9 px-3.5 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold disabled:opacity-50" @click="saveGitPlanCfg">
                {{ gitLoading ? '刷新中...' : '保存并刷新列表' }}
              </button>
            </div>
          </div>
          <div class="space-y-2 min-h-[180px]">
            <div class="text-xs font-semibold text-ink-secondary">可用方案列表（{{ gitPlanFiles.length }}）</div>
            <div v-if="gitLoading" class="py-10 text-center text-xs text-ink-muted">正在读取方案列表...</div>
            <div v-else-if="!gitPlanFiles.length" class="py-10 text-center text-xs text-ink-muted rounded-lg border border-dashed border-subtle">
              暂无 .loom.plan 或 .json 方案文件
            </div>
            <div v-else class="divide-y divide-[var(--border-subtle)] rounded-lg border border-subtle overflow-hidden">
              <div v-for="f in gitPlanFiles" :key="f.path" class="flex items-center justify-between gap-3 px-3.5 py-2.5 bg-surface hover:bg-subtle/40 transition-colors">
                <span class="text-xs font-mono text-ink truncate">{{ f.name }}</span>
                <button type="button" :disabled="gitPulling" class="shrink-0 h-7 px-3 rounded-md bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold disabled:opacity-50" @click="pullGitPlan(f.path)">
                  {{ gitPulling ? '拉取中...' : '拉取预览' }}
                </button>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- Server-Side Undo History Modal -->
    <div
      v-if="undoModalOpen"
      role="dialog"
      aria-modal="true"
      aria-labelledby="undo-modal-title"
      class="fixed inset-0 z-50 flex items-end sm:items-center justify-center bg-slate-950/50 backdrop-blur-[2px] p-0 sm:p-6"
      @click.self="undoModalOpen = false"
    >
      <div class="loom-overlay w-full sm:max-w-2xl max-h-[85vh] sm:max-h-[78vh] bg-surface rounded-t-xl sm:rounded-xl border border-subtle overflow-hidden flex flex-col">
        <div class="px-5 py-3.5 border-b border-subtle flex items-center justify-between gap-3 shrink-0">
          <div>
            <h3 id="undo-modal-title" class="font-semibold text-lg text-ink">服务端一键撤回历史（近 10 次）</h3>
            <p class="text-xs text-ink-muted mt-0.5">按执行批次记录改名与移动操作，可随时一键恢复至执行前位置</p>
          </div>
          <button type="button" aria-label="关闭撤回历史弹窗" class="w-7 h-7 rounded-md border border-subtle text-ink-secondary hover:text-ink flex items-center justify-center" @click="undoModalOpen = false">
            <PluginIcon icon="x" class="w-4 h-4" />
          </button>
        </div>
        <div class="p-5 overflow-y-auto loom-scroll flex-1 min-h-[220px]">
          <div v-if="!undoRuns.length" class="py-12 text-center text-xs text-ink-muted rounded-lg border border-dashed border-subtle">
            暂无可撤回的执行记录
          </div>
          <div v-else class="divide-y divide-[var(--border-subtle)] rounded-lg border border-subtle overflow-hidden">
            <div v-for="u in undoRuns" :key="u.id" class="flex items-center justify-between gap-4 p-3.5 bg-surface hover:bg-subtle/40 transition-colors">
              <div class="min-w-0 space-y-0.5">
                <div class="text-sm font-medium text-ink truncate">{{ u.summary }}</div>
                <div class="text-xs text-ink-muted font-mono num-tabular">{{ formatTimeShort(u.created_at) }} · 共 {{ u.count }} 项</div>
              </div>
              <button
                v-if="!u.rolled_back"
                type="button"
                :disabled="!!undoBusyId"
                class="shrink-0 h-8 px-3.5 rounded-lg bg-amber-600 hover:bg-amber-700 text-white text-xs font-semibold disabled:opacity-50 transition-colors"
                @click="rollbackUndoRun(u.id)"
              >
                {{ undoBusyId === u.id ? '撤回中...' : '一键撤回' }}
              </button>
              <span v-else class="shrink-0 px-2.5 py-0.5 rounded-full text-xs bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 font-medium">
                已撤回
              </span>
            </div>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
