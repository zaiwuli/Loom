<script setup>
import { ref, computed, nextTick } from 'vue'

const props = defineProps({
  items: { type: Array, required: true },
  bundleLabels: { type: Object, required: true },
  extractingPickcode: { type: String, default: '' }
})
const emit = defineEmits(['reset', 'extract', 'select-all'])

const mobilePane = ref('target') // target | source
const searchQuery = ref('')
const expandedSource = ref(new Set(['']))
const expandedTarget = ref(new Set(['']))
const highlightedKey = ref('')
const showReturnBtn = ref(false)
const clipboardKeys = ref([])
const draggingKey = ref('')
const dragOverDir = ref(null)
const customDirs = ref([])
const newFolderInput = ref('')
const showNewFolderBox = ref(false)
const dirLimits = ref({})

function itemKey(it, idx) {
  return it._uid || it.fid || it.original_path || `${it.original_name}_${idx}`
}

function sourceDirOf(it) {
  const p = String(it.original_path || it.original_name || '').replace(/^\/+/, '')
  const i = p.lastIndexOf('/')
  return i >= 0 ? p.slice(0, i) : ''
}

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
  list.forEach((it, idx) => {
    const d = ensureDir(dirGetter(it))
    map.get(d).push({ item: it, idx, key: itemKey(it, idx) })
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

function targetDirOf(it) {
  return String(it.target_subdir || '').replace(/^\/+|\/+$/g, '')
}

const filteredItems = computed(() => {
  const q = searchQuery.value.trim().toLowerCase()
  if (!q) return props.items
  return props.items.filter((it) =>
    (it.original_name || '').toLowerCase().includes(q) ||
    (it.proposed_name || '').toLowerCase().includes(q) ||
    (it.target_subdir || '').toLowerCase().includes(q) ||
    (it.original_path || '').toLowerCase().includes(q)
  )
})

const sourceGroups = computed(() => buildGroups(filteredItems.value, sourceDirOf))
const targetGroups = computed(() => buildGroups(filteredItems.value, targetDirOf))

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

defineExpose({
  collisionCount: computed(() => collisionKeys.value.size)
})

function toggleExpand(setRef, dir) {
  const next = new Set(setRef.value)
  if (next.has(dir)) next.delete(dir)
  else next.add(dir)
  setRef.value = next
}

function isExpanded(setRef, dir) {
  if (searchQuery.value.trim()) return true
  return setRef.value.has(dir)
}

function visibleEntries(dir, entries) {
  const lim = dirLimits.value[dir] || 200
  return entries.slice(0, lim)
}

function loadMore(dir) {
  dirLimits.value = { ...dirLimits.value, [dir]: (dirLimits.value[dir] || 200) + 200 }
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
  if (window.innerWidth < 768) {
    mobilePane.value = 'source'
    showReturnBtn.value = true
  }
  await nextTick()
  const el = document.querySelector(`[data-src-key="${CSS.escape(entry.key)}"]`)
  if (el) el.scrollIntoView({ behavior: 'smooth', block: 'center' })
  setTimeout(() => {
    if (highlightedKey.value === entry.key) highlightedKey.value = ''
  }, 1800)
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

function moveEntryToDir(key, destDir) {
  const cleanDest = String(destDir || '').replace(/^\/+|\/+$/g, '')
  const foundIdx = props.items.findIndex((it, idx) => itemKey(it, idx) === key)
  if (foundIdx < 0) return
  const it = props.items[foundIdx]
  // Prevent dragging a folder into itself or its own descendant path.
  if (it.is_dir && cleanDest) {
    const selfPath = targetDirOf(it) ? `${targetDirOf(it)}/${it.proposed_name}` : it.proposed_name
    if (cleanDest === selfPath || cleanDest.startsWith(selfPath + '/')) return
  }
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

function onDropDir(destDir) {
  if (draggingKey.value) {
    moveEntryToDir(draggingKey.value, destDir)
  }
  draggingKey.value = ''
  dragOverDir.value = null
}

function cutSelected() {
  const keys = []
  props.items.forEach((it, idx) => {
    if (it.selected) keys.push(itemKey(it, idx))
  })
  clipboardKeys.value = keys
}

function cutSingle(key) {
  clipboardKeys.value = [key]
}

function pasteInto(destDir) {
  for (const k of clipboardKeys.value) {
    moveEntryToDir(k, destDir)
  }
  clipboardKeys.value = []
}
</script>

<template>
  <div class="space-y-3">
    <!-- Toolbar -->
    <div class="flex items-center justify-between gap-2 flex-wrap">
      <div class="flex items-center gap-2 flex-1 min-w-[200px]">
        <input v-model="searchQuery" placeholder="搜索文件名或目录..." class="flex-1 min-w-0 max-w-xs h-9 px-3 rounded-lg text-base md:text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
        <button class="shrink-0 h-9 px-3 rounded-lg border border-slate-200 dark:border-slate-700 text-xs font-semibold hover:bg-slate-100 dark:hover:bg-slate-800" @click="showNewFolderBox = !showNewFolderBox">+ 新建目录</button>
      </div>
      <div class="flex items-center gap-2 flex-wrap text-xs">
        <button class="h-8 px-2.5 rounded-lg border border-slate-200 dark:border-slate-700 font-semibold" @click="cutSelected">剪贴已选</button>
        <button class="h-8 px-2.5 rounded-lg border border-slate-200 dark:border-slate-700 font-semibold text-accent dark:text-blue-400" @click="emit('select-all', true)">全选</button>
        <button class="h-8 px-2.5 rounded-lg border border-slate-200 dark:border-slate-700 font-semibold text-slate-500" @click="emit('select-all', false)">清空勾选</button>
        <button class="h-8 px-2.5 rounded-lg border border-slate-200 dark:border-slate-700 font-semibold text-slate-500" @click="customDirs = []; clipboardKeys = []; emit('reset')">重置方案</button>
      </div>
    </div>

    <!-- New Folder Inline Box -->
    <div v-if="showNewFolderBox" class="flex items-center gap-2 p-3 rounded-xl bg-slate-50 dark:bg-slate-800/60 border border-slate-200 dark:border-slate-700">
      <input v-model="newFolderInput" placeholder="输入新目录相对路径，例如 电影/2026" class="flex-1 min-w-0 h-9 px-3 rounded-lg text-base md:text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" @keyup.enter="addNewFolder" />
      <button class="shrink-0 h-9 px-3.5 rounded-lg bg-accent text-white text-xs font-semibold" @click="addNewFolder">创建</button>
    </div>

    <!-- Collision Warning -->
    <div v-if="collisionKeys.size" class="rounded-xl bg-rose-50 dark:bg-rose-950/40 border border-rose-200 dark:border-rose-800 px-3.5 py-2.5 text-xs text-rose-700 dark:text-rose-300 font-medium">
      检测到 {{ collisionKeys.size }} 项目标路径重名冲突（已标红），请改名或挪到不同目录后再执行。
    </div>

    <!-- Clipboard Banner -->
    <div v-if="clipboardKeys.length" class="rounded-xl bg-blue-50 dark:bg-blue-950/40 border border-blue-200 dark:border-blue-800 px-3.5 py-2 flex items-center justify-between gap-2 text-xs text-blue-700 dark:text-blue-300">
      <span>已剪贴 <strong>{{ clipboardKeys.length }}</strong> 项 — 点击右栏任意文件夹旁的「粘贴到此」完成移动</span>
      <button class="font-semibold hover:underline" @click="clipboardKeys = []">取消剪贴</button>
    </div>

    <!-- Mobile Pane Switcher -->
    <div class="md:hidden grid grid-cols-2 gap-1.5 p-1 rounded-xl bg-slate-200/70 dark:bg-slate-800">
      <button class="h-9 rounded-lg text-xs font-semibold transition" :class="mobilePane === 'target' ? 'bg-white dark:bg-slate-900 shadow text-accent dark:text-blue-400' : 'text-slate-500'" @click="mobilePane = 'target'; showReturnBtn = false">新路径预览（可微调）</button>
      <button class="h-9 rounded-lg text-xs font-semibold transition" :class="mobilePane === 'source' ? 'bg-white dark:bg-slate-900 shadow text-accent dark:text-blue-400' : 'text-slate-500'" @click="mobilePane = 'source'">原路径目录（参照）</button>
    </div>

    <!-- Dual Pane Split View -->
    <div class="grid grid-cols-1 md:grid-cols-2 gap-3.5 items-start">
      <!-- LEFT PANE: Original 115 Tree (Read-Only Reference) -->
      <div :class="mobilePane === 'source' ? 'block' : 'hidden md:block'"
           class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 overflow-hidden">
        <div class="px-4 py-2.5 bg-slate-50 dark:bg-slate-800/60 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between text-xs font-bold text-slate-600 dark:text-slate-300">
          <span>原路径目录（整理前）</span>
          <span class="font-normal text-slate-400">{{ filteredItems.length }} 项</span>
        </div>
        <div class="max-h-[65vh] overflow-y-auto divide-y divide-slate-100 dark:divide-slate-800/80">
          <div v-for="g in sourceGroups" :key="'src-' + g.dir">
            <button class="w-full px-3.5 py-2 flex items-center justify-between gap-2 text-left text-xs font-semibold hover:bg-slate-50 dark:hover:bg-slate-800/50" @click="toggleExpand(expandedSource, g.dir)">
              <span class="truncate">
                <span class="inline-block w-4 text-slate-400">{{ isExpanded(expandedSource, g.dir) ? '▼' : '▶' }}</span>
                📁 {{ g.label }}
              </span>
              <span class="shrink-0 text-[11px] text-slate-400">{{ g.entries.length }}</span>
            </button>
            <div v-if="isExpanded(expandedSource, g.dir)" class="pl-5 pr-3 pb-2 space-y-1">
              <div v-for="e in visibleEntries('src:' + g.dir, g.entries)" :key="e.key"
                   :data-src-key="e.key"
                   class="px-2.5 py-1.5 rounded-lg text-xs transition-colors duration-300"
                   :class="highlightedKey === e.key ? 'bg-amber-200/90 dark:bg-amber-700/60 ring-2 ring-amber-400 font-semibold' : 'text-slate-600 dark:text-slate-300 hover:bg-slate-50 dark:hover:bg-slate-800/40'">
                <div class="break-all">{{ e.item.is_dir ? '📁' : '📄' }} {{ e.item.original_name }}</div>
                <div class="text-[11px] text-slate-400 truncate">→ {{ targetDirOf(e.item) ? targetDirOf(e.item) + '/' : '' }}{{ e.item.proposed_name }}</div>
              </div>
              <button v-if="g.entries.length > (dirLimits['src:' + g.dir] || 200)" class="text-xs text-accent font-semibold px-2 py-1" @click="loadMore('src:' + g.dir)">加载更多...</button>
            </div>
          </div>
        </div>
      </div>

      <!-- RIGHT PANE: Target Preview Tree (Interactive Drag / Cut-Paste / Rename) -->
      <div :class="mobilePane === 'target' ? 'block' : 'hidden md:block'"
           class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 overflow-hidden">
        <div class="px-4 py-2.5 bg-blue-50/70 dark:bg-blue-950/30 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between text-xs font-bold text-accent dark:text-blue-300">
          <span>新路径预览（可拖拽 / 剪贴微调）</span>
          <span class="font-normal text-slate-500">支持拖入目录</span>
        </div>
        <div class="max-h-[65vh] overflow-y-auto divide-y divide-slate-100 dark:divide-slate-800/80">
          <div v-for="g in targetGroups" :key="'dst-' + g.dir"
               @dragover.prevent="dragOverDir = g.dir"
               @dragleave="if (dragOverDir === g.dir) dragOverDir = null"
               @drop.prevent="onDropDir(g.dir)"
               :class="dragOverDir === g.dir ? 'bg-blue-50 dark:bg-blue-900/30 ring-2 ring-inset ring-accent' : ''">
            <div class="px-3.5 py-2 flex items-center justify-between gap-2 text-xs font-semibold hover:bg-slate-50 dark:hover:bg-slate-800/50">
              <button class="flex-1 min-w-0 text-left truncate" @click="toggleExpand(expandedTarget, g.dir)">
                <span class="inline-block w-4 text-slate-400">{{ isExpanded(expandedTarget, g.dir) ? '▼' : '▶' }}</span>
                📁 {{ g.label }} <span class="font-normal text-slate-400">({{ g.entries.length }})</span>
              </button>
              <button v-if="clipboardKeys.length" class="shrink-0 px-2 py-0.5 rounded bg-accent text-white text-[11px] font-semibold" @click="pasteInto(g.dir)">粘贴到此</button>
            </div>
            <div v-if="isExpanded(expandedTarget, g.dir)" class="pl-4 pr-3 pb-2.5 space-y-2">
              <div v-for="e in visibleEntries('dst:' + g.dir, g.entries)" :key="e.key"
                   draggable="true"
                   @dragstart="onDragStart($event, e.key)"
                   @dragend="draggingKey = ''; dragOverDir = null"
                   class="p-2.5 rounded-xl border transition space-y-1.5"
                   :class="[
                     collisionKeys.has(e.key) ? 'border-rose-400 bg-rose-50/70 dark:bg-rose-950/30' : 'border-slate-200 dark:border-slate-800 bg-slate-50/50 dark:bg-slate-950/40',
                     !e.item.selected ? 'opacity-50' : ''
                   ]">
                <div class="flex items-center justify-between gap-2">
                  <div class="flex items-center gap-1.5 flex-wrap min-w-0">
                    <input type="checkbox" v-model="e.item.selected" class="w-4 h-4 accent-blue-600 shrink-0" />
                    <span class="px-1.5 py-0.5 rounded text-[10px] font-semibold bg-slate-200/70 dark:bg-slate-800 text-slate-600 dark:text-slate-300">{{ bundleLabels[e.item.bundle_kind] || e.item.bundle_kind }}</span>
                    <span v-if="e.item.atomic" class="px-1.5 py-0.5 rounded text-[10px] font-semibold bg-amber-100 text-amber-700 dark:bg-amber-900/40 dark:text-amber-300">原子保护</span>
                    <span v-if="e.item._manual" class="px-1.5 py-0.5 rounded text-[10px] font-semibold bg-blue-100 text-blue-700 dark:bg-blue-900/40 dark:text-blue-300">已调整</span>
                  </div>
                  <div class="flex items-center gap-1 shrink-0">
                    <button class="px-2 py-0.5 rounded-md border border-slate-200 dark:border-slate-700 text-[11px] font-semibold text-slate-600 dark:text-slate-300 hover:border-accent hover:text-accent" title="在左栏定位原始位置" @click="locateSource(e)">定位</button>
                    <button class="px-2 py-0.5 rounded-md border border-slate-200 dark:border-slate-700 text-[11px] font-semibold text-slate-600 dark:text-slate-300 hover:border-accent hover:text-accent" @click="cutSingle(e.key)">剪贴</button>
                  </div>
                </div>
                <input v-model="e.item.proposed_name" draggable="false" @dragstart.stop.prevent @change="e.item._manual = true" class="w-full h-9 px-2.5 rounded-lg text-base md:text-xs font-mono border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900" />
                <div class="flex items-center justify-between gap-2 text-[11px] text-slate-400">
                  <span class="truncate">原：{{ e.item.original_path || e.item.original_name }}</span>
                  <button v-if="e.item.extract_route === 'cloud_115' && e.item.pickcode" :disabled="!!extractingPickcode" class="shrink-0 px-2 py-0.5 rounded bg-indigo-50 dark:bg-indigo-900/30 text-indigo-600 dark:text-indigo-300 font-semibold disabled:opacity-50" @click="emit('extract', e.item)">
                    {{ extractingPickcode === e.item.pickcode ? '解压中...' : '云解压' }}
                  </button>
                </div>
              </div>
              <button v-if="g.entries.length > (dirLimits['dst:' + g.dir] || 200)" class="text-xs text-accent font-semibold px-2 py-1" @click="loadMore('dst:' + g.dir)">加载更多...</button>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- Mobile Return Button after Locating -->
    <div v-if="showReturnBtn && mobilePane === 'source'" class="md:hidden fixed bottom-[calc(4.8rem+env(safe-area-inset-bottom))] left-1/2 -translate-x-1/2 z-40">
      <button class="px-4 py-2 rounded-full bg-accent text-white text-xs font-semibold shadow-lg" @click="mobilePane = 'target'; showReturnBtn = false">← 返回新路径预览</button>
    </div>
  </div>
</template>
