<script setup>
import { ref, computed } from 'vue'
import { api } from '../api/client'

const props = defineProps({
  defaultCloudCid: { type: String, default: '' },
  defaultCloudName: { type: String, default: '' }
})
const emit = defineEmits(['open-picker', 'jump-tasks', 'toast'])

const mode = ref('cloud_115') // 'cloud_115' | 'local'
const cloudTarget = ref(props.defaultCloudCid || '')
const cloudTargetName = ref(props.defaultCloudName || '')
const localTarget = ref('/media')
const maxDepth = ref(4)

const scanning = ref(false)
const submitting = ref(false)
const items = ref([])
const selectedIds = ref(new Set())
const query = ref('')
const routeFilter = ref('all')
const truncated = ref(false)
const customPassword = ref('')

// ZIP Peek large modal state
const peekOpen = ref(false)
const peekLoading = ref(false)
const peekErr = ref('')
const peekItem = ref(null)
const peekData = ref(null)
const peekQuery = ref('')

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
const selectedCount = computed(() => selectedIds.value.size)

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
  mode.value = next
  items.value = []
  selectedIds.value = new Set()
  routeFilter.value = 'all'
  truncated.value = false
}

function pickFolder() {
  if (mode.value === 'local') {
    emit('open-picker', {
      mode: 'local',
      allowSwitch: true,
      initialPath: localTarget.value || '/media',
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
  } else {
    emit('open-picker', {
      mode: 'cloud_115',
      allowSwitch: true,
      initialCid: cloudTarget.value || props.defaultCloudCid || '0',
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
}

async function scanArchives() {
  scanning.value = true
  selectedIds.value = new Set()
  try {
    const target = mode.value === 'local' ? localTarget.value.trim() : cloudTarget.value.trim()
    const res = await api('/api/v1/extract/scan', {
      method: 'POST',
      body: { mode: mode.value, target, max_depth: Number(maxDepth.value) || 4 },
      timeoutMs: 60000
    })
    items.value = res.items || []
    truncated.value = !!res.truncated
    const autoSel = new Set()
    for (const it of items.value) {
      if (it.route !== 'skip_missing_volume') autoSel.add(it.id)
    }
    selectedIds.value = autoSel
    emit('toast', items.value.length ? `共发现 ${items.value.length} 组压缩包` : '未扫描到压缩包')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    scanning.value = false
  }
}

function toggleSelect(id) {
  const next = new Set(selectedIds.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  selectedIds.value = next
}

function toggleSelectAll() {
  if (selectedCount.value >= selectableItems.value.length && selectableItems.value.length > 0) {
    selectedIds.value = new Set()
    return
  }
  selectedIds.value = new Set(selectableItems.value.map((x) => x.id))
}

async function openZipPeek(it) {
  peekItem.value = it
  peekData.value = null
  peekErr.value = ''
  peekQuery.value = ''
  peekOpen.value = true
  peekLoading.value = true
  try {
    const body = it.mode === 'local'
      ? { mode: 'local', local_path: it.local_path, file_name: it.name }
      : { mode: 'cloud_115', pickcode: it.pickcode, file_name: it.name }
    const res = await api('/api/v1/extract/peek', { method: 'POST', body, timeoutMs: 30000 })
    peekData.value = res
    // Reflect refined route back to list item
    if (res.recommended_route) {
      it.route = res.recommended_route
      it.route_reason = res.reason || it.route_reason
    }
  } catch (e) {
    peekErr.value = e.message || String(e)
  } finally {
    peekLoading.value = false
  }
}

async function submitSingle(it, forceRoute = '') {
  const pwd = customPassword.value.trim()
  const route = forceRoute || it.route
  if (it.mode === 'local') {
    await api('/api/v1/extract/local-path', {
      method: 'POST',
      body: { local_path: it.local_path, password: pwd }
    })
    return
  }
  if (route === 'local_7zz') {
    await api('/api/v1/extract/local', {
      method: 'POST',
      body: { pickcode: it.pickcode, file_name: it.name, password: pwd }
    })
    return
  }
  await api('/api/v1/extract/cloud', {
    method: 'POST',
    body: { pickcode: it.pickcode, file_name: it.name, password: pwd }
  })
}

async function submitSelected() {
  const chosen = items.value.filter((it) => selectedIds.value.has(it.id) && it.route !== 'skip_missing_volume')
  if (!chosen.length) {
    emit('toast', '请先勾选至少一个可解压的压缩包')
    return
  }
  submitting.value = true
  let okCount = 0
  let failCount = 0
  let lastErr = ''
  for (const it of chosen) {
    try {
      await submitSingle(it)
      okCount++
    } catch (e) {
      failCount++
      lastErr = e.message || String(e)
    }
  }
  submitting.value = false
  if (failCount === 0) {
    emit('toast', `已批量提交 ${okCount} 个解压任务，可在任务中心查看实时进度`)
    emit('jump-tasks')
  } else {
    emit('toast', `提交完成：成功 ${okCount} 个，失败 ${failCount} 个（${lastErr}）`)
  }
}

async function triggerFromPeek(route) {
  if (!peekItem.value) return
  try {
    await submitSingle(peekItem.value, route)
    peekOpen.value = false
    emit('toast', `已提交解压任务：${peekItem.value.name}`)
    emit('jump-tasks')
  } catch (e) {
    emit('toast', e.message)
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
          <button class="px-3.5 py-1.5 rounded-lg text-xs font-semibold transition"
                  :class="mode === 'cloud_115' ? 'bg-surface text-accent shadow-sm' : 'text-ink-secondary hover:text-ink'"
                  @click="switchMode('cloud_115')">
            115 云端目录
          </button>
          <button class="px-3.5 py-1.5 rounded-lg text-xs font-semibold transition"
                  :class="mode === 'local' ? 'bg-surface text-emerald-600 dark:text-emerald-400 shadow-sm' : 'text-ink-secondary hover:text-ink'"
                  @click="switchMode('local')">
            NAS 本地挂载
          </button>
        </div>
      </div>

      <div class="grid grid-cols-1 sm:grid-cols-12 gap-2.5">
        <div class="sm:col-span-6 flex gap-2">
          <input v-if="mode === 'cloud_115'"
                 v-model="cloudTarget"
                 :placeholder="cloudTargetName ? `${cloudTargetName} (${cloudTarget})` : '115 目录 CID（留空默认扫描离线/云根目录）'"
                 class="flex-1 min-w-0 h-10 px-3.5 rounded-xl font-mono text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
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
          <input v-model="customPassword" placeholder="附加密码（选填，优先于密码本）" class="flex-1 min-w-0 h-10 px-3 rounded-xl text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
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
            class="px-2.5 py-1 rounded-lg text-xs font-medium border transition"
            :class="routeFilter === tabItem.k ? 'border-accent bg-accent/10 text-accent font-semibold' : 'border-subtle bg-surface text-ink-secondary hover:border-strong'"
            @click="routeFilter = tabItem.k">
            {{ tabItem.l }} <span class="font-mono num-tabular ml-0.5">{{ tabItem.n }}</span>
          </button>
        </div>
        <div class="flex items-center gap-2">
          <input v-model="query" placeholder="筛选文件名..." class="w-40 h-8 px-2.5 rounded-lg text-xs border border-subtle bg-subtle/50 focus:bg-surface focus:outline-none focus:border-accent" />
          <button class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold" @click="toggleSelectAll">
            {{ selectedCount >= selectableItems.length && selectableItems.length > 0 ? '取消全选' : '全选可解压' }}
          </button>
          <button :disabled="submitting || selectedCount === 0" class="h-8 px-3.5 rounded-lg bg-accent hover:bg-accent-hover text-white text-xs font-semibold disabled:opacity-45 transition" @click="submitSelected">
            {{ submitting ? '提交中...' : `批量提交 (${selectedCount})` }}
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
                <span v-if="it.volume_count > 1" class="px-2 py-0.5 rounded-full text-[10px] font-semibold bg-amber-500/10 text-amber-600 dark:text-amber-300 ring-1 ring-inset ring-amber-500/20">
                  {{ it.volume_count }} 卷
                </span>
                <span class="px-2 py-0.5 rounded-full text-[10px] font-semibold ring-1 ring-inset" :class="ROUTE_META[it.route]?.cls || ''">
                  {{ ROUTE_META[it.route]?.label || it.route }}
                </span>
              </div>
              <div class="text-xs text-ink-muted flex items-center gap-3 flex-wrap">
                <span class="font-mono truncate max-w-[360px]" :title="it.rel_path">{{ it.rel_path }}</span>
                <span class="font-mono num-tabular shrink-0">{{ fmtSize(it.size) }}</span>
              </div>
              <div class="text-xs" :class="it.route === 'skip_missing_volume' ? 'text-rose-500' : 'text-ink-secondary'">
                {{ it.route_reason }}
              </div>
            </div>
          </div>
          <div class="flex items-center gap-2 shrink-0 pl-7 sm:pl-0">
            <button v-if="it.can_peek_zip" class="h-8 px-3 rounded-lg border border-violet-500/30 bg-violet-500/10 text-violet-600 dark:text-violet-300 hover:bg-violet-600 hover:text-white text-xs font-semibold transition" @click="openZipPeek(it)">
              ZIP 预检
            </button>
            <button v-if="it.route !== 'skip_missing_volume'" class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-accent hover:text-accent text-xs font-semibold transition" @click="submitSingle(it).then(() => { emit('toast', '已提交解压任务：' + it.name); emit('jump-tasks') }).catch(e => emit('toast', e.message))">
              立即解压
            </button>
          </div>
        </div>
      </div>
    </section>

    <!-- Large ZIP Remote/Local Peek Modal -->
    <div v-if="peekOpen" class="fixed inset-0 z-50 flex items-end sm:items-center justify-center bg-slate-950/65 backdrop-blur-sm p-0 sm:p-6 overscroll-contain" @click.self="peekOpen = false">
      <div class="w-full sm:max-w-3xl h-[85vh] sm:h-[72vh] sm:max-h-[760px] loom-card rounded-t-2xl sm:rounded-2xl border border-subtle shadow-2xl overflow-hidden flex flex-col">
        <div class="px-6 py-4 border-b border-subtle flex items-center justify-between gap-3 shrink-0 bg-surface">
          <div class="min-w-0">
            <h3 class="font-bold text-base text-ink truncate">ZIP 内部结构零流量预检</h3>
            <p class="text-xs font-mono text-ink-muted truncate mt-0.5">{{ peekItem?.name }}</p>
          </div>
          <button class="h-8 px-3.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold text-ink-secondary shrink-0" @click="peekOpen = false">关闭</button>
        </div>

        <div v-if="peekLoading" class="flex-1 flex items-center justify-center text-sm text-ink-muted">
          正在通过 HTTP Range 零流量读取 ZIP 中央目录...
        </div>
        <div v-else-if="peekErr" class="flex-1 flex flex-col items-center justify-center gap-3 p-6 text-center">
          <p class="text-sm text-rose-500">{{ peekErr }}</p>
          <button class="h-9 px-4 rounded-lg border border-subtle bg-surface text-xs font-semibold" @click="openZipPeek(peekItem)">重试预检</button>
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
            <input v-model="peekQuery" placeholder="搜索压缩包内文件..." class="w-48 h-8 px-3 rounded-lg text-xs border border-subtle bg-surface focus:outline-none focus:border-accent" />
          </div>

          <div class="flex-1 overflow-y-auto loom-scroll px-6 py-3 space-y-1.5">
            <div v-if="peekData.truncated" class="mb-2 px-3 py-1.5 rounded-lg bg-amber-500/10 text-amber-700 dark:text-amber-300 text-xs">
              条目过多，仅展示前 {{ peekData.entries.length }} 项。
            </div>
            <div v-for="(e, idx) in filteredPeekEntries" :key="idx" class="flex items-center justify-between gap-3 px-3.5 py-2 rounded-xl border border-subtle bg-surface text-xs">
              <div class="min-w-0 flex items-center gap-2">
                <span class="shrink-0">{{ e.is_dir ? '📁' : (e.encrypted ? '🔒' : '📄') }}</span>
                <span class="font-mono text-ink truncate" :title="e.name">{{ e.name }}</span>
              </div>
              <span class="shrink-0 font-mono num-tabular text-ink-muted">{{ e.is_dir ? '-' : fmtSize(e.uncompressed_size) }}</span>
            </div>
          </div>

          <div class="px-6 py-3.5 border-t border-subtle bg-subtle/35 flex flex-wrap items-center justify-between gap-2.5 shrink-0">
            <span class="text-xs text-ink-secondary">{{ peekData.reason }}</span>
            <div class="flex items-center gap-2">
              <button v-if="peekItem?.mode === 'cloud_115'" class="h-9 px-4 rounded-lg border border-subtle bg-surface hover:border-accent text-xs font-semibold text-ink transition" @click="triggerFromPeek('cloud_115')">
                115 云解压
              </button>
              <button class="h-9 px-4 rounded-lg bg-accent hover:bg-accent-hover text-white text-xs font-semibold transition" @click="triggerFromPeek('local_7zz')">
                本地 7zz 解压
              </button>
            </div>
          </div>
        </template>
      </div>
    </div>
  </div>
</template>
