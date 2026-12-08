<script setup>
import { ref, computed, watch, onMounted, onUnmounted, onActivated } from 'vue'
import { api } from '../api/client'
import { displayCIDName } from '../api/cidNames'
import PluginIcon from './PluginIcon.vue'

const props = defineProps({
  defaultCloudCid: { type: String, default: '' },
  defaultCloudName: { type: String, default: '' },
  defaultLocalRoot: { type: String, default: '/media' }
})
const emit = defineEmits(['open-picker', 'jump-tasks', 'toast'])

const mode = ref('cloud_115') // 'cloud_115' | 'local'
const cloudTargets = ref([]) // [{ cid, name }]
const localTargets = ref([]) // ['/loom/待解压', ...]
const localDraft = ref('')
const quickSources = ref([])
const maxDepth = ref(4)

try {
  const savedCloud = JSON.parse(localStorage.getItem('loom_extract_cloud_targets') || '[]')
  if (Array.isArray(savedCloud)) {
    cloudTargets.value = savedCloud.filter((x) => x && x.cid).map((x) => ({ cid: String(x.cid), name: String(x.name || '') }))
  }
  const savedLocal = JSON.parse(localStorage.getItem('loom_extract_local_targets') || '[]')
  if (Array.isArray(savedLocal)) {
    localTargets.value = savedLocal.filter((x) => typeof x === 'string' && x.trim())
  }
} catch {}

function persistTargets() {
  try {
    localStorage.setItem('loom_extract_cloud_targets', JSON.stringify(cloudTargets.value))
    localStorage.setItem('loom_extract_local_targets', JSON.stringify(localTargets.value))
  } catch {}
}

function addCloudTarget(cid, name = '') {
  const cleanCid = String(cid || '').trim()
  if (!cleanCid) return
  if (cloudTargets.value.some((x) => x.cid === cleanCid)) {
    emit('toast', `目录「${displayCIDName(cleanCid, name)}」已在待扫列表中`)
    return
  }
  cloudTargets.value = [...cloudTargets.value, { cid: cleanCid, name: String(name || '') }]
  persistTargets()
}

function removeCloudTarget(cid) {
  cloudTargets.value = cloudTargets.value.filter((x) => x.cid !== cid)
  persistTargets()
}

function addLocalTarget(rawPath) {
  const p = String(rawPath || '').trim()
  if (!p) return
  if (localTargets.value.includes(p)) {
    emit('toast', `目录「${p}」已在待扫列表中`)
    return
  }
  localTargets.value = [...localTargets.value, p]
  persistTargets()
}

function removeLocalTarget(p) {
  localTargets.value = localTargets.value.filter((x) => x !== p)
  persistTargets()
}

function addLocalFromInput() {
  const p = localDraft.value.trim()
  if (!p) return
  addLocalTarget(p)
  localDraft.value = ''
}

function clearCurrentTargets() {
  if (mode.value === 'local') localTargets.value = []
  else cloudTargets.value = []
  persistTargets()
}

const modeSources = computed(() => {
  const wantKind = mode.value === 'local' ? 'local_dir' : 'cloud_115'
  return quickSources.value.filter((s) => s.enabled !== false && s.kind === wantKind && s.target)
})

function isQuickSourceActive(src) {
  if (src.kind === 'local_dir') return localTargets.value.includes(src.target)
  return cloudTargets.value.some((x) => x.cid === src.target)
}

function toggleQuickSource(src) {
  if (src.kind === 'local_dir') {
    mode.value = 'local'
    if (localTargets.value.includes(src.target)) removeLocalTarget(src.target)
    else addLocalTarget(src.target)
  } else {
    mode.value = 'cloud_115'
    if (cloudTargets.value.some((x) => x.cid === src.target)) removeCloudTarget(src.target)
    else addCloudTarget(src.target, src.name || '')
  }
}

async function loadQuickSources() {
  try {
    const res = await api('/api/v1/settings/sources')
    quickSources.value = Array.isArray(res.items) ? res.items : []
  } catch {}
}
onMounted(loadQuickSources)
onActivated(loadQuickSources)

const scanning = ref(false)
const submitting = ref(false)
const busyItemIds = ref(new Set())
const submittedIds = ref(new Set())
const items = ref([])
const selectedIds = ref(new Set())
const query = ref('')
const routeFilter = ref('all')
const truncated = ref(false)
const customPassword = ref('')

// ZIP Peek modal state
const peekOpen = ref(false)
const peekLoading = ref(false)
const peekSubmitting = ref(false)
const peekErr = ref('')
const peekItem = ref(null)
const peekData = ref(null)
const peekQuery = ref('')
const peekPassword = ref('')

let scanReqSeq = 0
let peekReqSeq = 0
let prevBodyOverflow = ''

watch(
  () => props.defaultLocalRoot,
  (v) => {
    if (v && !localDraft.value) {
      localDraft.value = ''
    }
  }
)

function onPeekKeydown(e) {
  if (e.key === 'Escape' && peekOpen.value) {
    e.stopImmediatePropagation()
    peekOpen.value = false
  }
}

watch(peekOpen, (v) => {
  if (v) {
    prevBodyOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    window.addEventListener('keydown', onPeekKeydown, true)
  } else {
    document.body.style.overflow = prevBodyOverflow
    window.removeEventListener('keydown', onPeekKeydown, true)
  }
})

onUnmounted(() => {
  if (peekOpen.value) document.body.style.overflow = prevBodyOverflow
  window.removeEventListener('keydown', onPeekKeydown, true)
})

const ROUTE_META = {
  cloud_115: { label: '115 云解压', cls: 'bg-sky-500/10 text-sky-700 dark:text-sky-300' },
  zip_range_peek: { label: 'ZIP 远程预检', cls: 'bg-accent/10 text-accent' },
  local_7zz: { label: '本地 7zz', cls: 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300' },
  skip_missing_volume: { label: '分卷缺失', cls: 'bg-red-500/10 text-red-700 dark:text-red-300' }
}

const routeCounts = computed(() => {
  const c = { all: items.value.length, cloud_115: 0, zip_range_peek: 0, local_7zz: 0, skip_missing_volume: 0 }
  for (const it of items.value) {
    if (c[it.route] !== undefined) c[it.route]++
  }
  return c
})

const filteredItems = computed(() => {
  const q = query.value.trim().toLowerCase()
  return items.value.filter((it) => {
    if (routeFilter.value !== 'all' && it.route !== routeFilter.value) return false
    if (q && !(it.rel_path || it.name || '').toLowerCase().includes(q)) return false
    return true
  })
})

const selectableItems = computed(() => filteredItems.value.filter((it) => it.route !== 'skip_missing_volume'))
const selectedVisibleItems = computed(() => selectableItems.value.filter((it) => selectedIds.value.has(it.id)))
const selectedVisibleCount = computed(() => selectedVisibleItems.value.length)

const filteredPeekEntries = computed(() => {
  const list = peekData.value?.entries || []
  const q = peekQuery.value.trim().toLowerCase()
  if (!q) return list
  return list.filter((e) => (e.name || '').toLowerCase().includes(q))
})

function peekEntryIcon(e) {
  if (e.is_dir) return 'folder'
  if (e.encrypted) return 'fileLock'
  const lower = String(e.name || '').toLowerCase()
  if (/\.(mp4|mkv|avi|mov|wmv|ts|m2ts|webm|flv)$/.test(lower)) return 'film'
  if (/\.(jpg|jpeg|png|webp|gif|bmp)$/.test(lower)) return 'image'
  return 'file'
}

function peekEntryIconColor(e) {
  if (e.is_dir) return 'text-amber-600 dark:text-amber-400'
  if (e.encrypted) return 'text-amber-600 dark:text-amber-400'
  return 'text-ink-muted'
}

function fmtSize(bytes) {
  const n = Number(bytes || 0)
  if (n <= 0) return '0 B'
  if (n >= 1024 ** 3) return (n / 1024 ** 3).toFixed(2) + ' GB'
  if (n >= 1024 ** 2) return (n / 1024 ** 2).toFixed(1) + ' MB'
  if (n >= 1024) return (n / 1024).toFixed(1) + ' KB'
  return n + ' B'
}

function switchMode(next) {
  if (mode.value === next) return
  scanReqSeq++
  mode.value = next
  scanning.value = false
  items.value = []
  selectedIds.value = new Set()
  routeFilter.value = 'all'
  truncated.value = false
  customPassword.value = ''
}

function pickFolder() {
  const lastCloud = cloudTargets.value[cloudTargets.value.length - 1]?.cid || props.defaultCloudCid || '0'
  const lastLocal = localDraft.value.trim() || localTargets.value[localTargets.value.length - 1] || props.defaultLocalRoot || '/media'
  emit('open-picker', {
    mode: mode.value === 'local' ? 'local' : 'cloud_115',
    allowSwitch: true,
    initialCid: lastCloud,
    initialPath: lastLocal,
    onSelect: (f) => {
      const nextMode = f.mode === 'local' ? 'local' : 'cloud_115'
      if (mode.value !== nextMode) switchMode(nextMode)
      if (nextMode === 'local') {
        addLocalTarget(f.path)
      } else {
        addCloudTarget(f.cid, f.name)
      }
    }
  })
}

async function scanArchives() {
  const seq = ++scanReqSeq
  const reqMode = mode.value
  scanning.value = true
  selectedIds.value = new Set()
  submittedIds.value = new Set()
  try {
    let scanList = []
    if (reqMode === 'local') {
      if (localDraft.value.trim()) {
        addLocalTarget(localDraft.value.trim())
        localDraft.value = ''
      }
      if (localTargets.value.length) {
        scanList = localTargets.value.map((p) => ({ target: p, label: p }))
      } else {
        const defLocal = (props.defaultLocalRoot || '/media').trim()
        scanList = [{ target: defLocal, label: defLocal }]
      }
    } else {
      if (cloudTargets.value.length) {
        scanList = cloudTargets.value.map((x) => ({
          target: x.cid,
          label: displayCIDName(x.cid, x.name, x.cid)
        }))
      } else {
        const defCid = (props.defaultCloudCid || '').trim()
        scanList = [{ target: defCid, label: displayCIDName(defCid, props.defaultCloudName, '默认目录') }]
      }
    }

    const merged = []
    const seen = new Set()
    let anyTruncated = false
    const errs = []
    const multi = scanList.length > 1

    for (const entry of scanList) {
      if (seq !== scanReqSeq) return
      try {
        const res = await api('/api/v1/extract/scan', {
          method: 'POST',
          body: { mode: reqMode, target: entry.target, max_depth: Number(maxDepth.value) || 4 },
          timeoutMs: 60000
        })
        if (seq !== scanReqSeq) return
        if (res.truncated) anyTruncated = true
        for (const it of res.items || []) {
          const dedupKey = it.pickcode || it.local_path || it.id
          if (seen.has(dedupKey)) continue
          seen.add(dedupKey)
          merged.push(multi ? { ...it, source_label: entry.label } : it)
        }
      } catch (e) {
        const emsg = e.message || String(e)
        errs.push(`${entry.label}: ${emsg}`)
        if (/429|cooldown|circuit|限流|冷却|风控/i.test(emsg)) break
      }
    }

    if (seq !== scanReqSeq) return
    items.value = merged
    truncated.value = anyTruncated
    const autoSel = new Set()
    for (const it of items.value) {
      if (it.route !== 'skip_missing_volume') autoSel.add(it.id)
    }
    selectedIds.value = autoSel
    if (errs.length && !merged.length) {
      emit('toast', errs[0])
    } else if (errs.length) {
      emit('toast', `已扫描 ${scanList.length} 个目录，发现 ${merged.length} 组压缩包（${errs.length} 个目录报错）`)
    } else {
      const dirHint = multi ? `${scanList.length} 个目录共` : '共'
      emit('toast', merged.length ? `${dirHint}发现 ${merged.length} 组压缩包` : '未扫描到压缩包')
    }
  } catch (e) {
    if (seq === scanReqSeq) emit('toast', e.message)
  } finally {
    if (seq === scanReqSeq) scanning.value = false
  }
}

function toggleSelect(id) {
  const next = new Set(selectedIds.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  selectedIds.value = next
}

function toggleSelectAll() {
  const next = new Set(selectedIds.value)
  if (selectedVisibleCount.value >= selectableItems.value.length && selectableItems.value.length > 0) {
    for (const it of selectableItems.value) next.delete(it.id)
  } else {
    for (const it of selectableItems.value) next.add(it.id)
  }
  selectedIds.value = next
}

async function openZipPeek(it) {
  const seq = ++peekReqSeq
  peekItem.value = it
  peekData.value = null
  peekErr.value = ''
  peekQuery.value = ''
  peekPassword.value = customPassword.value
  peekOpen.value = true
  peekLoading.value = true
  try {
    const body =
      it.mode === 'local'
        ? { mode: 'local', local_path: it.local_path, file_name: it.name }
        : { mode: 'cloud_115', pickcode: it.pickcode, file_name: it.name }
    const res = await api('/api/v1/extract/peek', { method: 'POST', body, timeoutMs: 30000 })
    if (seq !== peekReqSeq) return
    peekData.value = res
    if (res.recommended_route) {
      it.route = res.recommended_route
      it.route_reason = res.reason || it.route_reason
    }
  } catch (e) {
    if (seq === peekReqSeq) peekErr.value = e.message || String(e)
  } finally {
    if (seq === peekReqSeq) peekLoading.value = false
  }
}

async function submitSingle(it, forceRoute = '', explicitPwd = '') {
  const pwd = (explicitPwd || customPassword.value || '').trim()
  let route = forceRoute || it.route
  if (it.mode === 'local') {
    await api('/api/v1/extract/local-path', {
      method: 'POST',
      body: { local_path: it.local_path, password: pwd },
      timeoutMs: 30000
    })
    return
  }
  if (!forceRoute && route === 'zip_range_peek' && it.can_peek_zip) {
    try {
      const peek = await api('/api/v1/extract/peek', {
        method: 'POST',
        body: { mode: 'cloud_115', pickcode: it.pickcode, file_name: it.name },
        timeoutMs: 25000
      })
      if (peek?.recommended_route) {
        route = peek.recommended_route
        it.route = route
        it.route_reason = peek.reason || it.route_reason
      }
    } catch {
      route = 'cloud_115'
    }
  }
  if (route === 'local_7zz') {
    await api('/api/v1/extract/local', {
      method: 'POST',
      body: { pickcode: it.pickcode, file_name: it.name, password: pwd },
      timeoutMs: 30000
    })
    return
  }
  await api('/api/v1/extract/cloud', {
    method: 'POST',
    body: {
      pickcode: it.pickcode,
      fid: it.fid || '',
      source_cid: it.cid || '',
      file_name: it.name,
      password: pwd
    },
    timeoutMs: 45000
  })
}

async function handleRowExtract(it) {
  if (busyItemIds.value.has(it.id) || submitting.value) return
  const nextBusy = new Set(busyItemIds.value)
  nextBusy.add(it.id)
  busyItemIds.value = nextBusy
  try {
    await submitSingle(it)
    const nextSel = new Set(selectedIds.value)
    nextSel.delete(it.id)
    selectedIds.value = nextSel
    const nextSub = new Set(submittedIds.value)
    nextSub.add(it.id)
    submittedIds.value = nextSub
    emit('toast', `已提交解压任务: ${it.name}（可在「任务中心」查看进度）`)
  } catch (e) {
    emit('toast', e.message)
  } finally {
    const doneBusy = new Set(busyItemIds.value)
    doneBusy.delete(it.id)
    busyItemIds.value = doneBusy
  }
}

async function submitSelected() {
  const chosen = selectedVisibleItems.value
  if (!chosen.length) {
    emit('toast', '请先勾选至少一个可解压的压缩包')
    return
  }
  submitting.value = true
  let okCount = 0
  let failCount = 0
  let lastErr = ''
  const nextSel = new Set(selectedIds.value)
  const nextSub = new Set(submittedIds.value)
  for (const it of chosen) {
    try {
      await submitSingle(it)
      nextSel.delete(it.id)
      nextSub.add(it.id)
      okCount++
    } catch (e) {
      failCount++
      lastErr = e.message || String(e)
      if (/429|cooldown|circuit|限流|冷却|风控/i.test(lastErr)) break
    }
  }
  submittedIds.value = nextSub
  selectedIds.value = nextSel
  submitting.value = false
  if (failCount === 0) {
    emit('toast', `已批量提交 ${okCount} 个解压任务，可在任务中心查看进度`)
    emit('jump-tasks')
  } else {
    emit('toast', `提交完成: 成功 ${okCount} 个，失败 ${failCount} 个（${lastErr}）`)
  }
}

async function triggerFromPeek(route) {
  if (!peekItem.value || peekSubmitting.value) return
  peekSubmitting.value = true
  try {
    await submitSingle(peekItem.value, route, peekPassword.value)
    const nextSel = new Set(selectedIds.value)
    nextSel.delete(peekItem.value.id)
    selectedIds.value = nextSel
    const name = peekItem.value.name
    peekOpen.value = false
    emit('toast', `已提交解压任务: ${name}`)
    emit('jump-tasks')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    peekSubmitting.value = false
  }
}
</script>

<template>
  <div class="space-y-4">
    <!-- Compact Control Bar -->
    <section class="loom-panel rounded-xl p-4 space-y-3">
      <div class="flex flex-col lg:flex-row lg:items-center gap-2.5">
        <div class="inline-flex rounded-lg bg-subtle p-0.5 border border-subtle shrink-0 self-start">
          <button
            type="button"
            class="h-8 px-3 rounded-md text-xs font-medium whitespace-nowrap transition-colors"
            :class="mode === 'cloud_115' ? 'bg-surface text-accent font-semibold shadow-sm' : 'text-ink-secondary hover:text-ink'"
            @click="switchMode('cloud_115')"
          >
            115 云端目录
          </button>
          <button
            type="button"
            class="h-8 px-3 rounded-md text-xs font-medium whitespace-nowrap transition-colors"
            :class="mode === 'local' ? 'bg-surface text-accent font-semibold shadow-sm' : 'text-ink-secondary hover:text-ink'"
            @click="switchMode('local')"
          >
            NAS 本地挂载
          </button>
        </div>

        <div class="flex-1 flex items-center gap-2 min-w-0">
          <template v-if="mode === 'cloud_115'">
            <button
              type="button"
              class="flex-1 min-w-0 h-9 px-3 rounded-lg text-sm text-left bg-subtle/60 border border-subtle hover:border-strong flex items-center justify-between gap-2 transition-colors"
              @click="pickFolder"
            >
              <span class="flex items-center gap-2 min-w-0">
                <PluginIcon icon="folder" class="w-4 h-4 text-amber-600 dark:text-amber-400 shrink-0" />
                <span class="truncate" :class="cloudTargets.length ? 'text-ink font-medium' : 'text-ink-muted'">
                  {{ cloudTargets.length ? `已添加 ${cloudTargets.length} 个 115 目录，点此继续添加` : `默认：${displayCIDName(defaultCloudCid, defaultCloudName, '离线/云根目录')}（可点此添加多个）` }}
                </span>
              </span>
              <span class="text-xs text-accent font-semibold shrink-0">+ 添加目录</span>
            </button>
          </template>
          <template v-else>
            <input
              v-model="localDraft"
              :placeholder="localTargets.length ? '输入另一个 NAS 路径按回车添加...' : `输入 NAS 路径（默认 ${defaultLocalRoot || '/media'}）按回车添加`"
              class="flex-1 min-w-0 h-9 px-3 rounded-lg font-mono text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:border-accent focus:outline-none transition-colors"
              @keyup.enter="addLocalFromInput"
            />
            <button
              v-if="localDraft.trim()"
              type="button"
              class="shrink-0 h-9 px-3 rounded-lg border border-accent/35 bg-accent/10 text-accent text-xs font-semibold whitespace-nowrap transition-colors"
              @click="addLocalFromInput"
            >
              + 添加
            </button>
            <button
              type="button"
              class="shrink-0 h-9 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink-secondary hover:text-ink whitespace-nowrap transition-colors"
              @click="pickFolder"
            >
              + 浏览添加
            </button>
          </template>
        </div>

        <div class="flex items-center gap-2 flex-wrap sm:flex-nowrap">
          <select
            v-model.number="maxDepth"
            aria-label="扫描递归深度"
            class="h-9 px-2.5 rounded-lg text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:border-accent focus:outline-none shrink-0"
          >
            <option :value="2">深度 2 层</option>
            <option :value="4">深度 4 层</option>
            <option :value="6">深度 6 层</option>
          </select>

          <input
            v-model="customPassword"
            type="password"
            placeholder="附加密码（选填）"
            class="flex-1 sm:w-44 h-9 px-3 rounded-lg text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:border-accent focus:outline-none transition-colors"
          />

          <button
            type="button"
            :disabled="scanning"
            class="shrink-0 h-9 px-4 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold whitespace-nowrap transition-colors disabled:opacity-50"
            @click="scanArchives"
          >
            {{ scanning ? '扫描中...' : '扫描压缩包' }}
          </button>
        </div>
      </div>

      <!-- Selected Multi-Folder Chips -->
      <div
        v-if="(mode === 'cloud_115' && cloudTargets.length) || (mode === 'local' && localTargets.length)"
        class="flex items-center gap-2 flex-wrap text-xs"
      >
        <span class="text-ink-muted shrink-0">待扫目录：</span>
        <template v-if="mode === 'cloud_115'">
          <span
            v-for="t in cloudTargets"
            :key="t.cid"
            :title="`CID: ${t.cid}`"
            class="inline-flex items-center gap-1.5 h-7 pl-2.5 pr-1.5 rounded-lg bg-accent/10 border border-accent/25 text-accent font-medium"
          >
            <span class="truncate max-w-[200px]">{{ displayCIDName(t.cid, t.name) }}</span>
            <button
              type="button"
              class="w-4 h-4 rounded hover:bg-accent/20 flex items-center justify-center"
              aria-label="移除目录"
              @click="removeCloudTarget(t.cid)"
            >×</button>
          </span>
        </template>
        <template v-else>
          <span
            v-for="p in localTargets"
            :key="p"
            class="inline-flex items-center gap-1.5 h-7 pl-2.5 pr-1.5 rounded-lg bg-accent/10 border border-accent/25 text-accent font-mono"
          >
            <span class="truncate max-w-[240px]">{{ p }}</span>
            <button
              type="button"
              class="w-4 h-4 rounded hover:bg-accent/20 flex items-center justify-center"
              aria-label="移除目录"
              @click="removeLocalTarget(p)"
            >×</button>
          </span>
        </template>
        <button
          type="button"
          class="text-xs text-ink-muted hover:text-rose-500 ml-1 transition-colors"
          @click="clearCurrentTargets"
        >
          清空
        </button>
      </div>

      <!-- Quick Configured Source Chips -->
      <div v-if="modeSources.length" class="flex items-center gap-1.5 flex-wrap text-xs">
        <span class="text-ink-muted shrink-0">常用目录快捷勾选：</span>
        <button
          v-for="s in modeSources"
          :key="s.id || s.target"
          type="button"
          class="h-7 px-2.5 rounded-lg border transition-colors"
          :class="isQuickSourceActive(s) ? 'border-accent bg-accent text-accent-fg font-semibold' : 'border-subtle bg-subtle/50 text-ink-secondary hover:border-accent hover:text-accent'"
          @click="toggleQuickSource(s)"
        >
          {{ isQuickSourceActive(s) ? '✓ ' : '+ ' }}{{ s.name || (s.kind === 'cloud_115' ? displayCIDName(s.target, '', s.target) : s.target) }}
        </button>
      </div>

      <!-- Filter & Batch Bar -->
      <div v-if="items.length" class="pt-3 border-t border-subtle flex flex-wrap items-center justify-between gap-2.5">
        <div class="flex flex-wrap items-center gap-1.5">
          <button
            v-for="tabItem in [
              { k: 'all', l: '全部', n: routeCounts.all },
              { k: 'cloud_115', l: '115 云解压', n: routeCounts.cloud_115 },
              { k: 'zip_range_peek', l: 'ZIP 远程预检', n: routeCounts.zip_range_peek },
              { k: 'local_7zz', l: '本地 7zz', n: routeCounts.local_7zz },
              { k: 'skip_missing_volume', l: '分卷缺失', n: routeCounts.skip_missing_volume }
            ]"
            :key="tabItem.k"
            type="button"
            class="h-7 px-2.5 rounded-md text-xs font-medium border whitespace-nowrap transition-colors"
            :class="routeFilter === tabItem.k ? 'border-accent bg-accent/10 text-accent font-semibold' : 'border-subtle bg-surface text-ink-secondary hover:border-strong'"
            @click="routeFilter = tabItem.k"
          >
            {{ tabItem.l }} <span class="font-mono num-tabular ml-0.5">{{ tabItem.n }}</span>
          </button>
        </div>
        <div class="flex items-center gap-2 flex-wrap">
          <div class="relative">
            <PluginIcon icon="search" class="w-3.5 h-3.5 text-ink-muted absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" />
            <input
              v-model="query"
              placeholder="筛选文件名..."
              class="w-40 h-8 pl-8 pr-2.5 rounded-lg text-xs border border-subtle bg-subtle/50 focus:bg-surface focus:border-accent focus:outline-none"
            />
          </div>
          <button
            type="button"
            class="h-8 px-2.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink-secondary whitespace-nowrap transition-colors"
            @click="toggleSelectAll"
          >
            {{ selectedVisibleCount >= selectableItems.length && selectableItems.length > 0 ? '取消全选' : '全选当前' }}
          </button>
          <button
            type="button"
            :disabled="submitting || selectedVisibleCount === 0"
            class="h-8 px-3 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold whitespace-nowrap transition-colors disabled:opacity-45"
            @click="submitSelected"
          >
            {{ submitting ? '提交中...' : `批量提交 (${selectedVisibleCount})` }}
          </button>
        </div>
      </div>
    </section>

    <!-- Archive Results List -->
    <section class="loom-panel rounded-xl overflow-hidden">
      <div v-if="scanning" class="divide-y divide-[var(--border-subtle)]">
        <div v-for="i in 5" :key="i" class="px-4 py-3.5 flex items-center gap-3 animate-pulse">
          <div class="w-4 h-4 rounded bg-subtle shrink-0" />
          <div class="flex-1 space-y-2">
            <div class="h-3.5 bg-subtle rounded w-1/3" />
            <div class="h-3 bg-subtle rounded w-1/2" />
          </div>
        </div>
      </div>

      <div v-else-if="!items.length" class="py-16 text-center space-y-2.5 px-4">
        <div class="w-10 h-10 mx-auto rounded-lg bg-subtle border border-subtle flex items-center justify-center text-ink-muted">
          <PluginIcon icon="box" class="w-5 h-5" />
        </div>
        <div class="text-sm font-semibold text-ink">尚未扫描压缩包</div>
        <p class="text-xs text-ink-muted max-w-md mx-auto">
          选择 115 云端目录或 NAS 本地挂载目录后点击「扫描压缩包」，系统会自动归组分卷并标注最佳解压路由。
        </p>
      </div>

      <div v-else class="divide-y divide-[var(--border-subtle)]">
        <div v-if="truncated" class="px-4 py-2 bg-amber-500/10 text-amber-700 dark:text-amber-300 text-xs">
          结果数量较多，已截断展示前 {{ items.length }} 组压缩包，建议缩小扫描子目录范围。
        </div>
        <div v-if="!filteredItems.length" class="py-12 text-center text-xs text-ink-muted">
          当前筛选条件下没有匹配的压缩包。
        </div>
        <div
          v-for="it in filteredItems"
          :key="it.id"
          class="px-4 py-3 flex flex-col sm:flex-row sm:items-center justify-between gap-3 hover:bg-subtle/40 transition-colors"
        >
          <div class="flex items-start gap-3 min-w-0 flex-1">
            <input
              type="checkbox"
              :disabled="it.route === 'skip_missing_volume'"
              :checked="selectedIds.has(it.id)"
              class="mt-1 w-4 h-4 rounded shrink-0 disabled:opacity-35"
              @change="toggleSelect(it.id)"
            />
            <div class="min-w-0 flex-1 space-y-1">
              <div class="flex items-center gap-2 flex-wrap">
                <span class="text-sm font-medium text-ink break-all">{{ it.name }}</span>
                <span
                  v-if="it.volume_count > 1"
                  class="px-2 py-0.5 rounded-md text-xs font-medium bg-amber-500/10 text-amber-700 dark:text-amber-300 whitespace-nowrap"
                >
                  {{ it.volume_count }} 卷
                </span>
                <span
                  class="px-2 py-0.5 rounded-full text-xs font-medium whitespace-nowrap"
                  :class="ROUTE_META[it.route]?.cls || 'bg-subtle text-ink-secondary'"
                >
                  {{ ROUTE_META[it.route]?.label || it.route }}
                </span>
              </div>
              <div class="text-xs text-ink-muted flex items-center gap-3 flex-wrap">
                <span v-if="it.source_label" class="px-1.5 py-0.5 rounded bg-subtle border border-subtle text-ink-secondary shrink-0">{{ it.source_label }}</span>
                <span class="font-mono truncate max-w-full sm:max-w-[380px]" :title="it.rel_path">{{ it.rel_path }}</span>
                <span class="font-mono num-tabular shrink-0">{{ fmtSize(it.size) }}</span>
              </div>
              <div
                class="text-xs"
                :class="it.route === 'skip_missing_volume' ? 'text-red-600 dark:text-red-400' : 'text-ink-secondary'"
              >
                {{ it.route_reason }}
              </div>
            </div>
          </div>

          <div class="flex items-center gap-2 shrink-0 pl-7 sm:pl-0">
            <button
              v-if="it.can_peek_zip"
              type="button"
              class="h-8 px-3 rounded-lg border border-accent/30 bg-accent/10 text-accent hover:bg-accent hover:text-accent-fg text-xs font-medium whitespace-nowrap transition-colors"
              @click="openZipPeek(it)"
            >
              ZIP 预检
            </button>
            <button
              v-if="it.route !== 'skip_missing_volume'"
              type="button"
              :disabled="busyItemIds.has(it.id) || submitting || submittedIds.has(it.id)"
              class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink whitespace-nowrap transition-colors disabled:opacity-45"
              @click="handleRowExtract(it)"
            >
              {{ busyItemIds.has(it.id) ? '提交中...' : submittedIds.has(it.id) ? '已提交' : '立即解压' }}
            </button>
          </div>
        </div>
      </div>
    </section>

    <!-- ZIP Remote/Local Peek Modal -->
    <div
      v-if="peekOpen"
      role="dialog"
      aria-modal="true"
      aria-labelledby="zip-peek-title"
      class="fixed inset-0 z-50 flex items-end sm:items-center justify-center bg-slate-950/50 backdrop-blur-[2px] p-0 sm:p-6 overscroll-contain"
      @click.self="peekOpen = false"
    >
      <div class="loom-overlay w-full sm:max-w-3xl h-[85dvh] sm:h-[72vh] sm:max-h-[720px] sm:min-h-[440px] bg-surface rounded-t-xl sm:rounded-xl border border-subtle overflow-hidden flex flex-col">
        <div class="px-5 py-3.5 border-b border-subtle flex items-center justify-between gap-3 shrink-0 bg-surface">
          <div class="min-w-0">
            <h3 id="zip-peek-title" class="font-semibold text-lg text-ink truncate">ZIP 内部结构零流量预检</h3>
            <p class="text-xs font-mono text-ink-muted truncate mt-0.5">{{ peekItem?.name }}</p>
          </div>
          <button
            type="button"
            aria-label="关闭预检弹窗"
            class="w-8 h-8 rounded-lg border border-subtle bg-surface hover:border-strong text-ink-secondary hover:text-ink flex items-center justify-center shrink-0 transition-colors"
            @click="peekOpen = false"
          >
            <PluginIcon icon="x" class="w-4 h-4" />
          </button>
        </div>

        <div v-if="peekLoading" class="flex-1 p-5 space-y-2.5">
          <div class="text-xs text-ink-muted mb-3">正在通过 HTTP Range 零流量读取 ZIP 中央目录...</div>
          <div v-for="i in 6" :key="i" class="h-9 rounded-lg bg-subtle animate-pulse" />
        </div>

        <div v-else-if="peekErr" class="flex-1 flex flex-col items-center justify-center gap-3 p-6 text-center">
          <p class="text-sm text-red-600 dark:text-red-400">{{ peekErr }}</p>
          <button
            type="button"
            class="h-8 px-3.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold"
            @click="openZipPeek(peekItem)"
          >
            重试预检
          </button>
        </div>

        <template v-else-if="peekData">
          <div class="px-5 py-2.5 bg-subtle/40 border-b border-subtle flex flex-wrap items-center justify-between gap-2 shrink-0">
            <div class="flex flex-wrap items-center gap-1.5 text-xs">
              <span class="px-2.5 py-0.5 rounded-md bg-surface border border-subtle font-mono num-tabular text-ink">
                共 {{ peekData.total_entries }} 项
              </span>
              <span
                class="px-2.5 py-0.5 rounded-full font-medium"
                :class="peekData.has_encrypted ? 'bg-amber-500/10 text-amber-700 dark:text-amber-300' : 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'"
              >
                {{ peekData.has_encrypted ? `含加密文件 (${peekData.encrypted_count})` : '无密码加密' }}
              </span>
              <span
                v-if="peekData.has_non_utf8"
                class="px-2.5 py-0.5 rounded-full bg-red-500/10 text-red-700 dark:text-red-300 font-medium"
              >
                非 UTF-8 编码（建议本地 7zz 防乱码）
              </span>
            </div>
            <div class="relative">
              <PluginIcon icon="search" class="w-3.5 h-3.5 text-ink-muted absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" />
              <input
                v-model="peekQuery"
                placeholder="搜索包内文件..."
                class="w-44 h-8 pl-8 pr-7 rounded-lg text-xs border border-subtle bg-surface focus:border-accent focus:outline-none"
              />
              <button
                v-if="peekQuery"
                type="button"
                aria-label="清空包内搜索词"
                class="absolute right-1.5 top-1/2 -translate-y-1/2 text-ink-muted hover:text-ink"
                @click="peekQuery = ''"
              >
                <PluginIcon icon="x" class="w-3.5 h-3.5" />
              </button>
            </div>
          </div>

          <div
            v-if="peekData.has_encrypted"
            class="px-5 py-2.5 bg-amber-500/10 border-b border-subtle flex items-center gap-2.5 shrink-0"
          >
            <PluginIcon icon="key" class="w-4 h-4 text-amber-700 dark:text-amber-300 shrink-0" />
            <label for="zip-peek-pwd" class="text-xs font-medium text-amber-800 dark:text-amber-200 shrink-0">解压密码</label>
            <input
              id="zip-peek-pwd"
              v-model="peekPassword"
              type="password"
              placeholder="留空则自动尝试密码本，也可在此直接输入"
              class="flex-1 h-8 px-3 rounded-lg text-xs border border-subtle bg-surface focus:border-accent focus:outline-none"
            />
          </div>

          <div class="flex-1 overflow-y-auto loom-scroll divide-y divide-[var(--border-subtle)] px-5">
            <div v-if="peekData.truncated" class="my-2 px-3 py-1.5 rounded-lg bg-amber-500/10 text-amber-700 dark:text-amber-300 text-xs">
              条目过多，仅展示前 {{ peekData.entries.length }} 项。
            </div>
            <div v-if="!filteredPeekEntries.length" class="py-12 text-center text-xs text-ink-muted">
              没有匹配的文件条目，可清空搜索词查看全部。
            </div>
            <div
              v-for="(e, idx) in filteredPeekEntries"
              :key="`${e.name}_${idx}`"
              class="flex items-center justify-between gap-3 py-2 text-xs"
            >
              <div class="min-w-0 flex items-center gap-2">
                <PluginIcon :icon="peekEntryIcon(e)" class="w-4 h-4 shrink-0" :class="peekEntryIconColor(e)" />
                <span class="font-mono text-ink truncate" :title="e.name">{{ e.name }}</span>
              </div>
              <span class="shrink-0 font-mono num-tabular text-ink-muted">
                {{ e.is_dir ? '-' : fmtSize(e.uncompressed_size) }}
              </span>
            </div>
          </div>

          <div class="px-5 pt-3 pb-[calc(0.75rem+env(safe-area-inset-bottom))] sm:pb-3 border-t border-subtle bg-subtle/35 flex flex-wrap items-center justify-between gap-2.5 shrink-0">
            <span class="text-xs text-ink-secondary">{{ peekData.reason }}</span>
            <div class="flex items-center gap-2 shrink-0">
              <button
                v-if="peekItem?.mode === 'cloud_115'"
                type="button"
                :disabled="peekSubmitting"
                class="h-8 px-3.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink whitespace-nowrap transition-colors disabled:opacity-45"
                @click="triggerFromPeek('cloud_115')"
              >
                {{ peekSubmitting ? '提交中...' : '115 云解压' }}
              </button>
              <button
                type="button"
                :disabled="peekSubmitting"
                class="h-8 px-3.5 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold whitespace-nowrap transition-colors disabled:opacity-45"
                @click="triggerFromPeek('local_7zz')"
              >
                {{ peekSubmitting ? '提交中...' : '本地 7zz 解压' }}
              </button>
            </div>
          </div>
        </template>
      </div>
    </div>
  </div>
</template>
