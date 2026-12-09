<script setup>
import { ref, computed, watch, nextTick, onMounted, onUnmounted, onActivated, onDeactivated } from 'vue'
import PluginIcon from './PluginIcon.vue'
import { buildCategoryOptions, applyCategoryToItem } from '../utils/categoryTarget'

const props = defineProps({
  items: { type: Array, required: true },
  categories: { type: Array, default: () => [] },
  bundleLabels: { type: Object, required: true },
  extractingPickcode: { type: String, default: '' },
  failedIds: { type: Array, default: () => [] },
  viewMode: { type: String, default: '' }
})
const emit = defineEmits(['reset', 'extract', 'local-extract', 'select-all', 'update:viewMode'])

const mobilePane = ref('target') // target | source
const searchQuery = ref('')
const quickFilter = ref('all') // all | conflict | unmatched | manual | review | trash
const srcView = ref('list') // list | grid
const dstView = ref('list') // list | grid
const srcDir = ref('')
const dstDir = ref('')
const editingKey = ref('')
const editingDraft = ref('')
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
const undoStack = ref([])
const confirmResetOpen = ref(false)
const showBatchBar = ref(false)
const categoryModalItems = ref([])
const categoryOptions = computed(() => buildCategoryOptions(props.categories))

function openCategoryModal(list) {
  if (!list || !list.length) return
  categoryModalItems.value = list
}

function applyQuickCategory(catOpt, subFolder = '') {
  if (!categoryModalItems.value.length || !catOpt) return
  pushUndoSnapshot()
  for (const it of categoryModalItems.value) {
    applyCategoryToItem(it, catOpt, subFolder)
  }
  categoryModalItems.value = []
}
const batchDirInput = ref('')
const batchYMInput = ref('')

function onResetKeydown(e) {
  if (e.key === 'Escape' && confirmResetOpen.value) {
    e.stopImmediatePropagation()
    confirmResetOpen.value = false
  }
}
watch(confirmResetOpen, (v) => {
  if (v) window.addEventListener('keydown', onResetKeydown, true)
  else window.removeEventListener('keydown', onResetKeydown, true)
})

try {
  const sv = props.viewMode || localStorage.getItem('loom_wb_dst_view')
  if (sv === 'list' || sv === 'grid') {
    dstView.value = sv
    srcView.value = sv
  }
} catch {}

watch(
  () => props.viewMode,
  (v) => {
    if (v === 'list' || v === 'grid') {
      srcView.value = v
      dstView.value = v
    }
  }
)

function setDstView(v) {
  dstView.value = v
  emit('update:viewMode', v)
  try {
    localStorage.setItem('loom_wb_dst_view', v)
  } catch {}
}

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

function parentOf(dir) {
  if (!dir) return ''
  const i = dir.lastIndexOf('/')
  return i >= 0 ? dir.slice(0, i) : ''
}

function extOf(name, isDir) {
  if (isDir) return 'DIR'
  const s = String(name || '')
  const i = s.lastIndexOf('.')
  if (i <= 0 || i === s.length - 1) return 'FILE'
  return s.slice(i + 1, i + 5).toUpperCase()
}

function fileIconName(it) {
  if (it.is_dir) return 'folder'
  const k = it.bundle_kind || ''
  if (k === 'single_video' || k === 'multi_video' || k === 'optical_disc') return 'film'
  if (k === 'gallery' || k === 'photo_set') return 'image'
  if (k === 'archive') return 'box'
  return 'file'
}

function fileIconColor(it) {
  if (it.is_dir) return 'text-amber-600 dark:text-amber-400'
  const k = it.bundle_kind || ''
  if (k === 'single_video' || k === 'multi_video' || k === 'optical_disc') return 'text-accent'
  if (k === 'gallery' || k === 'photo_set') return 'text-emerald-600 dark:text-emerald-400'
  if (k === 'archive') return 'text-sky-600 dark:text-sky-400'
  return 'text-ink-muted'
}

const failedSet = computed(() => new Set(props.failedIds || []))
const clipboardSet = computed(() => new Set(clipboardKeys.value))

const collisionKeys = computed(() => {
  const seen = new Map()
  const bad = new Set()
  props.items.forEach((it, idx) => {
    if (!it.selected || it.action_type === 'trash') return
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

const unmatchedCount = computed(() => props.items.filter((it) => !it.fid && !it.deferred_fid).length)
const manualCount = computed(() => props.items.filter((it) => it._manual).length)
const reviewCount = computed(() => props.items.filter((it) => it.review_required).length)
const trashCount = computed(() => props.items.filter((it) => it.action_type === 'trash').length)
const isFlatFilter = computed(() => !!searchQuery.value.trim() || quickFilter.value !== 'all')

watch(collisionKeys, (s) => { if (quickFilter.value === 'conflict' && s.size === 0) quickFilter.value = 'all' })
watch(unmatchedCount, (n) => { if (quickFilter.value === 'unmatched' && n === 0) quickFilter.value = 'all' })
watch(manualCount, (n) => { if (quickFilter.value === 'manual' && n === 0) quickFilter.value = 'all' })
watch(reviewCount, (n) => { if (quickFilter.value === 'review' && n === 0) quickFilter.value = 'all' })
watch(trashCount, (n) => { if (quickFilter.value === 'trash' && n === 0) quickFilter.value = 'all' })

defineExpose({
  collisionCount: computed(() => collisionKeys.value.size),
  unmatchedCount,
  resolveConflictsAuto
})

const filteredEntries = computed(() => {
  const q = searchQuery.value.trim().toLowerCase()
  const f = quickFilter.value
  const out = []
  props.items.forEach((it, idx) => {
    const key = itemKey(it, idx)
    if (f === 'conflict' && !collisionKeys.value.has(key)) return
    if (f === 'unmatched' && (it.fid || it.deferred_fid)) return
    if (f === 'manual' && !it._manual) return
    if (f === 'review' && !it.review_required) return
    if (f === 'trash' && it.action_type !== 'trash') return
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

function buildOpenListView(entries, curDir, dirGetter, includeCustom) {
  if (isFlatFilter.value) {
    return { folders: [], files: entries }
  }
  const folderMap = new Map()
  const files = []
  const addFolderSegment = (fullDir, hasConflict) => {
    if (!fullDir) return
    if (!curDir || fullDir.startsWith(curDir + '/')) {
      const rest = curDir ? fullDir.slice(curDir.length + 1) : fullDir
      const seg = rest.split('/')[0]
      if (!seg) return
      const childPath = curDir ? `${curDir}/${seg}` : seg
      if (!folderMap.has(childPath)) {
        folderMap.set(childPath, { name: seg, path: childPath, count: 0, conflicts: 0 })
      }
      const rec = folderMap.get(childPath)
      if (hasConflict !== null) {
        rec.count++
        if (hasConflict) rec.conflicts++
      }
    }
  }
  if (includeCustom) {
    for (const d of customDirs.value) addFolderSegment(d, null)
  }
  for (const e of entries) {
    const d = dirGetter(e.item)
    if (d === curDir) {
      files.push(e)
    } else {
      addFolderSegment(d, collisionKeys.value.has(e.key))
    }
  }
  const folders = Array.from(folderMap.values()).sort((a, b) => a.name.localeCompare(b.name, 'zh-CN'))
  const dedupFiles = files.filter((e) => {
    if (!e.item.is_dir) return true
    const nm = e.item.proposed_name || e.item.original_name || ''
    const childPath = curDir ? `${curDir}/${nm}` : nm
    return !folderMap.has(childPath)
  })
  return { folders, files: dedupFiles }
}

const srcViewData = computed(() => buildOpenListView(filteredEntries.value, srcDir.value, sourceDirOf, false))
const dstViewData = computed(() => buildOpenListView(filteredEntries.value, dstDir.value, targetDirOf, true))
const srcCrumbs = computed(() => (srcDir.value ? srcDir.value.split('/') : []))
const dstCrumbs = computed(() => (dstDir.value ? dstDir.value.split('/') : []))

function crumbPath(crumbs, idx) {
  return crumbs.slice(0, idx + 1).join('/')
}

function pushUndoSnapshot() {
  const snap = props.items.map((it) => ({
    uid: it._uid,
    target_subdir: it.target_subdir,
    proposed_name: it.proposed_name,
    action_type: it.action_type,
    review_required: !!it.review_required,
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
      it.action_type = prev.action_type
      it.review_required = prev.review_required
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

function bindShortcuts() {
  window.addEventListener('keydown', onKeyDown)
}
function unbindShortcuts() {
  window.removeEventListener('keydown', onKeyDown)
  window.removeEventListener('keydown', onResetKeydown, true)
}
onMounted(bindShortcuts)
onActivated(bindShortcuts)
onDeactivated(unbindShortcuts)
onUnmounted(unbindShortcuts)

function focusConflicts() {
  quickFilter.value = 'conflict'
}

async function locateSource(entry) {
  srcDir.value = sourceDirOf(entry.item)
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
  dstDir.value = targetDirOf(entry.item)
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
  const seg = newFolderInput.value.replace(/\\/g, '/').replace(/^\/+|\/+$/g, '').trim()
  if (!seg || seg.split('/').includes('..')) return
  const full = dstDir.value ? `${dstDir.value}/${seg}` : seg
  if (!customDirs.value.includes(full)) customDirs.value.push(full)
  searchQuery.value = ''
  quickFilter.value = 'all'
  dstDir.value = full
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
}

function onDragStart(e, key) {
  draggingKey.value = key
  if (e.dataTransfer) {
    e.dataTransfer.effectAllowed = 'move'
    e.dataTransfer.setData('text/plain', key)
  }
}

function onDragLeaveDir(e, dir) {
  if (e && e.currentTarget && e.relatedTarget && e.currentTarget.contains(e.relatedTarget)) return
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

async function startRename(key, currentName = '') {
  editingKey.value = key
  editingDraft.value = currentName
  await nextTick()
  const inp = document.querySelector(`[data-rename-input="${CSS.escape(key)}"]`)
  if (inp) {
    inp.focus()
    inp.select()
  }
}

function finishRename(item) {
  if (!editingKey.value) return
  const next = String(editingDraft.value || '').trim()
  editingKey.value = ''
  if (next && next !== item.proposed_name && !next.includes('/') && !next.includes('\\') && next !== '..') {
    pushUndoSnapshot()
    item.proposed_name = next
    item._manual = true
  }
}

function cancelRename() {
  editingKey.value = ''
  editingDraft.value = ''
}

const selectableFiltered = computed(() =>
  filteredEntries.value.filter((e) => (e.item.fid || e.item.deferred_fid) && !e.item.locked)
)
const allFilteredSelected = computed(() => selectableFiltered.value.length > 0 && selectableFiltered.value.every((e) => e.item.selected))
const selectedItems = computed(() => selectableFiltered.value.filter((e) => e.item.selected).map((e) => e.item))

function toggleSelectFiltered(e) {
  const checked = !!e.target.checked
  for (const ent of selectableFiltered.value) {
    ent.item.selected = checked
  }
}

function resolveConflictsAuto() {
  if (collisionKeys.value.size === 0) return
  pushUndoSnapshot()
  const used = new Set()
  for (const it of props.items) {
    if (!it.selected || it.action_type === 'trash') continue
    const dir = targetDirOf(it).toLowerCase()
    const baseName = (it.proposed_name || it.original_name || '').trim()
    let candidate = baseName
    let key = `${dir}::${candidate.toLowerCase()}`
    if (used.has(key)) {
      const dot = !it.is_dir ? baseName.lastIndexOf('.') : -1
      const stem = dot > 0 ? baseName.slice(0, dot) : baseName
      const ext = dot > 0 ? baseName.slice(dot) : ''
      let seq = 2
      while (used.has(`${dir}::${`${stem}_${seq}${ext}`.toLowerCase()}`)) seq++
      candidate = `${stem}_${seq}${ext}`
      it.proposed_name = candidate
      it._manual = true
      key = `${dir}::${candidate.toLowerCase()}`
    }
    used.add(key)
  }
}

function applyBatchDir() {
  const dir = batchDirInput.value.replace(/\\/g, '/').replace(/^\/+|\/+$/g, '').trim()
  if (!dir || dir.split('/').includes('..') || !selectedItems.value.length) return
  pushUndoSnapshot()
  for (const it of selectedItems.value) {
    it.target_subdir = dir
    if (it.action_type === 'trash') it.action_type = 'move'
    it._manual = true
  }
  batchDirInput.value = ''
}

function applyBatchYM() {
  const ym = batchYMInput.value.trim()
  if (!/^\d{4}-\d{2}$/.test(ym) || !selectedItems.value.length) return
  const yr = ym.slice(0, 4)
  pushUndoSnapshot()
  for (const it of selectedItems.value) {
    const base =
      it.category && it.category !== '默认归档' && it.category !== '待清理' && it.category !== '待删除'
        ? it.category
        : '默认归档'
    it.target_subdir = `${base}/${yr}年/${ym}`
    it.action_type = 'move'
    it.review_required = false
    it._manual = true
  }
  batchYMInput.value = ''
}

function applyBatchAction(act) {
  if (!selectedItems.value.length) return
  pushUndoSnapshot()
  for (const it of selectedItems.value) {
    it.action_type = act
    if (act === 'trash') it.target_subdir = '待清理'
    it._manual = true
  }
}

function confirmReset() {
  confirmResetOpen.value = false
  customDirs.value = []
  clipboardKeys.value = []
  undoStack.value = []
  quickFilter.value = 'all'
  srcDir.value = ''
  dstDir.value = ''
  editingKey.value = ''
  emit('reset')
}
</script>

<template>
  <div class="space-y-3 pb-2">
    <!-- Tier 2 Unified Filter & Batch Toolbar -->
    <div class="flex items-center justify-between gap-2 flex-wrap">
      <div class="flex items-center gap-1.5 flex-1 min-w-[200px] flex-wrap">
        <div class="relative w-full sm:w-56">
          <PluginIcon icon="search" class="w-3.5 h-3.5 text-ink-muted absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" />
          <input
            v-model="searchQuery"
            placeholder="搜索文件名或目标路径..."
            class="w-full h-8 pl-8 pr-3 rounded-lg text-xs border border-subtle bg-surface focus:outline-none focus:border-accent"
          />
        </div>

        <template v-if="collisionKeys.size || unmatchedCount || manualCount || reviewCount || trashCount">
          <button
            type="button"
            class="h-7 px-2.5 rounded-md text-xs font-medium border whitespace-nowrap transition-colors"
            :class="quickFilter === 'all' ? 'bg-accent/10 border-accent/35 text-accent font-semibold' : 'border-subtle bg-surface text-ink-secondary hover:border-strong'"
            @click="quickFilter = 'all'"
          >
            全部 ({{ items.length }})
          </button>
          <button
            v-if="collisionKeys.size"
            type="button"
            class="h-7 px-2.5 rounded-md text-xs font-medium border whitespace-nowrap transition-colors"
            :class="quickFilter === 'conflict' ? 'bg-red-600 border-red-600 text-white' : 'bg-red-500/10 border-red-500/25 text-red-700 dark:text-red-300'"
            @click="quickFilter = 'conflict'"
          >
            重名冲突 ({{ collisionKeys.size }})
          </button>
          <button
            v-if="unmatchedCount"
            type="button"
            class="h-7 px-2.5 rounded-md text-xs font-medium border whitespace-nowrap transition-colors"
            :class="quickFilter === 'unmatched' ? 'bg-amber-600 border-amber-600 text-white' : 'bg-amber-500/10 border-amber-500/25 text-amber-700 dark:text-amber-300'"
            @click="quickFilter = 'unmatched'"
          >
            未匹配 ({{ unmatchedCount }})
          </button>
          <button
            v-if="reviewCount"
            type="button"
            class="h-7 px-2.5 rounded-md text-xs font-medium border whitespace-nowrap transition-colors"
            :class="quickFilter === 'review' ? 'bg-amber-600 border-amber-600 text-white' : 'bg-amber-500/10 border-amber-500/25 text-amber-700 dark:text-amber-300'"
            @click="quickFilter = 'review'"
          >
            需确认 ({{ reviewCount }})
          </button>
          <button
            v-if="trashCount"
            type="button"
            class="h-7 px-2.5 rounded-md text-xs font-medium border whitespace-nowrap transition-colors"
            :class="quickFilter === 'trash' ? 'bg-red-600 border-red-600 text-white' : 'bg-red-500/10 border-red-500/25 text-red-700 dark:text-red-300'"
            @click="quickFilter = 'trash'"
          >
            移入回收站 ({{ trashCount }})
          </button>
          <button
            v-if="manualCount"
            type="button"
            class="h-7 px-2.5 rounded-md text-xs font-medium border whitespace-nowrap transition-colors"
            :class="quickFilter === 'manual' ? 'bg-accent border-accent text-accent-fg' : 'bg-accent/10 border-accent/25 text-accent'"
            @click="quickFilter = 'manual'"
          >
            已微调 ({{ manualCount }})
          </button>
        </template>
      </div>

      <div class="flex items-center gap-1.5 flex-wrap text-xs">
        <button
          type="button"
          class="h-8 px-2.5 rounded-lg border border-subtle bg-surface hover:border-strong font-medium text-ink-secondary hover:text-ink whitespace-nowrap transition-colors"
          @click="showNewFolderBox = !showNewFolderBox"
        >
          + 新建目录
        </button>
        <button
          v-if="selectedItems.length"
          type="button"
          class="h-8 px-2.5 rounded-lg border font-medium whitespace-nowrap transition-colors"
          :class="showBatchBar ? 'bg-accent text-accent-fg border-accent' : 'border-accent/30 bg-accent/10 text-accent'"
          @click="showBatchBar = !showBatchBar"
        >
          批量调整 ({{ selectedItems.length }})
        </button>
        <button
          v-if="undoStack.length"
          type="button"
          class="h-8 px-2.5 rounded-lg border border-amber-500/35 bg-amber-500/10 text-amber-700 dark:text-amber-300 font-semibold whitespace-nowrap"
          @click="undoLast"
        >
          撤销 ({{ undoStack.length }})
        </button>
        <label class="inline-flex items-center gap-1.5 h-8 px-2.5 rounded-lg border border-subtle bg-surface text-ink-secondary cursor-pointer select-none whitespace-nowrap">
          <input
            type="checkbox"
            :checked="allFilteredSelected"
            :disabled="!selectableFiltered.length"
            class="w-3.5 h-3.5"
            @change="toggleSelectFiltered"
          />
          <span>全选当前</span>
        </label>
        <button
          type="button"
          class="h-8 px-2.5 rounded-lg border border-subtle bg-surface hover:border-strong font-medium text-ink-secondary whitespace-nowrap"
          @click="confirmResetOpen = true"
        >
          重置
        </button>
      </div>
    </div>

    <!-- Contextual Batch Adjustment Bar -->
    <div v-if="showBatchBar && selectedItems.length" class="p-3 rounded-lg bg-subtle/60 border border-subtle flex items-center gap-2 flex-wrap text-xs">
      <div class="flex items-center gap-1.5">
        <input
          v-model="batchDirInput"
          placeholder="批量改目标目录，如 电影/2026"
          class="w-44 h-8 px-2.5 rounded-md border border-subtle bg-surface focus:outline-none focus:border-accent"
          @keyup.enter="applyBatchDir"
        />
        <button type="button" class="h-8 px-2.5 rounded-md bg-accent text-accent-fg font-semibold whitespace-nowrap" @click="applyBatchDir">
          改目录
        </button>
      </div>
      <div class="flex items-center gap-1.5">
        <input
          v-model="batchYMInput"
          placeholder="按年月归类 YYYY-MM"
          class="w-32 h-8 px-2.5 rounded-md font-mono border border-subtle bg-surface focus:outline-none focus:border-accent"
          @keyup.enter="applyBatchYM"
        />
        <button type="button" class="h-8 px-2.5 rounded-md border border-accent/35 bg-accent/10 text-accent font-semibold whitespace-nowrap" @click="applyBatchYM">
          按年月
        </button>
      </div>
      <div class="flex items-center gap-1.5 ml-auto">
        <button type="button" class="h-8 px-2.5 rounded-md border border-red-500/30 bg-red-500/10 text-red-600 dark:text-red-400 font-semibold whitespace-nowrap" @click="applyBatchAction('trash')">
          标为清理
        </button>
        <button type="button" class="h-8 px-2.5 rounded-md border border-subtle bg-surface text-ink-secondary font-medium whitespace-nowrap" @click="applyBatchAction('move')">
          保留不删
        </button>
      </div>
    </div>

    <!-- New Folder Inline Box -->
    <div v-if="showNewFolderBox" class="flex items-center gap-2 p-2.5 rounded-lg bg-subtle/60 border border-subtle">
      <input
        v-model="newFolderInput"
        placeholder="在当前路径下新建子目录，例如 电影/2026"
        class="flex-1 min-w-0 h-8 px-3 rounded-md text-xs border border-subtle bg-surface focus:outline-none focus:border-accent"
        @keyup.enter="addNewFolder"
      />
      <button type="button" class="shrink-0 h-8 px-3.5 rounded-md bg-accent text-accent-fg text-xs font-semibold" @click="addNewFolder">
        创建
      </button>
    </div>

    <!-- Collision Warning Strip -->
    <div
      v-if="collisionKeys.size"
      class="rounded-lg bg-red-500/10 border border-red-500/25 px-3.5 py-2 flex items-center justify-between gap-2 flex-wrap text-xs text-red-700 dark:text-red-300 font-medium"
    >
      <span class="flex items-center gap-2">
        <PluginIcon icon="alertTriangle" class="w-4 h-4 shrink-0" />
        <span>检测到 {{ collisionKeys.size }} 项目标路径重名冲突，请改名或移动目录后再执行。</span>
      </span>
      <div class="flex items-center gap-2 shrink-0">
        <button type="button" class="h-7 px-2.5 rounded-md border border-red-500/40 bg-surface text-red-700 dark:text-red-300 font-semibold whitespace-nowrap" @click="focusConflicts">
          查看冲突
        </button>
        <button type="button" class="h-7 px-2.5 rounded-md bg-red-600 text-white font-semibold whitespace-nowrap" @click="resolveConflictsAuto">
          一键加序号解决
        </button>
      </div>
    </div>

    <!-- Mobile Sticky Pane Switcher -->
    <div class="md:hidden sticky top-14 z-10 -mx-1 px-1 py-1.5 bg-canvas/95 backdrop-blur">
      <div class="flex items-center gap-1.5">
        <div class="flex-1 grid grid-cols-2 gap-1 p-0.5 rounded-lg bg-subtle border border-subtle">
          <button
            type="button"
            class="h-8 rounded-md text-xs font-semibold transition-colors"
            :class="mobilePane === 'target' ? 'bg-accent text-accent-fg' : 'text-ink-secondary'"
            @click="returnToTargetPane"
          >
            目标预览
          </button>
          <button
            type="button"
            class="h-8 rounded-md text-xs font-semibold transition-colors"
            :class="mobilePane === 'source' ? 'bg-accent text-accent-fg' : 'text-ink-secondary'"
            @click="mobilePane = 'source'"
          >
            原目录
          </button>
        </div>
        <button
          v-if="showReturnBtn && mobilePane === 'source'"
          type="button"
          class="shrink-0 h-8 px-3 rounded-lg bg-accent text-accent-fg text-xs font-semibold inline-flex items-center gap-1"
          @click="returnToTargetPane"
        >
          <PluginIcon icon="arrowLeft" class="w-3.5 h-3.5" />
          <span>返回</span>
        </button>
      </div>
    </div>

    <!-- 50/50 OpenList Dual-Pane Browser -->
    <div class="grid grid-cols-1 md:grid-cols-2 gap-3.5 md:h-[64vh] md:min-h-[420px] md:max-h-[760px]">
      <!-- LEFT PANE: Read-Only Source Browser -->
      <div
        :class="mobilePane === 'source' ? 'flex' : 'hidden md:flex'"
        class="loom-panel rounded-xl overflow-hidden flex-col min-h-[340px] md:min-h-0 md:h-full"
      >
        <div class="h-10 px-3 border-b border-subtle bg-subtle/40 flex items-center justify-between gap-2 text-xs shrink-0">
          <div class="flex items-center gap-1.5 min-w-0 overflow-x-auto whitespace-nowrap">
            <button
              v-if="srcDir && !isFlatFilter"
              type="button"
              title="返回上级"
              aria-label="原目录返回上级"
              class="w-6 h-6 rounded-md bg-surface border border-subtle hover:border-strong flex items-center justify-center shrink-0 transition-colors"
              @click="srcDir = parentOf(srcDir)"
            >
              <PluginIcon icon="arrowLeft" class="w-3.5 h-3.5" />
            </button>
            <button
              type="button"
              class="font-semibold transition-colors"
              :class="srcDir ? 'text-ink-muted hover:text-accent' : 'text-ink'"
              @click="srcDir = ''"
            >
              原目录
            </button>
            <template v-if="!isFlatFilter" v-for="(c, idx) in srcCrumbs" :key="'sc-' + idx">
              <span class="text-ink-muted">/</span>
              <button
                type="button"
                class="transition-colors"
                :class="idx === srcCrumbs.length - 1 ? 'font-semibold text-ink' : 'text-ink-muted hover:text-accent'"
                @click="srcDir = crumbPath(srcCrumbs, idx)"
              >
                {{ c }}
              </button>
            </template>
          </div>

        </div>

        <!-- Left List View -->
        <div v-if="srcView === 'list'" class="flex-1 overflow-y-auto loom-scroll divide-y divide-[var(--border-subtle)]">
          <button
            v-for="f in srcViewData.folders"
            :key="'sf-' + f.path"
            type="button"
            class="w-full h-10 px-3.5 flex items-center justify-between gap-2 text-left hover:bg-subtle/50 transition-colors"
            @click="srcDir = f.path"
          >
            <div class="flex items-center gap-2.5 min-w-0">
              <PluginIcon icon="folder" class="w-4 h-4 text-amber-600 dark:text-amber-400 shrink-0" />
              <span class="text-xs font-medium text-ink truncate">{{ f.name }}</span>
            </div>
            <span class="text-xs font-mono num-tabular text-ink-muted shrink-0">{{ f.count }} 项</span>
          </button>
          <button
            v-for="e in srcViewData.files"
            :key="'s-' + e.key"
            type="button"
            :data-src-key="e.key"
            class="w-full text-left px-3.5 h-10 flex items-center gap-2.5 transition-colors"
            :class="highlightedKey === e.key ? 'bg-accent/10 ring-1 ring-inset ring-accent/40 font-medium' : 'hover:bg-subtle/50'"
            @click="locateTarget(e)"
          >
            <PluginIcon :icon="fileIconName(e.item)" class="w-4 h-4 shrink-0" :class="fileIconColor(e.item)" />
            <span class="text-xs text-ink truncate flex-1">{{ e.item.original_name }}</span>
            <span class="text-xs text-ink-muted truncate max-w-[140px] hidden sm:inline">
              -> {{ targetDirOf(e.item) || '根目录' }}
            </span>
          </button>
          <div v-if="!srcViewData.folders.length && !srcViewData.files.length" class="py-12 text-center text-xs text-ink-muted">
            当前目录为空
          </div>
        </div>

        <!-- Left Grid View -->
        <div v-else class="flex-1 overflow-y-auto loom-scroll p-3 grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-4 gap-2 content-start">
          <button
            v-for="f in srcViewData.folders"
            :key="'sfg-' + f.path"
            type="button"
            class="p-3 rounded-lg hover:bg-subtle/70 flex flex-col items-center gap-2 transition-colors"
            @click="srcDir = f.path"
          >
            <div class="relative text-amber-600 dark:text-amber-400">
              <PluginIcon icon="folder" class="w-9 h-9" />
              <span class="absolute -bottom-1 -right-1.5 px-1.5 rounded-full bg-surface border border-subtle text-[11px] font-mono num-tabular text-ink-secondary">
                {{ f.count }}
              </span>
            </div>
            <span class="text-xs font-medium text-ink text-center line-clamp-2 break-all">{{ f.name }}</span>
          </button>
          <button
            v-for="e in srcViewData.files"
            :key="'sg-' + e.key"
            type="button"
            :data-src-key="e.key"
            class="p-3 rounded-lg flex flex-col items-center gap-2 transition-colors"
            :class="highlightedKey === e.key ? 'ring-1 ring-accent bg-accent/10' : 'hover:bg-subtle/70'"
            @click="locateTarget(e)"
          >
            <div class="relative" :class="fileIconColor(e.item)">
              <PluginIcon :icon="fileIconName(e.item)" class="w-9 h-9" />

            </div>
            <span class="text-xs text-ink text-center line-clamp-2 break-all leading-snug" :title="e.item.original_name">
              {{ e.item.original_name }}
            </span>
          </button>
          <div v-if="!srcViewData.folders.length && !srcViewData.files.length" class="col-span-full py-12 text-center text-xs text-ink-muted">
            当前目录为空
          </div>
        </div>
      </div>

      <!-- RIGHT PANE: Interactive Target Preview Browser -->
      <div
        :class="mobilePane === 'target' ? 'flex' : 'hidden md:flex'"
        class="loom-panel rounded-xl overflow-hidden flex-col min-h-[340px] md:min-h-0 md:h-full"
      >
        <div class="h-10 px-3 border-b border-subtle bg-subtle/40 flex items-center justify-between gap-2 text-xs shrink-0">
          <div class="flex items-center gap-1.5 min-w-0 overflow-x-auto whitespace-nowrap">
            <button
              v-if="dstDir && !isFlatFilter"
              type="button"
              title="返回上级"
              aria-label="目标预览返回上级"
              class="w-6 h-6 rounded-md bg-surface border border-subtle hover:border-strong flex items-center justify-center shrink-0 transition-colors"
              @click="dstDir = parentOf(dstDir)"
            >
              <PluginIcon icon="arrowLeft" class="w-3.5 h-3.5" />
            </button>
            <button
              type="button"
              class="font-semibold transition-colors"
              :class="[
                dstDir ? 'text-ink-muted hover:text-accent' : 'text-ink',
                dragOverDir === '' ? 'px-1.5 rounded bg-accent/15 text-accent ring-1 ring-accent' : ''
              ]"
              @dragover.prevent="dragOverDir = ''"
              @dragleave="onDragLeaveDir($event, '')"
              @drop.prevent="onDropDir('')"
              @click="dstDir = ''"
            >
              目标预览
            </button>
            <template v-if="!isFlatFilter" v-for="(c, idx) in dstCrumbs" :key="'dc-' + idx">
              <span class="text-ink-muted">/</span>
              <button
                type="button"
                class="transition-colors"
                :class="[
                  idx === dstCrumbs.length - 1 ? 'font-semibold text-ink' : 'text-ink-muted hover:text-accent',
                  dragOverDir === crumbPath(dstCrumbs, idx) ? 'px-1.5 rounded bg-accent/15 text-accent ring-1 ring-accent' : ''
                ]"
                @dragover.prevent="dragOverDir = crumbPath(dstCrumbs, idx)"
                @dragleave="onDragLeaveDir($event, crumbPath(dstCrumbs, idx))"
                @drop.prevent="onDropDir(crumbPath(dstCrumbs, idx))"
                @click="dstDir = crumbPath(dstCrumbs, idx)"
              >
                {{ c }}
              </button>
            </template>
          </div>
          <div class="flex items-center gap-1.5 shrink-0">
            <button
              v-if="clipboardKeys.length"
              type="button"
              class="h-6 px-2.5 rounded-md bg-accent text-accent-fg text-xs font-semibold whitespace-nowrap"
              @click="pasteInto(dstDir)"
            >
              粘贴到此 ({{ clipboardKeys.length }})
            </button>

          </div>
        </div>

        <!-- Right List View -->
        <div v-if="dstView === 'list'" class="flex-1 overflow-y-auto loom-scroll divide-y divide-[var(--border-subtle)]">
          <div
            v-for="f in dstViewData.folders"
            :key="'df-' + f.path"
            class="h-10 px-3.5 flex items-center justify-between gap-2 cursor-pointer transition-colors"
            :class="dragOverDir === f.path ? 'bg-accent/15 ring-1 ring-inset ring-accent' : 'hover:bg-subtle/50'"
            @dragover.prevent="dragOverDir = f.path"
            @dragleave="onDragLeaveDir($event, f.path)"
            @drop.prevent="onDropDir(f.path)"
            @click="dstDir = f.path"
          >
            <div class="flex items-center gap-2.5 min-w-0">
              <PluginIcon icon="folder" class="w-4 h-4 text-amber-600 dark:text-amber-400 shrink-0" />
              <span class="text-xs font-medium text-ink truncate">{{ f.name }}</span>
              <span v-if="f.conflicts" class="w-2 h-2 rounded-full bg-red-500 shrink-0" title="目录内含重名冲突" />
            </div>
            <div class="flex items-center gap-2 shrink-0">
              <button
                v-if="clipboardKeys.length"
                type="button"
                class="h-6 px-2 rounded bg-accent text-accent-fg text-xs font-semibold"
                @click.stop="pasteInto(f.path)"
              >
                粘贴
              </button>
              <span class="text-xs font-mono num-tabular text-ink-muted">{{ f.count }} 项</span>
            </div>
          </div>

          <div
            v-for="e in dstViewData.files"
            :key="'d-' + e.key"
            :data-dst-key="e.key"
            :draggable="editingKey !== e.key"
            @dragstart="onDragStart($event, e.key)"
            @dragend="draggingKey = ''; dragOverDir = null"
            class="group px-3.5 flex flex-col justify-center transition-colors"
            :class="[
              e.item.reason || isFlatFilter ? 'py-2' : 'h-10',
              collisionKeys.has(e.key) || (e.item.fid && failedSet.has(e.item.fid))
                ? 'border-l-[3px] border-l-red-500 bg-red-500/[0.06]'
                : clipboardSet.has(e.key)
                  ? 'bg-accent/[0.08]'
                  : highlightedTargetKey === e.key
                    ? 'bg-amber-500/15 ring-1 ring-inset ring-amber-400'
                    : 'hover:bg-subtle/50',
              !e.item.selected ? 'opacity-55' : ''
            ]"
          >
            <div class="flex items-center gap-2.5 min-w-0">
              <input
                type="checkbox"
                v-model="e.item.selected"
                :disabled="(!e.item.fid && !e.item.deferred_fid) || e.item.locked"
                class="w-3.5 h-3.5 shrink-0 disabled:opacity-40"
              />
              <PluginIcon :icon="fileIconName(e.item)" class="w-4 h-4 shrink-0" :class="fileIconColor(e.item)" />
              <div class="flex-1 min-w-0 flex items-center gap-1.5">
                <input
                  v-if="editingKey === e.key"
                  :data-rename-input="e.key"
                  v-model="editingDraft"
                  draggable="false"
                  @dragstart.stop.prevent
                  @blur="finishRename(e.item)"
                  @keyup.enter="finishRename(e.item)"
                  @keyup.esc="cancelRename"
                  class="w-full h-7 px-2 rounded-md text-xs font-mono bg-surface border border-accent focus:outline-none"
                />
                <span
                  v-else
                  class="text-xs text-ink truncate cursor-text"
                  :class="e.item.action_type === 'trash' ? 'line-through text-ink-muted' : ''"
                  :title="e.item.original_path || e.item.original_name"
                  @dblclick="startRename(e.key, e.item.proposed_name)"
                >
                  {{ e.item.proposed_name }}
                </span>
                <span v-if="e.item._manual" class="w-1.5 h-1.5 rounded-full bg-accent shrink-0" title="已微调" />
                <span v-if="e.item.action_type === 'trash'" class="px-1.5 py-0.5 rounded bg-red-500/10 text-red-700 dark:text-red-300 text-[11px] font-semibold shrink-0">
                  回收站
                </span>
                <span v-if="e.item.locked" class="px-1.5 py-0.5 rounded bg-amber-500/10 text-amber-700 dark:text-amber-300 text-[11px] font-semibold shrink-0">
                  使用中
                </span>
                <span v-if="e.item.atomic" class="px-1.5 py-0.5 rounded bg-amber-500/10 text-amber-700 dark:text-amber-300 text-[11px] font-medium shrink-0">
                  整包保留
                </span>
                <button
                  v-if="e.item.extract_route === 'cloud_115' && e.item.pickcode"
                  type="button"
                  :disabled="!!extractingPickcode"
                  class="shrink-0 px-1.5 py-0.5 rounded bg-accent/10 text-accent text-[11px] font-semibold whitespace-nowrap"
                  @click="emit('extract', e.item)"
                >
                  {{ extractingPickcode === e.item.pickcode ? '解压中' : '解压' }}
                </button>
                <button
                  v-else-if="e.item.extract_route === 'local_7zz' && e.item.pickcode"
                  type="button"
                  :disabled="!!extractingPickcode"
                  class="shrink-0 px-1.5 py-0.5 rounded bg-amber-500/15 text-amber-700 dark:text-amber-300 text-[11px] font-semibold whitespace-nowrap"
                  @click="emit('local-extract', e.item)"
                >
                  解压
                </button>
              </div>
              <div
                class="flex items-center gap-0.5 shrink-0 transition-opacity"
                :class="clipboardSet.has(e.key) || collisionKeys.has(e.key) ? 'opacity-100' : 'opacity-100 md:opacity-0 md:group-hover:opacity-100'"
              >
                <button
                  type="button"
                  title="指定分类"
                  aria-label="指定分类"
                  class="w-7 h-7 rounded-md hover:bg-subtle text-ink-secondary hover:text-accent flex items-center justify-center"
                  @click="openCategoryModal([e.item])"
                >
                  <PluginIcon icon="folder" class="w-3.5 h-3.5" />
                </button>
                <button
                  type="button"
                  title="重命名"
                  aria-label="重命名文件"
                  class="w-7 h-7 rounded-md hover:bg-subtle text-ink-secondary hover:text-ink flex items-center justify-center"
                  @click="startRename(e.key, e.item.proposed_name)"
                >
                  <PluginIcon icon="edit" class="w-3.5 h-3.5" />
                </button>
                <button
                  type="button"
                  title="定位原文件"
                  aria-label="定位原文件"
                  class="w-7 h-7 rounded-md hover:bg-subtle text-ink-secondary hover:text-accent flex items-center justify-center"
                  @click="locateSource(e)"
                >
                  <PluginIcon icon="crosshair" class="w-3.5 h-3.5" />
                </button>
                <button
                  type="button"
                  title="移动到…"
                  aria-label="剪贴移动文件"
                  class="w-7 h-7 rounded-md flex items-center justify-center"
                  :class="clipboardSet.has(e.key) ? 'bg-accent text-accent-fg' : 'hover:bg-subtle text-ink-secondary hover:text-ink'"
                  @click="toggleCutSingle(e.key)"
                >
                  <PluginIcon icon="scissors" class="w-3.5 h-3.5" />
                </button>
              </div>
            </div>
            <div v-if="isFlatFilter && targetDirOf(e.item)" class="pl-11 pt-0.5 text-xs text-ink-muted truncate">
              目标目录: {{ targetDirOf(e.item) }}
            </div>
            <div
              v-if="e.item.reason"
              class="pl-11 pt-0.5 text-xs"
              :class="!e.item.fid && !e.item.deferred_fid ? 'text-red-600 dark:text-red-400' : 'text-amber-700 dark:text-amber-300'"
            >
              {{ e.item.reason }}
            </div>
          </div>
          <div v-if="!dstViewData.folders.length && !dstViewData.files.length" class="py-12 text-center text-xs text-ink-muted">
            当前目录为空
          </div>
        </div>

        <!-- Right Grid View -->
        <div v-else class="flex-1 overflow-y-auto loom-scroll p-3 grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-4 gap-2 content-start">
          <div
            v-for="f in dstViewData.folders"
            :key="'dfg-' + f.path"
            class="relative p-3 rounded-lg flex flex-col items-center gap-2 cursor-pointer transition-colors"
            :class="dragOverDir === f.path ? 'ring-1 ring-accent bg-accent/15' : 'hover:bg-subtle/70'"
            @dragover.prevent="dragOverDir = f.path"
            @dragleave="onDragLeaveDir($event, f.path)"
            @drop.prevent="onDropDir(f.path)"
            @click="dstDir = f.path"
          >
            <div class="relative text-amber-600 dark:text-amber-400">
              <PluginIcon icon="folder" class="w-9 h-9" />
              <span v-if="f.conflicts" class="absolute -top-0.5 -right-0.5 w-2.5 h-2.5 rounded-full bg-red-500 ring-2 ring-surface" title="含重名冲突" />
              <span class="absolute -bottom-1 -right-1.5 px-1.5 rounded-full bg-surface border border-subtle text-[11px] font-mono num-tabular text-ink-secondary">
                {{ f.count }}
              </span>
            </div>
            <span class="text-xs font-medium text-ink text-center line-clamp-2 break-all">{{ f.name }}</span>
            <button
              v-if="clipboardKeys.length"
              type="button"
              class="px-2 py-0.5 rounded bg-accent text-accent-fg text-xs font-semibold"
              @click.stop="pasteInto(f.path)"
            >
              粘贴到此
            </button>
          </div>

          <div
            v-for="e in dstViewData.files"
            :key="'dg-' + e.key"
            :data-dst-key="e.key"
            :draggable="editingKey !== e.key"
            @dragstart="onDragStart($event, e.key)"
            @dragend="draggingKey = ''; dragOverDir = null"
            class="group relative p-3 rounded-lg flex flex-col items-center gap-2 transition-colors"
            :class="[
              collisionKeys.has(e.key) || (e.item.fid && failedSet.has(e.item.fid))
                ? 'ring-1 ring-red-500 bg-red-500/[0.06]'
                : clipboardSet.has(e.key)
                  ? 'ring-1 ring-accent bg-accent/[0.08]'
                  : highlightedTargetKey === e.key
                    ? 'ring-2 ring-amber-400 bg-amber-500/15'
                    : 'hover:bg-subtle/70',
              !e.item.selected ? 'opacity-55' : ''
            ]"
          >
            <input
              type="checkbox"
              v-model="e.item.selected"
              :disabled="(!e.item.fid && !e.item.deferred_fid) || e.item.locked"
              class="absolute top-2 left-2 w-3.5 h-3.5 transition-opacity"
              :class="e.item.selected ? 'opacity-100' : 'opacity-100 md:opacity-0 md:group-hover:opacity-100'"
            />
            <div class="absolute top-1.5 right-1.5 flex items-center gap-0.5 bg-surface/95 border border-subtle rounded-md p-0.5 transition-opacity opacity-100 md:opacity-0 md:group-hover:opacity-100">
              <button type="button" title="指定分类" aria-label="指定分类" class="w-6 h-6 rounded hover:bg-subtle text-ink-secondary hover:text-accent flex items-center justify-center" @click="openCategoryModal([e.item])">
                <PluginIcon icon="folder" class="w-3.5 h-3.5" />
              </button>
              <button type="button" title="重命名" aria-label="重命名文件" class="w-6 h-6 rounded hover:bg-subtle text-ink-secondary hover:text-ink flex items-center justify-center" @click="startRename(e.key, e.item.proposed_name)">
                <PluginIcon icon="edit" class="w-3.5 h-3.5" />
              </button>
              <button type="button" title="定位原文件" aria-label="定位原文件" class="w-6 h-6 rounded hover:bg-subtle text-ink-secondary hover:text-accent flex items-center justify-center" @click="locateSource(e)">
                <PluginIcon icon="crosshair" class="w-3.5 h-3.5" />
              </button>
              <button type="button" title="剪贴" aria-label="剪贴文件" class="w-6 h-6 rounded flex items-center justify-center" :class="clipboardSet.has(e.key) ? 'bg-accent text-accent-fg' : 'hover:bg-subtle text-ink-secondary'" @click="toggleCutSingle(e.key)">
                <PluginIcon icon="scissors" class="w-3.5 h-3.5" />
              </button>
            </div>
            <div class="relative mt-2" :class="fileIconColor(e.item)">
              <PluginIcon :icon="fileIconName(e.item)" class="w-9 h-9" />

            </div>
            <input
              v-if="editingKey === e.key"
              :data-rename-input="e.key"
              v-model="editingDraft"
              draggable="false"
              @dragstart.stop.prevent
              @blur="finishRename(e.item)"
              @keyup.enter="finishRename(e.item)"
              @keyup.esc="cancelRename"
              class="w-full h-7 px-2 rounded-md text-xs font-mono bg-surface border border-accent focus:outline-none text-center"
            />
            <span
              v-else
              class="text-xs text-ink text-center line-clamp-2 break-all leading-snug"
              :title="e.item.proposed_name"
              @dblclick="startRename(e.key, e.item.proposed_name)"
            >
              {{ e.item.proposed_name }}
            </span>
            <div class="flex items-center gap-1 flex-wrap justify-center">
              <span v-if="e.item.atomic" class="text-[11px] text-amber-600 dark:text-amber-400">整包保留</span>
              <button
                v-if="e.item.extract_route === 'cloud_115' && e.item.pickcode"
                type="button"
                :disabled="!!extractingPickcode"
                class="px-1.5 py-0.5 rounded bg-accent/10 text-accent text-[11px] font-semibold"
                @click.stop="emit('extract', e.item)"
              >
                {{ extractingPickcode === e.item.pickcode ? '解压中' : '解压' }}
              </button>
              <button
                v-else-if="e.item.extract_route === 'local_7zz' && e.item.pickcode"
                type="button"
                :disabled="!!extractingPickcode"
                class="px-1.5 py-0.5 rounded bg-amber-500/15 text-amber-700 dark:text-amber-300 text-[11px] font-semibold"
                @click.stop="emit('local-extract', e.item)"
              >
                解压
              </button>
              <span v-if="!e.item.fid && e.item.deferred_fid" class="text-[11px] text-sky-600 dark:text-sky-400 font-medium">待同步 ID</span>
              <span v-else-if="!e.item.fid" class="text-[11px] text-red-600 dark:text-red-400 font-medium">未匹配</span>
            </div>
          </div>
          <div v-if="!dstViewData.folders.length && !dstViewData.files.length" class="col-span-full py-12 text-center text-xs text-ink-muted">
            当前目录为空
          </div>
        </div>
      </div>
    </div>

    <!-- Sticky Bottom Clipboard Bar -->
    <div
      v-if="clipboardKeys.length"
      class="loom-overlay fixed bottom-[calc(7.3rem+env(safe-area-inset-bottom))] md:bottom-5 inset-x-4 md:left-1/2 md:-translate-x-1/2 md:inset-x-auto md:min-w-[380px] z-40 rounded-lg bg-accent text-accent-fg px-4 py-2.5 flex items-center justify-between gap-3 text-xs"
    >
      <span>已剪贴 <strong>{{ clipboardKeys.length }}</strong> 项，进入目标目录后点击「粘贴到此」</span>
      <button type="button" class="shrink-0 px-2.5 py-1 rounded-md bg-white/20 hover:bg-white/30 font-semibold" @click="clipboardKeys = []">
        取消
      </button>
    </div>

    <!-- Quick Category Picker Modal (Dual-Pane) -->
    <div
      v-if="categoryModalItems.length"
      role="dialog"
      aria-modal="true"
      class="fixed inset-0 z-50 flex items-end sm:items-center justify-center bg-slate-950/50 backdrop-blur-[2px] p-0 sm:p-6"
      @click.self="categoryModalItems = []"
    >
      <div class="loom-overlay w-full sm:max-w-md max-h-[80vh] bg-surface rounded-t-xl sm:rounded-xl border border-subtle overflow-hidden flex flex-col">
        <div class="px-4 py-3 border-b border-subtle flex items-center justify-between">
          <h3 class="text-sm font-semibold text-ink">指定分类种类（{{ categoryModalItems.length }} 项）</h3>
          <button type="button" class="w-7 h-7 rounded-md border border-subtle text-ink-secondary flex items-center justify-center" @click="categoryModalItems = []">
            <PluginIcon icon="x" class="w-4 h-4" />
          </button>
        </div>
        <div class="p-4 space-y-2 overflow-y-auto loom-scroll text-xs">
          <div class="text-ink-muted">点选分类立即重新归类（酒店偷拍按自身日期计算，不借外层年份）：</div>
          <div
            v-for="cat in categoryOptions"
            :key="cat.id"
            class="rounded-lg border border-subtle bg-subtle/30 p-2.5 space-y-1.5"
          >
            <div class="flex items-center justify-between gap-2">
              <button
                type="button"
                class="flex-1 text-left font-semibold hover:text-accent transition-colors flex items-center gap-1.5 min-w-0"
                :class="cat.mode === 'junk' ? 'text-red-600 dark:text-red-400' : 'text-ink'"
                @click="applyQuickCategory(cat, '')"
              >
                <PluginIcon :icon="cat.mode === 'junk' ? 'trash' : 'folder'" class="w-3.5 h-3.5 shrink-0" />
                <span class="truncate">{{ cat.name }}</span>
              </button>
              <span v-if="cat.mode === 'date_tree'" class="text-[10px] px-1.5 py-0.5 rounded bg-accent/10 text-accent shrink-0">按自身日期</span>
              <span v-else-if="cat.mode === 'junk'" class="text-[10px] px-1.5 py-0.5 rounded bg-red-500/10 text-red-600 dark:text-red-400 shrink-0">移入回收站</span>
            </div>
            <div v-if="cat.subs.length" class="flex flex-wrap gap-1 pt-0.5">
              <button
                v-for="sub in cat.subs"
                :key="sub"
                type="button"
                class="px-2 py-0.5 rounded-md border border-subtle bg-surface hover:border-accent/50 hover:text-accent text-[11px] text-ink-secondary transition-colors"
                @click="applyQuickCategory(cat, sub)"
              >
                {{ sub }}
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- Confirm Reset Modal -->
    <div
      v-if="confirmResetOpen"
      role="dialog"
      aria-modal="true"
      aria-labelledby="reset-wb-title"
      class="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/50 backdrop-blur-[2px] p-4"
      @click.self="confirmResetOpen = false"
    >
      <div class="loom-overlay w-full max-w-md bg-surface rounded-xl border border-subtle overflow-hidden">
        <div class="px-5 py-3.5 border-b border-subtle flex items-center justify-between">
          <h3 id="reset-wb-title" class="font-semibold text-lg text-ink">确认重置当前方案</h3>
          <button type="button" aria-label="关闭重置确认弹窗" class="w-7 h-7 rounded-md border border-subtle text-ink-secondary hover:text-ink flex items-center justify-center" @click="confirmResetOpen = false">
            <PluginIcon icon="x" class="w-4 h-4" />
          </button>
        </div>
        <div class="p-5">
          <p class="text-sm text-ink-secondary leading-relaxed">
            将清空本次所有的手工改名、移动和新建目录调整，恢复到初始扫描状态。
          </p>
        </div>
        <div class="px-5 py-3 border-t border-subtle bg-subtle/35 flex justify-end gap-2">
          <button type="button" class="h-8 px-3.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink-secondary" @click="confirmResetOpen = false">
            取消
          </button>
          <button type="button" class="h-8 px-4 rounded-lg bg-red-600 hover:bg-red-700 text-white text-xs font-semibold transition-colors" @click="confirmReset">
            确认重置
          </button>
        </div>
      </div>
    </div>
  </div>
</template>
