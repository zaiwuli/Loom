<script setup>
import { ref, computed, watch, nextTick, onUnmounted } from 'vue'
import { api } from '../api/client'
import PluginIcon from './PluginIcon.vue'

const props = defineProps({
  open: Boolean,
  initialMode: { type: String, default: 'cloud_115' },
  allowSwitch: { type: Boolean, default: true },
  initialCid: { type: String, default: '0' },
  initialPath: { type: String, default: '' }
})
const emit = defineEmits(['close', 'select'])

const mode = ref('cloud_115')
const query = ref('')
const loading = ref(false)
const errMsg = ref('')
const searchInputRef = ref(null)

// 115 cloud state
const cid = ref('0')
const cloudBreadcrumbs = ref([{ cid: '0', name: '115 根目录', clickable: true }])
const cloudFolders = ref([])
const cloudStack = ref([])

// Local NAS state
const localPath = ref('')
const localParent = ref('')
const localBreadcrumbs = ref([])
const localFolders = ref([])
const localRoots = ref([])

let reqSeq = 0
let prevBodyOverflow = ''
let prevFocusedEl = null

const activeFolders = computed(() => {
  const list = mode.value === 'local' ? localFolders.value : cloudFolders.value
  const q = query.value.trim().toLowerCase()
  if (!q) return list
  return list.filter((f) => (f.name || '').toLowerCase().includes(q))
})

const currentDisplayName = computed(() => {
  if (mode.value === 'local') {
    const bc = localBreadcrumbs.value
    return bc.length ? bc[bc.length - 1].name : (localPath.value || 'NAS 本地目录')
  }
  const bc = cloudBreadcrumbs.value
  return bc.length ? bc[bc.length - 1].name : '115 根目录'
})

const footerPathText = computed(() => {
  if (mode.value === 'local') return localPath.value || '未挂载'
  return cloudBreadcrumbs.value.length
    ? cloudBreadcrumbs.value.map((b) => b.name).join(' / ')
    : '115 根目录'
})

const canSelectCurrent = computed(() => {
  if (loading.value || !!errMsg.value) return false
  if (mode.value === 'local') return !!localPath.value
  return true
})

async function loadCloud(targetCid, reset = false) {
  const seq = ++reqSeq
  if (reset) cloudStack.value = []
  cid.value = /^\d+$/.test(String(targetCid || '')) ? String(targetCid) : '0'
  query.value = ''
  loading.value = true
  errMsg.value = ''
  try {
    const res = await api(`/api/v1/p115/folders?cid=${encodeURIComponent(cid.value)}`)
    if (seq !== reqSeq) return
    if (Array.isArray(res.breadcrumbs) && res.breadcrumbs.length) {
      cloudBreadcrumbs.value = res.breadcrumbs.map((s) => ({ cid: s.cid, name: s.name, clickable: true }))
    } else {
      const segs = [{ cid: '0', name: '115 根目录', clickable: true }]
      const parts = (res.path || []).filter((n) => n && n !== '0')
      parts.forEach((name, idx) => {
        segs.push({ cid: idx === parts.length - 1 ? cid.value : '', name, clickable: idx === parts.length - 1 })
      })
      cloudBreadcrumbs.value = segs
    }
    cloudFolders.value = res.folders || []
  } catch (e) {
    if (seq !== reqSeq) return
    errMsg.value = e.message || String(e)
    cloudFolders.value = []
  } finally {
    if (seq === reqSeq) loading.value = false
  }
}

async function loadLocal(targetPath = '') {
  const seq = ++reqSeq
  query.value = ''
  loading.value = true
  errMsg.value = ''
  try {
    const q = targetPath ? `?path=${encodeURIComponent(targetPath)}` : ''
    const res = await api(`/api/v1/local/folders${q}`)
    if (seq !== reqSeq) return
    localPath.value = res.path || ''
    localParent.value = res.parent_path || ''
    localBreadcrumbs.value = res.breadcrumbs || []
    localFolders.value = res.folders || []
    localRoots.value = res.roots || []
  } catch (e) {
    if (seq !== reqSeq) return
    errMsg.value = e.message || String(e)
    localFolders.value = []
  } finally {
    if (seq === reqSeq) loading.value = false
  }
}

function switchMode(next) {
  if (next === mode.value) return
  mode.value = next
  errMsg.value = ''
  query.value = ''
  if (next === 'local') {
    loadLocal(props.initialPath || '')
  } else {
    loadCloud(props.initialCid || '0', true)
  }
}

function onKeydown(e) {
  if (e.key === 'Escape' && props.open) {
    e.stopImmediatePropagation()
    emit('close')
  }
}

watch(
  () => props.open,
  async (v) => {
    if (v) {
      prevFocusedEl = document.activeElement
      prevBodyOverflow = document.body.style.overflow
      document.body.style.overflow = 'hidden'
      window.addEventListener('keydown', onKeydown, true)
      mode.value = props.initialMode === 'local' ? 'local' : 'cloud_115'
      cid.value = props.initialCid || '0'
      localPath.value = props.initialPath || ''
      if (mode.value === 'local') {
        loadLocal(props.initialPath || '')
      } else {
        loadCloud(props.initialCid || '0', true)
      }
      await nextTick()
      searchInputRef.value?.focus?.()
    } else {
      document.body.style.overflow = prevBodyOverflow
      window.removeEventListener('keydown', onKeydown, true)
      if (prevFocusedEl && typeof prevFocusedEl.focus === 'function') {
        prevFocusedEl.focus()
      }
      prevFocusedEl = null
    }
  }
)

onUnmounted(() => {
  if (props.open) document.body.style.overflow = prevBodyOverflow
  window.removeEventListener('keydown', onKeydown, true)
})

function enterFolder(f) {
  if (mode.value === 'local') {
    loadLocal(f.path)
  } else {
    cloudStack.value.push(cid.value)
    loadCloud(f.cid, false)
  }
}

function goUp() {
  if (mode.value === 'local') {
    if (localParent.value) loadLocal(localParent.value)
    return
  }
  if (cloudBreadcrumbs.value.length >= 2) {
    const prevSeg = cloudBreadcrumbs.value[cloudBreadcrumbs.value.length - 2]
    if (prevSeg && prevSeg.cid) {
      loadCloud(prevSeg.cid, false)
      return
    }
  }
  const prev = cloudStack.value.pop() || '0'
  loadCloud(prev, false)
}

function selectItem(f) {
  if (mode.value === 'local') {
    emit('select', { mode: 'local', path: f.path, name: f.name })
  } else {
    emit('select', { mode: 'cloud_115', cid: f.cid, name: f.name })
  }
  emit('close')
}

function selectCurrent() {
  if (!canSelectCurrent.value) return
  if (mode.value === 'local') {
    emit('select', { mode: 'local', path: localPath.value, name: currentDisplayName.value })
  } else {
    emit('select', { mode: 'cloud_115', cid: cid.value, name: currentDisplayName.value })
  }
  emit('close')
}

function isRootActive(rt) {
  return localPath.value === rt.path || localPath.value.startsWith(rt.path + '/')
}
</script>

<template>
  <div
    v-if="open"
    role="dialog"
    aria-modal="true"
    aria-labelledby="folder-picker-title"
    class="fixed inset-0 z-50 flex items-end sm:items-center justify-center bg-slate-950/50 backdrop-blur-[2px] p-0 sm:p-6 overscroll-contain"
    @click.self="emit('close')"
  >
    <div class="loom-overlay w-full sm:max-w-3xl h-[85dvh] sm:h-[72vh] sm:max-h-[720px] sm:min-h-[440px] bg-surface rounded-t-xl sm:rounded-xl border border-subtle overflow-hidden flex flex-col">
      <!-- Header -->
      <div class="px-5 py-3.5 border-b border-subtle flex items-center justify-between gap-3 shrink-0 bg-surface">
        <div class="flex items-center gap-3 min-w-0">
          <h3 id="folder-picker-title" class="font-semibold text-lg text-ink truncate">
            {{ mode === 'local' ? '选择 NAS 本地目录' : '选择 115 网盘目录' }}
          </h3>
          <div v-if="allowSwitch" class="inline-flex rounded-lg bg-subtle p-0.5 border border-subtle shrink-0">
            <button
              type="button"
              class="px-2.5 py-1 rounded-md text-xs font-medium whitespace-nowrap transition-colors"
              :class="mode === 'cloud_115' ? 'bg-surface text-accent font-semibold shadow-sm' : 'text-ink-secondary hover:text-ink'"
              @click="switchMode('cloud_115')"
            >
              115 云端
            </button>
            <button
              type="button"
              class="px-2.5 py-1 rounded-md text-xs font-medium whitespace-nowrap transition-colors"
              :class="mode === 'local' ? 'bg-surface text-accent font-semibold shadow-sm' : 'text-ink-secondary hover:text-ink'"
              @click="switchMode('local')"
            >
              NAS 本地
            </button>
          </div>
          <span
            v-else
            class="px-2 py-0.5 rounded-md text-xs font-medium bg-subtle text-ink-secondary border border-subtle whitespace-nowrap"
          >
            {{ mode === 'local' ? 'NAS 本地' : '115 云端' }}
          </span>
        </div>
        <button
          type="button"
          aria-label="关闭目录选择器"
          class="w-8 h-8 rounded-lg border border-subtle bg-surface hover:border-strong text-ink-secondary hover:text-ink flex items-center justify-center shrink-0 transition-colors"
          @click="emit('close')"
        >
          <PluginIcon icon="x" class="w-4 h-4" />
        </button>
      </div>

      <!-- Local Mount Roots Switcher -->
      <div v-if="mode === 'local' && localRoots.length" class="px-5 py-2 border-b border-subtle flex items-center gap-2 flex-wrap bg-subtle/50 shrink-0">
        <span class="text-xs text-ink-muted">挂载根:</span>
        <button
          v-for="rt in localRoots"
          :key="rt.path"
          type="button"
          :disabled="!rt.exists"
          class="px-2.5 py-1 rounded-md text-xs font-mono border transition-colors disabled:opacity-40"
          :class="isRootActive(rt) ? 'border-accent bg-accent/10 text-accent font-semibold' : 'border-subtle bg-surface text-ink-secondary hover:border-strong'"
          @click="loadLocal(rt.path)"
        >
          {{ rt.path }}
        </button>
      </div>

      <!-- Breadcrumbs -->
      <div class="px-5 py-2 bg-subtle/40 border-b border-subtle text-xs flex items-center gap-1 flex-wrap shrink-0">
        <template v-if="mode === 'cloud_115'">
          <template v-for="(bc, idx) in cloudBreadcrumbs" :key="`${bc.cid}_${idx}`">
            <PluginIcon v-if="idx > 0" icon="chevronRight" class="w-3.5 h-3.5 text-ink-muted shrink-0" />
            <button
              type="button"
              :disabled="!bc.clickable"
              class="px-1.5 py-0.5 rounded-md transition-colors max-w-[200px] truncate disabled:opacity-60"
              :class="idx === cloudBreadcrumbs.length - 1 ? 'text-ink font-semibold bg-surface border border-subtle' : 'text-accent hover:bg-accent/10 font-medium'"
              :title="bc.name"
              @click="bc.clickable && loadCloud(bc.cid, bc.cid === '0')"
            >
              {{ bc.name }}
            </button>
          </template>
        </template>
        <template v-else>
          <span v-if="!localBreadcrumbs.length" class="text-ink-muted">未检测到已挂载目录</span>
          <template v-for="(bc, idx) in localBreadcrumbs" :key="bc.path">
            <PluginIcon v-if="idx > 0" icon="chevronRight" class="w-3.5 h-3.5 text-ink-muted shrink-0" />
            <button
              type="button"
              class="px-1.5 py-0.5 rounded-md font-mono transition-colors max-w-[220px] truncate"
              :class="idx === localBreadcrumbs.length - 1 ? 'text-ink font-semibold bg-surface border border-subtle' : 'text-accent hover:bg-accent/10 font-medium'"
              :title="bc.path"
              @click="loadLocal(bc.path)"
            >
              {{ bc.name }}
            </button>
          </template>
        </template>
      </div>

      <!-- Filter Bar -->
      <div class="px-5 pt-3 pb-2 shrink-0 flex items-center gap-2.5">
        <div class="relative flex-1">
          <PluginIcon icon="search" class="w-3.5 h-3.5 text-ink-muted absolute left-3 top-1/2 -translate-y-1/2 pointer-events-none" />
          <input
            ref="searchInputRef"
            v-model="query"
            placeholder="筛选当前目录下的子文件夹..."
            class="w-full h-9 pl-8 pr-8 rounded-lg text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:border-accent focus:outline-none text-ink transition-colors"
          />
          <button
            v-if="query"
            type="button"
            aria-label="清空筛选词"
            class="absolute right-2 top-1/2 -translate-y-1/2 w-6 h-6 rounded-md text-ink-muted hover:text-ink flex items-center justify-center"
            @click="query = ''"
          >
            <PluginIcon icon="x" class="w-3.5 h-3.5" />
          </button>
        </div>
        <span class="text-xs text-ink-muted font-mono num-tabular shrink-0">{{ activeFolders.length }} 项</span>
      </div>

      <!-- Folder Grid -->
      <div class="flex-1 px-5 py-2 overflow-y-auto loom-scroll overscroll-contain">
        <div v-if="loading" class="grid grid-cols-1 sm:grid-cols-2 gap-2 py-2">
          <div v-for="i in 6" :key="i" class="h-11 rounded-lg bg-subtle animate-pulse" />
        </div>
        <div v-else-if="errMsg" class="h-full min-h-[200px] flex flex-col items-center justify-center gap-3 text-center px-4">
          <p class="text-sm text-red-600 dark:text-red-400">{{ errMsg }}</p>
          <button
            type="button"
            class="h-8 px-3.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold text-ink-secondary"
            @click="mode === 'local' ? loadLocal(localPath) : loadCloud(cid, false)"
          >
            重试
          </button>
        </div>
        <div v-else-if="!activeFolders.length" class="h-full min-h-[200px] flex flex-col items-center justify-center gap-2 text-center px-4">
          <PluginIcon icon="folder" class="w-7 h-7 text-ink-muted/60" />
          <p class="text-sm text-ink-muted">
            {{ query ? '没有匹配的子文件夹，可清空筛选词查看全部。' : '当前目录下没有子文件夹，可直接点击右下角「选择当前目录」。' }}
          </p>
        </div>
        <div v-else class="grid grid-cols-1 sm:grid-cols-2 gap-2 pb-2">
          <div
            v-for="f in activeFolders"
            :key="mode === 'local' ? f.path : f.cid"
            class="group flex items-center justify-between gap-2 px-3 py-2 rounded-lg border border-subtle bg-surface hover:border-strong hover:bg-subtle/40 transition-colors"
          >
            <button
              type="button"
              class="flex-1 min-w-0 text-left font-medium text-sm text-ink truncate flex items-center gap-2"
              @click="enterFolder(f)"
            >
              <PluginIcon icon="folder" class="w-4 h-4 text-amber-600 dark:text-amber-400 shrink-0" />
              <span class="truncate">{{ f.name }}</span>
            </button>
            <button
              type="button"
              class="shrink-0 h-7 px-2.5 text-xs font-medium rounded-md border border-subtle bg-surface text-ink-secondary hover:border-accent hover:bg-accent hover:text-accent-fg whitespace-nowrap transition-colors"
              @click="selectItem(f)"
            >
              选择
            </button>
          </div>
        </div>
      </div>

      <!-- Footer -->
      <div class="px-5 pt-3 pb-[calc(0.75rem+env(safe-area-inset-bottom))] sm:pb-3 border-t border-subtle bg-subtle/35 flex items-center justify-between gap-3 shrink-0">
        <span class="text-xs text-ink-muted font-mono truncate" :title="footerPathText">
          {{ footerPathText }}
        </span>
        <div class="flex items-center gap-2 shrink-0">
          <button
            v-if="(mode === 'cloud_115' && cid !== '0') || (mode === 'local' && localParent)"
            type="button"
            class="h-8 px-3 text-xs font-medium rounded-lg border border-subtle bg-surface hover:border-strong text-ink-secondary hover:text-ink inline-flex items-center gap-1 whitespace-nowrap transition-colors"
            @click="goUp"
          >
            <PluginIcon icon="arrowUp" class="w-3.5 h-3.5" />
            <span>上级目录</span>
          </button>
          <button
            type="button"
            :disabled="!canSelectCurrent"
            class="h-8 px-3.5 text-xs font-semibold rounded-lg bg-accent text-accent-fg hover:bg-accent-hover whitespace-nowrap transition-colors disabled:opacity-40"
            @click="selectCurrent"
          >
            选择当前目录
          </button>
        </div>
      </div>
    </div>
  </div>
</template>
