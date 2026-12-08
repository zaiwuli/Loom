<script setup>
import { ref, computed, watch, onUnmounted } from 'vue'
import { api } from '../api/client'
import { displayCIDName } from '../api/cidNames'

const props = defineProps({
  defaultCloudCid: { type: String, default: '' },
  defaultCloudName: { type: String, default: '' },
  defaultLocalRoot: { type: String, default: '/media' }
})
const emit = defineEmits(['open-picker', 'jump-tasks', 'toast'])

const mode = ref('cloud_115') // 'cloud_115' | 'local'
const cloudTarget = ref(props.defaultCloudCid || '')
const cloudTargetName = ref(props.defaultCloudName || '')
const localTarget = ref(props.defaultLocalRoot || '/media')
const maxDepth = ref(4)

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

// ZIP Peek large modal state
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

watch(() => props.defaultCloudCid, (v) => {
  if (v && !cloudTarget.value) {
    cloudTarget.value = v
    cloudTargetName.value = props.defaultCloudName || ''
  }
})
watch(() => props.defaultLocalRoot, (v) => {
  if (v && (localTarget.value === '/media' || !localTarget.value)) {
    localTarget.value = v
  }
})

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
  cloud_115: { label: '115 云解压', cls: 'bg-blue-500/10 text-blue-600 dark:text-blue-400 ring-blue-500/20' },
  zip_range_peek: { label: 'ZIP 远程预检', cls: 'bg-violet-500/10 text-violet-600 dark:text-violet-300 ring-violet-500/20' },
  local_7zz: { label: '本地 7zz', cls: 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 ring-emerald-500/20' },
  skip_missing_volume: { label: '分卷缺失', cls: 'bg-rose-500/10 text-rose-600 dark:text-rose-400 ring-rose-500/20' }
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
  emit('open-picker', {
    mode: mode.value === 'local' ? 'local' : 'cloud_115',
    allowSwitch: true,
    initialCid: cloudTarget.value || props.defaultCloudCid || '0',
    initialPath: localTarget.value || props.defaultLocalRoot || '/media',
    onSelect: (f) => {
      if (f.mode === 'local') {
        mode.value = 'local'
        localTarget.value = f.path
      } else {
        mode.value = 'cloud_115'
        cloudTarget.value = f.cid
        cloudTargetName.value = f.name
      }
    }
  })
}

async function scanArchives() {
  const seq = ++scanReqSeq
  const reqMode = mode.value
  scanning.value = true
  selectedIds.value = new Set()
  try {
    const target = reqMode === 'local' ? localTarget.value.trim() : cloudTarget.value.trim()
    const res = await api('/api/v1/extract/scan', {
      method: 'POST',
      body: { mode: reqMode, target, max_depth: Number(maxDepth.value) || 4 },
      timeoutMs: 60000
    })
    if (seq !== scanReqSeq) return
    items.value = res.items || []
    truncated.value = !!res.truncated
    const autoSel = new Set()
    for (const it of items.value) {
      if (it.route !== 'skip_missing_volume') autoSel.add(it.id)
    }
    selectedIds.value = autoSel
    emit('toast', items.value.length ? `共发现 ${items.value.length} 组压缩包` : '未扫描到压缩包')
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
    const body = it.mode === 'local'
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
  // Auto-peek zip_range_peek before deciding cloud vs local 7zz so non-UTF8 / large password book ZIPs aren't blindly forced to cloud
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
    emit('toast', `已提交解压任务：${it.name}（可在「任务中心」查看实时进度）`)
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
  for (const it of chosen) {
    try {
      await submitSingle(it)
      nextSel.delete(it.id)
      okCount++
    } catch (e) {
      failCount++
      lastErr = e.message || String(e)
    }
  }
  selectedIds.value = nextSel
  submitting.value = false
  if (failCount === 0) {
    emit('toast', `已批量提交 ${okCount} 个解压任务，可在任务中心查看实时进度`)
    emit('jump-tasks')
  } else {
    emit('toast', `提交完成：成功 ${okCount} 个（已移出勾选），失败 ${failCount} 个（${lastErr}）`)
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
    emit('toast', `已提交解压任务：${name}`)
    emit('jump-tasks')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    peekSubmitting.value = false
  }
}
</script>

<template>
  <div class="max-w-5xl mx-auto space-y-4">
    <!-- Top Control Card -->
    <section class="loom-card rounded-2xl p-4 sm:p-5 space-y-4">
      <div class="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
        <div>
          <h2 class="text-base font-bold text-ink">解压中心</h2>
          <p class="text-xs text-ink-muted mt-0.5">支持 115 云端与 NAS 本地挂载目录递归扫描、分卷归组、ZIP 零流量预检与单并发 7zz 解压</p>
        </div>
        <div class="inline-flex rounded-xl bg-subtle/80 p-0.5 border border-subtle shrink-0 self-start">
          <button class="px-3.5 py-1.5 rounded-xl text-xs font-semibold transition"
                  :class="mode === 'cloud_115' ? 'bg-surface text-accent dark:text-blue-300 shadow-sm' : 'text-ink-secondary hover:text-ink'"
                  @click="switchMode('cloud_115')">
            115 云端目录
          </button>
          <button class="px-3.5 py-1.5 rounded-xl text-xs font-semibold transition"
                  :class="mode === 'local' ? 'bg-surface text-emerald-600 dark:text-emerald-400 shadow-sm' : 'text-ink-secondary hover:text-ink'"
                  @click="switchMode('local')">
            NAS 本地挂载
          </button>
        </div>
      </div>

      <div class="grid grid-cols-1 sm:grid-cols-12 gap-2.5">
        <div class="sm:col-span-6 flex gap-2">
          <button v-if="mode === 'cloud_115'"
                  type="button"
                  :title="cloudTarget ? `CID: ${cloudTarget}` : ''"
                  class="flex-1 min-w-0 h-10 px-3.5 rounded-xl text-xs text-left bg-subtle/60 border border-subtle hover:border-strong flex items-center justify-between gap-2 transition"
                  @click="pickFolder">
            <span class="truncate" :class="cloudTarget ? 'text-ink font-medium' : 'text-ink-muted'">{{ displayCIDName(cloudTarget, cloudTargetName, '留空默认扫描离线/云根目录') }}</span>
            <span v-if="cloudTarget" class="text-xs text-ink-muted hover:text-rose-500 px-1" @click.stop="cloudTarget = ''; cloudTargetName = ''">×</span>
          </button>
          <input v-else
                 v-model="localTarget"
                 placeholder="NAS 本地挂载路径（如 /media/Downloads）"
                 class="flex-1 min-w-0 h-10 px-3.5 rounded-xl font-mono text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
          <button class="shrink-0 h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold" @click="pickFolder">
            选目录
          </button>
        </div>
        <div class="sm:col-span-2">
          <select v-model.number="maxDepth" class="w-full h-10 px-3 rounded-xl text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent">
            <option :value="2">深度 2 层</option>
            <option :value="4">深度 4 层</option>
            <option :value="6">深度 6 层</option>
          </select>
        </div>
        <div class="sm:col-span-4 flex gap-2">
          <input v-model="customPassword" type="password" placeholder="附加密码（选填，优先于密码本）" class="flex-1 min-w-0 h-10 px-3 rounded-xl text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
          <button :disabled="scanning" class="shrink-0 h-10 px-4 rounded-xl bg-accent hover:bg-accent-hover text-white text-xs font-semibold shadow-sm shadow-blue-500/20 disabled:opacity-50 transition" @click="scanArchives">
            {{ scanning ? '扫描中...' : '扫描压缩包' }}
          </button>
        </div>
      </div>

      <!-- Filter & Batch Bar -->
      <div v-if="items.length" class="pt-3 border-t border-subtle flex flex-wrap items-center justify-between gap-2.5">
        <div class="flex flex-wrap items-center gap-1.5">
          <button v-for="tabItem in [
            { k: 'all', l: '全部', n: routeCounts.all },
            { k: 'cloud_115', l: '115 云解压', n: routeCounts.cloud_115 },
            { k: 'zip_range_peek', l: 'ZIP 远程预检', n: routeCounts.zip_range_peek },
            { k: 'local_7zz', l: '本地 7zz', n: routeCounts.local_7zz },
            { k: 'skip_missing_volume', l: '分卷缺失', n: routeCounts.skip_missing_volume }
          ]" :key="tabItem.k"
            class="px-2.5 py-1 rounded-xl text-xs font-medium border transition"
            :class="routeFilter === tabItem.k ? 'border-accent bg-accent/10 text-accent dark:text-blue-300 font-semibold' : 'border-subtle bg-surface text-ink-secondary hover:border-strong'"
            @click="routeFilter = tabItem.k">
            {{ tabItem.l }} <span class="font-mono num-tabular ml-0.5">{{ tabItem.n }}</span>
          </button>
        </div>
        <div class="flex items-center gap-2">
          <input v-model="query" placeholder="筛选文件名..." class="w-40 h-8 px-2.5 rounded-xl text-xs border border-subtle bg-subtle/50 focus:bg-surface focus:outline-none focus:border-accent" />
          <button class="h-8 px-3 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold" @click="toggleSelectAll">
            {{ selectedVisibleCount >= selectableItems.length && selectableItems.length > 0 ? '取消全选' : '全选当前' }}
          </button>
          <button :disabled="submitting || selectedVisibleCount === 0" class="h-8 px-3.5 rounded-xl bg-accent hover:bg-accent-hover text-white text-xs font-semibold disabled:opacity-45 transition" @click="submitSelected">
            {{ submitting ? '提交中...' : `批量提交 (${selectedVisibleCount})` }}
          </button>
        </div>
      </div>
    </section>

    <!-- Archive Results List -->
    <section class="loom-card rounded-2xl overflow-hidden">
      <div v-if="scanning" class="py-16 text-center text-sm text-ink-muted">正在递归扫描压缩包并分析分卷与推荐路由...</div>
      <div v-else-if="!items.length" class="py-16 text-center space-y-2 px-4">
        <div class="text-sm font-medium text-ink">尚未扫描压缩包</div>
        <p class="text-xs text-ink-muted">选择 115 云端目录或 NAS 本地挂载目录后点击「扫描压缩包」，系统会自动归组分卷并标注最佳解压路由。</p>
      </div>
      <div v-else class="divide-y divide-[var(--border-subtle)]">
        <div v-if="truncated" class="px-4 py-2 bg-amber-500/10 text-amber-700 dark:text-amber-300 text-xs">
          结果数量较多，已截断展示前 {{ items.length }} 组压缩包，建议缩小扫描子目录范围。
        </div>
        <div v-if="!filteredItems.length" class="py-12 text-center text-xs text-ink-muted">
          当前筛选条件下没有匹配的压缩包。
        </div>
        <div v-for="it in filteredItems" :key="it.id" class="px-4 py-3.5 flex flex-col sm:flex-row sm:items-center justify-between gap-3 hover:bg-subtle/25 transition">
          <div class="flex items-start gap-3 min-w-0 flex-1">
            <input type="checkbox"
                   :disabled="it.route === 'skip_missing_volume'"
                   :checked="selectedIds.has(it.id)"
                   class="mt-1 w-4 h-4 accent-blue-600 shrink-0 disabled:opacity-35"
                   @change="toggleSelect(it.id)" />
            <div class="min-w-0 flex-1 space-y-1">
              <div class="flex items-center gap-2 flex-wrap">
                <span class="text-sm font-semibold text-ink break-all">{{ it.name }}</span>
                <span v-if="it.volume_count > 1" class="px-2 py-0.5 rounded-full text-xs font-semibold bg-amber-500/10 text-amber-600 dark:text-amber-300 ring-1 ring-inset ring-amber-500/20">
                  {{ it.volume_count }} 卷
                </span>
                <span class="px-2 py-0.5 rounded-full text-xs font-semibold ring-1 ring-inset" :class="ROUTE_META[it.route]?.cls || ''">
                  {{ ROUTE_META[it.route]?.label || it.route }}
                </span>
              </div>
              <div class="text-xs text-ink-muted flex items-center gap-3 flex-wrap">
                <span class="font-mono truncate max-w-full sm:max-w-[360px]" :title="it.rel_path">{{ it.rel_path }}</span>
                <span class="font-mono num-tabular shrink-0">{{ fmtSize(it.size) }}</span>
              </div>
              <div class="text-xs" :class="it.route === 'skip_missing_volume' ? 'text-rose-500 dark:text-rose-400' : 'text-ink-secondary'">
                {{ it.route_reason }}
              </div>
            </div>
          </div>
          <div class="flex items-center gap-2 shrink-0 pl-7 sm:pl-0">
            <button v-if="it.can_peek_zip" class="h-8 px-3 rounded-xl border border-violet-500/30 bg-violet-500/10 text-violet-600 dark:text-violet-300 hover:bg-violet-600 hover:text-white text-xs font-semibold transition" @click="openZipPeek(it)">
              ZIP 预检
            </button>
            <button v-if="it.route !== 'skip_missing_volume'"
                    :disabled="busyItemIds.has(it.id) || submitting"
                    class="h-8 px-3 rounded-xl border border-subtle bg-surface hover:border-accent hover:text-accent text-xs font-semibold transition disabled:opacity-45"
                    @click="handleRowExtract(it)">
              {{ busyItemIds.has(it.id) ? '提交中...' : (submittedIds.has(it.id) ? '已提交' : '立即解压') }}
            </button>
          </div>
        </div>
      </div>
    </section>

    <!-- Large ZIP Remote/Local Peek Modal -->
    <div v-if="peekOpen" class="fixed inset-0 z-50 flex items-end sm:items-center justify-center bg-slate-950/65 backdrop-blur-sm p-0 sm:p-6 overscroll-contain" @click.self="peekOpen = false">
      <div class="w-full sm:max-w-3xl h-[85dvh] sm:h-[72vh] sm:max-h-[760px] sm:min-h-[460px] loom-card rounded-t-2xl sm:rounded-2xl border border-subtle shadow-2xl overflow-hidden flex flex-col">
        <div class="px-6 py-4 border-b border-subtle flex items-center justify-between gap-3 shrink-0 bg-surface">
          <div class="min-w-0">
            <h3 class="font-bold text-base text-ink truncate">ZIP 内部结构零流量预检</h3>
            <p class="text-xs font-mono text-ink-muted truncate mt-0.5">{{ peekItem?.name }}</p>
          </div>
          <button class="h-8 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold text-ink-secondary shrink-0" @click="peekOpen = false">关闭</button>
        </div>

        <div v-if="peekLoading" class="flex-1 flex items-center justify-center text-sm text-ink-muted">
          正在通过 HTTP Range 零流量读取 ZIP 中央目录...
        </div>
        <div v-else-if="peekErr" class="flex-1 flex flex-col items-center justify-center gap-3 p-6 text-center">
          <p class="text-sm text-rose-500 dark:text-rose-400">{{ peekErr }}</p>
          <button class="h-9 px-4 rounded-xl border border-subtle bg-surface text-xs font-semibold" @click="openZipPeek(peekItem)">重试预检</button>
        </div>
        <template v-else-if="peekData">
          <div class="px-6 py-3 bg-subtle/35 border-b border-subtle flex flex-wrap items-center justify-between gap-2 shrink-0">
            <div class="flex flex-wrap items-center gap-2 text-xs">
              <span class="px-2.5 py-1 rounded-full bg-surface border border-subtle font-mono num-tabular text-ink">
                共 {{ peekData.total_entries }} 项
              </span>
              <span class="px-2.5 py-1 rounded-full font-semibold"
                    :class="peekData.has_encrypted ? 'bg-amber-500/15 text-amber-600 dark:text-amber-300' : 'bg-emerald-500/15 text-emerald-600 dark:text-emerald-400'">
                {{ peekData.has_encrypted ? `含加密文件 (${peekData.encrypted_count})` : '无密码加密' }}
              </span>
              <span v-if="peekData.has_non_utf8" class="px-2.5 py-1 rounded-full bg-rose-500/15 text-rose-600 dark:text-rose-300 font-semibold">
                非 UTF-8 编码（建议本地 7zz 防乱码）
              </span>
            </div>
            <div class="relative">
              <input v-model="peekQuery" placeholder="搜索压缩包内文件..." class="w-48 h-8 pl-3 pr-7 rounded-xl text-xs border border-subtle bg-surface focus:outline-none focus:border-accent" />
              <button v-if="peekQuery" class="absolute right-2 top-1/2 -translate-y-1/2 text-xs text-ink-muted hover:text-ink" @click="peekQuery = ''">✕</button>
            </div>
          </div>

          <div v-if="peekData.has_encrypted" class="px-6 py-2.5 bg-amber-500/10 border-b border-subtle flex items-center gap-2.5 shrink-0">
            <span class="text-xs font-medium text-amber-700 dark:text-amber-300 shrink-0">解压密码：</span>
            <input v-model="peekPassword" type="password" placeholder="留空则自动尝试密码本，也可在此直接输入" class="flex-1 h-8 px-3 rounded-xl text-xs border border-subtle bg-surface focus:outline-none focus:border-accent" />
          </div>

          <div class="flex-1 overflow-y-auto loom-scroll px-6 py-3 space-y-1.5">
            <div v-if="peekData.truncated" class="mb-2 px-3 py-1.5 rounded-xl bg-amber-500/10 text-amber-700 dark:text-amber-300 text-xs">
              条目过多，仅展示前 {{ peekData.entries.length }} 项。
            </div>
            <div v-if="!filteredPeekEntries.length" class="py-12 text-center text-xs text-ink-muted">
              没有匹配的文件条目，可清空搜索词查看全部。
            </div>
            <div v-for="(e, idx) in filteredPeekEntries" :key="`${e.name}_${idx}`" class="flex items-center justify-between gap-3 px-3.5 py-2 rounded-xl border border-subtle bg-surface text-xs">
              <div class="min-w-0 flex items-center gap-2">
                <span class="shrink-0">{{ e.is_dir ? '📁' : (e.encrypted ? '🔒' : '📄') }}</span>
                <span class="font-mono text-ink truncate" :title="e.name">{{ e.name }}</span>
              </div>
              <span class="shrink-0 font-mono num-tabular text-ink-muted">{{ e.is_dir ? '-' : fmtSize(e.uncompressed_size) }}</span>
            </div>
          </div>

          <div class="px-6 pt-3.5 pb-[calc(0.875rem+env(safe-area-inset-bottom))] sm:pb-3.5 border-t border-subtle bg-subtle/35 flex flex-wrap items-center justify-between gap-2.5 shrink-0">
            <span class="text-xs text-ink-secondary">{{ peekData.reason }}</span>
            <div class="flex items-center gap-2">
              <button v-if="peekItem?.mode === 'cloud_115'" :disabled="peekSubmitting" class="h-9 px-4 rounded-xl border border-subtle bg-surface hover:border-accent text-xs font-semibold text-ink transition disabled:opacity-45" @click="triggerFromPeek('cloud_115')">
                {{ peekSubmitting ? '提交中...' : '115 云解压' }}
              </button>
              <button :disabled="peekSubmitting" class="h-9 px-4 rounded-xl bg-accent hover:bg-accent-hover text-white text-xs font-semibold transition disabled:opacity-45" @click="triggerFromPeek('local_7zz')">
                {{ peekSubmitting ? '提交中...' : '本地 7zz 解压' }}
              </button>
            </div>
          </div>
        </template>
      </div>
    </div>
  </div>
</template>
