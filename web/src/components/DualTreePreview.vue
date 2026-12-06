<script setup>
import { ref, computed, nextTick, onMounted, onUnmounted } from 'vue'

const props = defineProps({
  items: { type: Array, required: true },
  bundleLabels: { type: Object, required: true },
  extractingPickcode: { type: String, default: '' },
  failedIds: { type: Array, default: () => [] }
})
const emit = defineEmits(['reset', 'extract', 'select-all'])

const mobilePane = ref('target') // target | source
const searchQuery = ref('')
const quickFilter = ref('all') // all | conflict | unmatched | manual
const expandedSource = ref(new Set(['']))
const expandedTarget = ref(new Set(['']))
const highlightedKey = ref('')
const highlightedTargetKey = ref('')
const lastLocatedKey = ref('')
const showReturnBtn = ref(false)
const clipboardKeys = ref([])
const draggingKey = ref('')
const dragOverDir = ref(null)
const customDirs = ref([])
const newFolderInput = ref('')
const showNewFolderBox = ref(false)
const dirLimits = ref({})
const undoStack = ref([])
const confirmResetOpen = ref(false)

function itemKey(it, idx) {
  return it._uid || it.fid || it.original_path || `${it.original_name}_${idx}`
}

function sourceDirOf(it) {
  const p = String(it.original_path || it.original_name || '').replace(/^\/+/, '')
  const i = p.lastIndexOf('/')
  return i >= 0 ? p.slice(0, i) : ''
}

function targetDirOf(it) {
  return String(it.target_subdir || '').replace(/^\/+|\/+$/g, '')
}

const failedSet = computed(() => new Set(props.failedIds || []))
const clipboardSet = computed(() => new Set(clipboardKeys.value))

// Detect target filename collisions within the same target directory among selected items.
const collisionKeys = computed(() => {
  const seen = new Map()
  const bad = new Set()
  props.items.forEach((it, idx) => {
    if (!it.selected) return
    const k = `${targetDirOf(it).toLowerCase()}::${(it.proposed_name || it.original_name || '').trim().toLowerCase()}`
    const ik = itemKey(it, idx)
    if (seen.has(k)) {
      bad.add(seen.get(k))
      bad.add(ik)
    } else {
      seen.set(k, ik)
    }
  })
  return bad
})

const unmatchedCount = computed(() => props.items.filter((it) => !it.fid).length)
const manualCount = computed(() => props.items.filter((it) => it._manual).length)

defineExpose({
  collisionCount: computed(() => collisionKeys.value.size),
  unmatchedCount
})

function buildGroups(list, dirGetter) {
  const map = new Map()
  const ensureDir = (d) => {
    const clean = String(d || '').replace(/^\/+|\/+$/g, '')
    if (!map.has(clean)) map.set(clean, [])
    if (clean) {
      const parts = clean.split('/')
      for (let i = 1; i < parts.length; i++) {
        const parent = parts.slice(0, i).join('/')
        if (!map.has(parent)) map.set(parent, [])
      }
    }
    return clean
  }
  ensureDir('')
  for (const d of customDirs.value) {
    if (dirGetter === targetDirOf) ensureDir(d)
  }
  list.forEach(({ item, idx, key }) => {
    const d = ensureDir(dirGetter(item))
    map.get(d).push({ item, idx, key })
  })
  return Array.from(map.entries())
    .sort((a, b) => a[0].localeCompare(b[0], 'zh-CN'))
    .map(([dir, entries]) => ({
      dir,
      label: dir || '根目录',
      depth: dir ? dir.split('/').length : 0,
      entries
    }))
}

const filteredEntries = computed(() => {
  const q = searchQuery.value.trim().toLowerCase()
  const f = quickFilter.value
  const out = []
  props.items.forEach((it, idx) => {
    const key = itemKey(it, idx)
    if (f === 'conflict' && !collisionKeys.value.has(key)) return
    if (f === 'unmatched' && it.fid) return
    if (f === 'manual' && !it._manual) return
    if (q) {
      const hit =
        (it.original_name || '').toLowerCase().includes(q) ||
        (it.proposed_name || '').toLowerCase().includes(q) ||
        (it.target_subdir || '').toLowerCase().includes(q) ||
        (it.original_path || '').toLowerCase().includes(q)
      if (!hit) return
    }
    out.push({ item: it, idx, key })
  })
  return out
})

const sourceGroups = computed(() => buildGroups(filteredEntries.value, sourceDirOf))
const targetGroups = computed(() => buildGroups(filteredEntries.value, targetDirOf))

function toggleExpand(setRef, dir) {
  const next = new Set(setRef.value)
  if (next.has(dir)) next.delete(dir)
  else next.add(dir)
  setRef.value = next
}

function expandAllDirs(flag) {
  if (!flag) {
    expandedSource.value = new Set([''])
    expandedTarget.value = new Set([''])
    return
  }
  expandedSource.value = new Set(sourceGroups.value.map((g) => g.dir))
  expandedTarget.value = new Set(targetGroups.value.map((g) => g.dir))
}

function isExpanded(setRef, dir) {
  if (searchQuery.value.trim() || quickFilter.value !== 'all') return true
  return setRef.value.has(dir)
}

function visibleEntries(dir, entries) {
  const lim = dirLimits.value[dir] || 200
  return entries.slice(0, lim)
}

function loadMore(dir) {
  dirLimits.value = { ...dirLimits.value, [dir]: (dirLimits.value[dir] || 200) + 200 }
}

function pushUndoSnapshot() {
  const snap = props.items.map((it) => ({
    uid: it._uid,
    target_subdir: it.target_subdir,
    proposed_name: it.proposed_name,
    selected: it.selected,
    _manual: !!it._manual
  }))
  undoStack.value.push(snap)
  if (undoStack.value.length > 20) undoStack.value.shift()
}

function undoLast() {
  const snap = undoStack.value.pop()
  if (!snap) return
  const byUid = new Map(snap.map((x) => [x.uid, x]))
  for (const it of props.items) {
    const prev = byUid.get(it._uid)
    if (prev) {
      it.target_subdir = prev.target_subdir
      it.proposed_name = prev.proposed_name
      it.selected = prev.selected
      it._manual = prev._manual
    }
  }
}

function onKeyDown(e) {
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'z' && !e.shiftKey) {
    const tag = (document.activeElement?.tagName || '').toLowerCase()
    if (tag === 'input' || tag === 'textarea') return
    if (undoStack.value.length > 0) {
      e.preventDefault()
      undoLast()
    }
  }
}

onMounted(() => window.addEventListener('keydown', onKeyDown))
onUnmounted(() => window.removeEventListener('keydown', onKeyDown))

function focusConflicts() {
  quickFilter.value = 'conflict'
  expandedTarget.value = new Set(targetGroups.value.map((g) => g.dir))
}

async function locateSource(entry) {
  const dir = sourceDirOf(entry.item)
  const next = new Set(expandedSource.value)
  next.add('')
  if (dir) {
    const parts = dir.split('/')
    for (let i = 1; i <= parts.length; i++) next.add(parts.slice(0, i).join('/'))
  }
  expandedSource.value = next
  const grp = sourceGroups.value.find((g) => g.dir === dir)
  if (grp) {
    const pos = grp.entries.findIndex((x) => x.key === entry.key)
    const lk = 'src:' + dir
    if (pos >= (dirLimits.value[lk] || 200)) {
      dirLimits.value = { ...dirLimits.value, [lk]: pos + 50 }
    }
  }
  highlightedKey.value = entry.key
  lastLocatedKey.value = entry.key
  if (window.innerWidth < 768) {
    mobilePane.value = 'source'
    showReturnBtn.value = true
  }
  await nextTick()
  const el = document.querySelector(`[data-src-key="${CSS.escape(entry.key)}"]`)
  if (el) el.scrollIntoView({ behavior: 'smooth', block: 'center' })
}

async function locateTarget(entry) {
  const dir = targetDirOf(entry.item)
  const next = new Set(expandedTarget.value)
  next.add('')
  if (dir) {
    const parts = dir.split('/')
    for (let i = 1; i <= parts.length; i++) next.add(parts.slice(0, i).join('/'))
  }
  expandedTarget.value = next
  const grp = targetGroups.value.find((g) => g.dir === dir)
  if (grp) {
    const pos = grp.entries.findIndex((x) => x.key === entry.key)
    const lk = 'dst:' + dir
    if (pos >= (dirLimits.value[lk] || 200)) {
      dirLimits.value = { ...dirLimits.value, [lk]: pos + 50 }
    }
  }
  highlightedTargetKey.value = entry.key
  if (window.innerWidth < 768) {
    mobilePane.value = 'target'
    showReturnBtn.value = false
  }
  await nextTick()
  const el = document.querySelector(`[data-dst-key="${CSS.escape(entry.key)}"]`)
  if (el) el.scrollIntoView({ behavior: 'smooth', block: 'center' })
  setTimeout(() => {
    if (highlightedTargetKey.value === entry.key) highlightedTargetKey.value = ''
  }, 3000)
}

async function returnToTargetPane() {
  mobilePane.value = 'target'
  showReturnBtn.value = false
  const k = lastLocatedKey.value
  if (!k) return
  highlightedTargetKey.value = k
  await nextTick()
  const el = document.querySelector(`[data-dst-key="${CSS.escape(k)}"]`)
  if (el) el.scrollIntoView({ behavior: 'smooth', block: 'center' })
  setTimeout(() => {
    if (highlightedTargetKey.value === k) highlightedTargetKey.value = ''
  }, 3000)
}

function addNewFolder() {
  const clean = newFolderInput.value.replace(/\\/g, '/').replace(/^\/+|\/+$/g, '').trim()
  if (!clean || clean.split('/').includes('..')) return
  if (!customDirs.value.includes(clean)) customDirs.value.push(clean)
  const next = new Set(expandedTarget.value)
  next.add(clean)
  expandedTarget.value = next
  newFolderInput.value = ''
  showNewFolderBox.value = false
}

function moveEntryToDir(key, destDir, recordUndo = true) {
  const cleanDest = String(destDir || '').replace(/^\/+|\/+$/g, '')
  const foundIdx = props.items.findIndex((it, idx) => itemKey(it, idx) === key)
  if (foundIdx < 0) return
  const it = props.items[foundIdx]
  if (it.is_dir && cleanDest) {
    const selfPath = targetDirOf(it) ? `${targetDirOf(it)}/${it.proposed_name}` : it.proposed_name
    if (cleanDest === selfPath || cleanDest.startsWith(selfPath + '/')) return
  }
  if (recordUndo) pushUndoSnapshot()
  it.target_subdir = cleanDest
  it._manual = true
  const next = new Set(expandedTarget.value)
  next.add(cleanDest)
  expandedTarget.value = next
}

function onDragStart(e, key) {
  draggingKey.value = key
  if (e.dataTransfer) {
    e.dataTransfer.effectAllowed = 'move'
    e.dataTransfer.setData('text/plain', key)
  }
}

function onDragLeaveDir(dir) {
  if (dragOverDir.value === dir) dragOverDir.value = null
}

function onDropDir(destDir) {
  if (draggingKey.value) {
    moveEntryToDir(draggingKey.value, destDir, true)
  }
  draggingKey.value = ''
  dragOverDir.value = null
}

function toggleCutSingle(key) {
  if (clipboardSet.value.has(key)) {
    clipboardKeys.value = clipboardKeys.value.filter((k) => k !== key)
  } else {
    clipboardKeys.value = [...clipboardKeys.value, key]
  }
}

function pasteInto(destDir) {
  if (!clipboardKeys.value.length) return
  pushUndoSnapshot()
  for (const k of clipboardKeys.value) {
    moveEntryToDir(k, destDir, false)
  }
  clipboardKeys.value = []
}

function onRenameFocus() {
  pushUndoSnapshot()
}

function confirmReset() {
  confirmResetOpen.value = false
  customDirs.value = []
  clipboardKeys.value = []
  undoStack.value = []
  quickFilter.value = 'all'
  emit('reset')
}
</script>

<template>
  <div class="space-y-3 pb-16 md:pb-4">
    <!-- Toolbar -->
    <div class="flex items-center justify-between gap-2 flex-wrap">
      <div class="flex items-center gap-2 flex-1 min-w-[200px]">
        <input v-model="searchQuery" placeholder="搜索文件名或目录..." class="flex-1 min-w-0 max-w-xs h-9 px-3 rounded-lg text-base md:text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
        <button class="shrink-0 h-9 px-3 rounded-lg border border-slate-200 dark:border-slate-700 text-xs font-semibold hover:bg-slate-100 dark:hover:bg-slate-800" @click="showNewFolderBox = !showNewFolderBox">+ 新建目录</button>
      </div>
      <div class="flex items-center gap-1.5 flex-wrap text-xs">
        <button class="h-8 px-2.5 rounded-lg border border-slate-200 dark:border-slate-700 font-semibold text-slate-600 dark:text-slate-300" @click="expandAllDirs(true)">全展开</button>
        <button class="h-8 px-2.5 rounded-lg border border-slate-200 dark:border-slate-700 font-semibold text-slate-600 dark:text-slate-300" @click="expandAllDirs(false)">全折叠</button>
        <button v-if="undoStack.length" class="h-8 px-2.5 rounded-lg border border-amber-300 dark:border-amber-700 text-amber-700 dark:text-amber-300 font-semibold" @click="undoLast">撤销 ({{ undoStack.length }})</button>
        <button class="h-8 px-2.5 rounded-lg border border-slate-200 dark:border-slate-700 font-semibold text-accent dark:text-blue-400" @click="emit('select-all', true)">全选有效</button>
        <button class="h-8 px-2.5 rounded-lg border border-slate-200 dark:border-slate-700 font-semibold text-slate-500" @click="emit('select-all', false)">清空勾选</button>
        <button class="h-8 px-2.5 rounded-lg border border-slate-200 dark:border-slate-700 font-semibold text-slate-500" @click="confirmResetOpen = true">重置方案</button>
      </div>
    </div>

    <!-- Quick Filter Pills -->
    <div class="flex items-center gap-1.5 flex-wrap text-xs">
      <button class="h-7 px-2.5 rounded-full font-semibold transition" :class="quickFilter === 'all' ? 'bg-accent text-white' : 'bg-slate-100 dark:bg-slate-800 text-slate-600 dark:text-slate-300'" @click="quickFilter = 'all'">
        全部 ({{ items.length }})
      </button>
      <button v-if="collisionKeys.size" class="h-7 px-2.5 rounded-full font-semibold transition" :class="quickFilter === 'conflict' ? 'bg-rose-600 text-white' : 'bg-rose-50 dark:bg-rose-950/50 text-rose-700 dark:text-rose-300'" @click="quickFilter = 'conflict'">
        重名冲突 ({{ collisionKeys.size }})
      </button>
      <button v-if="unmatchedCount" class="h-7 px-2.5 rounded-full font-semibold transition" :class="quickFilter === 'unmatched' ? 'bg-amber-600 text-white' : 'bg-amber-50 dark:bg-amber-950/50 text-amber-700 dark:text-amber-300'" @click="quickFilter = 'unmatched'">
        未匹配 ({{ unmatchedCount }})
      </button>
      <button v-if="manualCount" class="h-7 px-2.5 rounded-full font-semibold transition" :class="quickFilter === 'manual' ? 'bg-blue-600 text-white' : 'bg-blue-50 dark:bg-blue-950/50 text-blue-700 dark:text-blue-300'" @click="quickFilter = 'manual'">
        已微调 ({{ manualCount }})
      </button>
    </div>

    <!-- New Folder Inline Box -->
    <div v-if="showNewFolderBox" class="flex items-center gap-2 p-3 rounded-xl bg-slate-50 dark:bg-slate-800/60 border border-slate-200 dark:border-slate-700">
      <input v-model="newFolderInput" placeholder="输入新目录相对路径，例如 电影/2026" class="flex-1 min-w-0 h-9 px-3 rounded-lg text-base md:text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" @keyup.enter="addNewFolder" />
      <button class="shrink-0 h-9 px-3.5 rounded-lg bg-accent text-white text-xs font-semibold" @click="addNewFolder">创建</button>
    </div>

    <!-- Collision Warning (Clickable to Locate) -->
    <div v-if="collisionKeys.size" class="rounded-xl bg-rose-50 dark:bg-rose-950/40 border border-rose-200 dark:border-rose-800 px-3.5 py-2.5 flex items-center justify-between gap-2 flex-wrap text-xs text-rose-700 dark:text-rose-300 font-medium">
      <span>检测到 {{ collisionKeys.size }} 项目标路径重名冲突（已标红），请改名或移到不同目录后再执行。</span>
      <button class="shrink-0 px-2.5 py-1 rounded-lg bg-rose-600 text-white font-semibold" @click="focusConflicts">定位冲突项</button>
    </div>

    <!-- Mobile Sticky Pane Switcher -->
    <div class="md:hidden sticky top-0 z-20 -mx-1 px-1 py-1.5 bg-slate-100/95 dark:bg-slate-950/95 backdrop-blur">
      <div class="flex items-center gap-1.5">
        <div class="flex-1 grid grid-cols-2 gap-1 p-1 rounded-xl bg-slate-200/80 dark:bg-slate-800">
          <button class="h-9 rounded-lg text-xs font-semibold transition" :class="mobilePane === 'target' ? 'bg-white dark:bg-slate-900 shadow text-accent dark:text-blue-400' : 'text-slate-500'" @click="returnToTargetPane">新路径预览</button>
          <button class="h-9 rounded-lg text-xs font-semibold transition" :class="mobilePane === 'source' ? 'bg-white dark:bg-slate-900 shadow text-accent dark:text-blue-400' : 'text-slate-500'" @click="mobilePane = 'source'">原路径参照</button>
        </div>
        <button v-if="showReturnBtn && mobilePane === 'source'" class="shrink-0 h-11 px-3 rounded-xl bg-accent text-white text-xs font-semibold shadow" @click="returnToTargetPane">← 返回</button>
      </div>
    </div>

    <!-- Dual Pane Split View -->
    <div class="grid grid-cols-1 md:grid-cols-2 gap-3.5 items-start">
      <!-- LEFT PANE: Original 115 Tree (Read-Only Reference, Clickable to Reverse-Locate) -->
      <div :class="mobilePane === 'source' ? 'block' : 'hidden md:block'"
           class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 overflow-hidden">
        <div class="px-4 py-2.5 bg-slate-50 dark:bg-slate-800/60 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between text-xs font-bold text-slate-600 dark:text-slate-300">
          <span>原路径目录（点击可反向定位）</span>
          <span class="font-normal text-slate-400">{{ filteredEntries.length }} 项</span>
        </div>
        <div class="md:max-h-[65vh] md:overflow-y-auto divide-y divide-slate-100 dark:divide-slate-800/80">
          <div v-for="g in sourceGroups" :key="'src-' + g.dir">
            <button class="w-full py-2.5 pr-3.5 flex items-center justify-between gap-2 text-left text-xs font-semibold hover:bg-slate-50 dark:hover:bg-slate-800/50"
                    :style="{ paddingLeft: (14 + Math.min(g.depth, 5) * 14) + 'px' }"
                    @click="toggleExpand(expandedSource, g.dir)">
              <span class="truncate">
                <span class="inline-block w-4 text-slate-400">{{ isExpanded(expandedSource, g.dir) ? '▼' : '▶' }}</span>
                📁 {{ g.label }}
              </span>
              <span class="shrink-0 text-[11px] text-slate-400">{{ g.entries.length }}</span>
            </button>
            <div v-if="isExpanded(expandedSource, g.dir)" class="pl-5 pr-3 pb-2 space-y-1">
              <div v-for="e in visibleEntries('src:' + g.dir, g.entries)" :key="e.key"
                   :data-src-key="e.key"
                   @click="locateTarget(e)"
                   class="px-2.5 py-2 rounded-lg text-xs cursor-pointer transition-colors duration-300"
                   :class="highlightedKey === e.key ? 'bg-amber-200/90 dark:bg-amber-700/60 ring-2 ring-amber-400 font-semibold' : 'text-slate-600 dark:text-slate-300 hover:bg-slate-50 dark:hover:bg-slate-800/40'">
                <div class="break-all">{{ e.item.is_dir ? '📁' : '📄' }} {{ e.item.original_name }}</div>
                <div class="text-[11px] text-slate-400 truncate">→ {{ targetDirOf(e.item) ? targetDirOf(e.item) + '/' : '' }}{{ e.item.proposed_name }}</div>
              </div>
              <button v-if="g.entries.length > (dirLimits['src:' + g.dir] || 200)" class="text-xs text-accent font-semibold px-2 py-1.5" @click="loadMore('src:' + g.dir)">加载更多...</button>
            </div>
          </div>
        </div>
      </div>

      <!-- RIGHT PANE: Target Preview Tree (Interactive Drag Handle / Cut-Paste / Rename) -->
      <div :class="mobilePane === 'target' ? 'block' : 'hidden md:block'"
           class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 overflow-hidden">
        <div class="px-4 py-2.5 bg-blue-50/70 dark:bg-blue-950/30 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between text-xs font-bold text-accent dark:text-blue-300">
          <span>新路径预览（可改名 / 剪贴移动）</span>
          <span class="hidden md:inline font-normal text-slate-500">拖动左侧手柄可移入目录</span>
        </div>
        <div class="md:max-h-[65vh] md:overflow-y-auto divide-y divide-slate-100 dark:divide-slate-800/80">
          <div v-for="g in targetGroups" :key="'dst-' + g.dir"
               @dragover.prevent="dragOverDir = g.dir"
               @dragleave="onDragLeaveDir(g.dir)"
               @drop.prevent="onDropDir(g.dir)"
               :class="dragOverDir === g.dir ? 'bg-blue-50 dark:bg-blue-900/30 ring-2 ring-inset ring-accent' : ''">
            <div class="py-2 pr-3 flex items-center justify-between gap-2 text-xs font-semibold hover:bg-slate-50 dark:hover:bg-slate-800/50"
                 :style="{ paddingLeft: (14 + Math.min(g.depth, 5) * 14) + 'px' }">
              <button class="flex-1 min-w-0 text-left truncate py-1" @click="toggleExpand(expandedTarget, g.dir)">
                <span class="inline-block w-4 text-slate-400">{{ isExpanded(expandedTarget, g.dir) ? '▼' : '▶' }}</span>
                📁 {{ g.label }} <span class="font-normal text-slate-400">({{ g.entries.length }})</span>
              </button>
              <button v-if="clipboardKeys.length" class="shrink-0 h-8 md:h-6 px-3 md:px-2 rounded-lg bg-accent text-white text-xs md:text-[11px] font-semibold" @click="pasteInto(g.dir)">粘贴到此</button>
            </div>
            <div v-if="isExpanded(expandedTarget, g.dir)" class="pl-3.5 pr-3 pb-2.5 space-y-2">
              <div v-for="e in visibleEntries('dst:' + g.dir, g.entries)" :key="e.key"
                   :data-dst-key="e.key"
                   class="p-2.5 rounded-xl border transition space-y-1.5"
                   :class="[
                     collisionKeys.has(e.key) || (e.item.fid && failedSet.has(e.item.fid))
                       ? 'border-rose-400 bg-rose-50/70 dark:bg-rose-950/30'
                       : clipboardSet.has(e.key)
                         ? 'border-dashed border-2 border-blue-500 bg-blue-50/60 dark:bg-blue-950/30'
                         : highlightedTargetKey === e.key
                           ? 'border-amber-400 ring-2 ring-amber-400/70 bg-amber-50/50 dark:bg-amber-950/20'
                           : 'border-slate-200 dark:border-slate-800 bg-slate-50/50 dark:bg-slate-950/40',
                     !e.item.selected ? 'opacity-60' : ''
                   ]">
                <div class="flex items-center justify-between gap-2">
                  <div class="flex items-center gap-1.5 flex-wrap min-w-0">
                    <!-- Desktop Drag Handle -->
                    <span draggable="true"
                          @dragstart="onDragStart($event, e.key)"
                          @dragend="draggingKey = ''; dragOverDir = null"
                          title="按住拖动到目标目录"
                          class="hidden md:inline-flex items-center justify-center w-5 h-6 rounded cursor-grab active:cursor-grabbing text-slate-400 hover:bg-slate-200/70 dark:hover:bg-slate-800 select-none">⋮⋮</span>
                    <label class="inline-flex items-center justify-center w-7 h-7 md:w-5 md:h-5 -ml-1 cursor-pointer shrink-0">
                      <input type="checkbox" v-model="e.item.selected" :disabled="!e.item.fid" class="w-4 h-4 accent-blue-600 disabled:opacity-40" />
                    </label>
                    <span class="px-1.5 py-0.5 rounded text-[10px] font-semibold bg-slate-200/70 dark:bg-slate-800 text-slate-600 dark:text-slate-300">{{ bundleLabels[e.item.bundle_kind] || e.item.bundle_kind }}</span>
                    <span v-if="e.item.atomic" class="px-1.5 py-0.5 rounded text-[10px] font-semibold bg-amber-100 text-amber-700 dark:bg-amber-900/40 dark:text-amber-300">整目录移动</span>
                    <span v-if="!e.item.fid" class="px-1.5 py-0.5 rounded text-[10px] font-semibold bg-rose-100 text-rose-700 dark:bg-rose-900/40 dark:text-rose-300">未匹配文件</span>
                    <span v-if="e.item.fid && failedSet.has(e.item.fid)" class="px-1.5 py-0.5 rounded text-[10px] font-semibold bg-rose-600 text-white">上次失败</span>
                    <span v-if="e.item._manual" class="px-1.5 py-0.5 rounded text-[10px] font-semibold bg-blue-100 text-blue-700 dark:bg-blue-900/40 dark:text-blue-300">已微调</span>
                  </div>
                  <div class="flex items-center gap-1.5 shrink-0">
                    <button class="h-8 md:h-6 px-3 md:px-2 rounded-lg md:rounded-md border border-slate-200 dark:border-slate-700 text-xs md:text-[11px] font-semibold text-slate-600 dark:text-slate-300 hover:border-accent hover:text-accent" title="在原路径目录中定位" @click="locateSource(e)">定位</button>
                    <button class="h-8 md:h-6 px-3 md:px-2 rounded-lg md:rounded-md border text-xs md:text-[11px] font-semibold transition"
                            :class="clipboardSet.has(e.key) ? 'border-blue-500 bg-blue-600 text-white' : 'border-slate-200 dark:border-slate-700 text-slate-600 dark:text-slate-300 hover:border-accent hover:text-accent'"
                            @click="toggleCutSingle(e.key)">
                      {{ clipboardSet.has(e.key) ? '已剪贴' : '剪贴' }}
                    </button>
                  </div>
                </div>
                <input v-model="e.item.proposed_name" @focus="onRenameFocus" @change="e.item._manual = true" class="w-full h-9 px-2.5 rounded-lg text-base md:text-xs font-mono border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900" />
                <div class="flex items-center justify-between gap-2 text-[11px] text-slate-400">
                  <span class="truncate select-text">原：{{ e.item.original_path || e.item.original_name }}</span>
                  <button v-if="e.item.extract_route === 'cloud_115' && e.item.pickcode" :disabled="!!extractingPickcode" class="shrink-0 h-7 md:h-6 px-2.5 md:px-2 rounded bg-indigo-50 dark:bg-indigo-900/30 text-indigo-600 dark:text-indigo-300 font-semibold disabled:opacity-50" @click="emit('extract', e.item)">
                    {{ extractingPickcode === e.item.pickcode ? '解压中...' : '云解压' }}
                  </button>
                </div>
                <div v-if="e.item.reason" class="text-[11px] leading-snug px-2 py-1 rounded-lg"
                     :class="!e.item.fid ? 'bg-rose-50 dark:bg-rose-950/40 text-rose-700 dark:text-rose-300' : 'bg-amber-50/70 dark:bg-amber-950/30 text-amber-700 dark:text-amber-300'">
                  {{ e.item.reason }}
                </div>
              </div>
              <button v-if="g.entries.length > (dirLimits['dst:' + g.dir] || 200)" class="text-xs text-accent font-semibold px-2 py-1.5" @click="loadMore('dst:' + g.dir)">加载更多...</button>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- Sticky Bottom Clipboard Bar (Always visible when cutting items) -->
    <div v-if="clipboardKeys.length" class="fixed bottom-[calc(4.4rem+env(safe-area-inset-bottom))] md:bottom-5 inset-x-4 md:left-1/2 md:-translate-x-1/2 md:inset-x-auto md:min-w-[420px] z-40 rounded-2xl bg-blue-600 text-white px-4 py-2.5 flex items-center justify-between gap-3 text-xs shadow-2xl">
      <span>已剪贴 <strong>{{ clipboardKeys.length }}</strong> 项 — 点目标目录旁的「粘贴到此」移动</span>
      <button class="shrink-0 px-2.5 py-1 rounded-lg bg-white/20 hover:bg-white/30 font-semibold" @click="clipboardKeys = []">取消</button>
    </div>

    <!-- Confirm Reset Modal -->
    <div v-if="confirmResetOpen" class="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/50 backdrop-blur-sm p-4" @click.self="confirmResetOpen = false">
      <div class="w-full max-w-xs rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-5 space-y-4 shadow-2xl">
        <h3 class="font-bold text-base">确认重置当前方案？</h3>
        <p class="text-xs text-slate-500 leading-relaxed">将清空本次所有的手工改名、移动和新建目录调整，恢复到刚扫描/导入时的状态。</p>
        <div class="flex justify-end gap-2">
          <button class="h-9 px-3.5 rounded-lg border border-slate-200 dark:border-slate-700 text-xs font-semibold" @click="confirmResetOpen = false">取消</button>
          <button class="h-9 px-4 rounded-lg bg-rose-600 text-white text-xs font-semibold" @click="confirmReset">确认重置</button>
        </div>
      </div>
    </div>
  </div>
</template>
