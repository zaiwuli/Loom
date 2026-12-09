<script setup>
import { ref, computed, watch, onUnmounted } from 'vue'
import PluginIcon from './PluginIcon.vue'
import { pushOverlay, popOverlay } from '../utils/overlayStack'
import { buildCategoryOptions, applyCategoryToItem } from '../utils/categoryTarget'

const props = defineProps({
  items: { type: Array, required: true },
  categories: { type: Array, default: () => [] },
  extractingPickcode: { type: String, default: '' },
  failedIds: { type: Array, default: () => [] },
  outputLabel: { type: String, default: '' }
})

const emit = defineEmits(['extract', 'local-extract', 'reset'])

const activeBucket = ref('all') // all | move | rename | trash | attention
const searchQuery = ref('')
const editingKey = ref('')
const editingDraft = ref('')
const menuItem = ref(null)
const moveTargetItems = ref([])

watch(menuItem, (v) => {
  if (v) pushOverlay('spl-menu-item', () => { menuItem.value = null })
  else popOverlay('spl-menu-item')
})
watch(() => moveTargetItems.value.length, (len) => {
  if (len > 0) pushOverlay('spl-move-target', () => { moveTargetItems.value = [] })
  else popOverlay('spl-move-target')
})
onUnmounted(() => {
  popOverlay('spl-menu-item')
  popOverlay('spl-move-target')
})
const moveCustomDir = ref('')
const undoStack = ref([])

function itemKey(it, idx) {
  return it._uid || it.fid || it.original_path || `${it.original_name}_${idx}`
}

function targetDirOf(it) {
  return String(it.target_subdir || '').replace(/^\/+|\/+$/g, '')
}

function formatSize(bytes) {
  const n = Number(bytes || 0)
  if (!n || n <= 0) return ''
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(0)} KB`
  if (n < 1024 * 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(1)} MB`
  return `${(n / (1024 * 1024 * 1024)).toFixed(2)} GB`
}

function fileIconName(it) {
  if (it.is_dir) return 'folder'
  const k = it.bundle_kind || ''
  if (k === 'single_video' || k === 'multi_video' || k === 'optical_disc') return 'film'
  if (k === 'gallery' || k === 'photo_set') return 'image'
  if (k === 'archive') return 'box'
  return 'file'
}

const failedSet = computed(() => new Set(props.failedIds || []))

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

function isRenameOnly(it) {
  if (it.action_type === 'trash') return false
  const sub = targetDirOf(it)
  return !sub && (it.proposed_name || '').trim() !== (it.original_name || '').trim()
}

function isAttention(it, key) {
  return (
    collisionKeys.value.has(key) ||
    (!it.fid && !it.deferred_fid) ||
    it.locked ||
    !!it.review_required ||
    (it.fid && failedSet.value.has(it.fid))
  )
}

const stats = computed(() => {
  let move = 0
  let rename = 0
  let trash = 0
  let attention = 0
  props.items.forEach((it, idx) => {
    const k = itemKey(it, idx)
    if (isAttention(it, k)) attention++
    if (it.action_type === 'trash') {
      trash++
    } else if (isRenameOnly(it)) {
      rename++
    } else {
      move++
    }
  })
  return { move, rename, trash, attention }
})

const filteredEntries = computed(() => {
  const q = searchQuery.value.trim().toLowerCase()
  const b = activeBucket.value
  const out = []
  props.items.forEach((it, idx) => {
    const key = itemKey(it, idx)
    if (b === 'move' && (it.action_type === 'trash' || isRenameOnly(it))) return
    if (b === 'rename' && !isRenameOnly(it)) return
    if (b === 'trash' && it.action_type !== 'trash') return
    if (b === 'attention' && !isAttention(it, key)) return
    if (q) {
      const hit =
        (it.original_name || '').toLowerCase().includes(q) ||
        (it.proposed_name || '').toLowerCase().includes(q) ||
        (it.target_subdir || '').toLowerCase().includes(q)
      if (!hit) return
    }
    out.push({ item: it, idx, key })
  })
  return out
})

const groupedSections = computed(() => {
  const groups = new Map()
  for (const e of filteredEntries.value) {
    const it = e.item
    let label = ''
    let order = 2
    if (collisionKeys.value.has(e.key) || (it.fid && failedSet.value.has(it.fid))) {
      label = '需要处理（重名或失败）'
      order = 0
    } else if (it.action_type === 'trash') {
      label = '将移入 115 回收站（可点「保留不删」）'
      order = 1
    } else if (targetDirOf(it)) {
      label = targetDirOf(it)
      order = 2
    } else {
      label = '原文件夹内整理'
      order = 3
    }
    if (!groups.has(label)) {
      groups.set(label, { label, order, entries: [] })
    }
    groups.get(label).entries.push(e)
  }
  return Array.from(groups.values()).sort((a, b) => a.order - b.order || a.label.localeCompare(b.label, 'zh-CN'))
})

const existingFolders = computed(() => {
  const set = new Set()
  for (const it of props.items) {
    const d = targetDirOf(it)
    if (d && it.action_type !== 'trash') set.add(d)
  }
  return Array.from(set).sort((a, b) => a.localeCompare(b, 'zh-CN'))
})

const categoryOptions = computed(() => buildCategoryOptions(props.categories))

const selectableFiltered = computed(() =>
  filteredEntries.value.filter((e) => (e.item.fid || e.item.deferred_fid) && !e.item.locked)
)
const allFilteredSelected = computed(
  () => selectableFiltered.value.length > 0 && selectableFiltered.value.every((e) => e.item.selected)
)
const selectedInView = computed(() => selectableFiltered.value.filter((e) => e.item.selected).map((e) => e.item))

function toggleSelectFiltered(e) {
  const checked = !!e.target.checked
  for (const entry of selectableFiltered.value) {
    entry.item.selected = checked
  }
}

function toggleBucket(bucket) {
  activeBucket.value = activeBucket.value === bucket ? 'all' : bucket
}

function pushUndo() {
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

function resolveConflictsAuto() {
  if (collisionKeys.value.size === 0) return
  pushUndo()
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
      while (used.has(`${dir}::${`${stem}_${seq}${ext}`.toLowerCase()}`)) {
        seq++
      }
      candidate = `${stem}_${seq}${ext}`
      it.proposed_name = candidate
      it._manual = true
      key = `${dir}::${candidate.toLowerCase()}`
    }
    used.add(key)
  }
}

function keepItem(item) {
  pushUndo()
  item.action_type = 'move'
  if (targetDirOf(item) === '待清理' || targetDirOf(item).startsWith('待清理/')) {
    item.target_subdir = ''
  }
  item.selected = false
  item._manual = true
}

function markTrash(list) {
  if (!list.length) return
  pushUndo()
  for (const it of list) {
    it.action_type = 'trash'
    it.target_subdir = '待清理'
    it._manual = true
  }
}

function keepItems(list) {
  if (!list.length) return
  pushUndo()
  for (const it of list) {
    it.action_type = 'move'
    if (targetDirOf(it) === '待清理' || targetDirOf(it).startsWith('待清理/')) {
      it.target_subdir = ''
    }
    it._manual = true
  }
}

function openMoveModal(list) {
  moveTargetItems.value = list
  moveCustomDir.value = list.length === 1 ? targetDirOf(list[0]) : ''
  menuItem.value = null
}

function applyMoveFolder(dest) {
  const clean = String(dest || '').replace(/\\/g, '/').replace(/^\/+|\/+$/g, '').trim()
  if (clean.split('/').includes('..')) return
  pushUndo()
  for (const it of moveTargetItems.value) {
    it.target_subdir = clean
    if (it.action_type === 'trash') it.action_type = 'move'
    it.review_required = false
    it._manual = true
  }
  moveTargetItems.value = []
  moveCustomDir.value = ''
}

function applyMoveCategory(catOpt, subFolder = '') {
  if (!moveTargetItems.value.length || !catOpt) return
  pushUndo()
  for (const it of moveTargetItems.value) {
    applyCategoryToItem(it, catOpt, subFolder)
  }
  moveTargetItems.value = []
  moveCustomDir.value = ''
}

function startRename(entry) {
  menuItem.value = null
  editingKey.value = entry.key
  editingDraft.value = entry.item.proposed_name || entry.item.original_name || ''
}

function finishRename(item) {
  if (!editingKey.value) return
  const next = String(editingDraft.value || '').trim()
  editingKey.value = ''
  if (next && next !== item.proposed_name && !next.includes('/') && !next.includes('\\') && next !== '..') {
    pushUndo()
    item.proposed_name = next
    item._manual = true
  }
}

function primaryBadge(entry) {
  const it = entry.item
  if (collisionKeys.value.has(entry.key)) return { text: '重名冲突', cls: 'bg-red-500/12 text-red-700 dark:text-red-300' }
  if (it.fid && failedSet.value.has(it.fid)) return { text: '执行失败', cls: 'bg-red-500/12 text-red-700 dark:text-red-300' }
  if (!it.fid && it.deferred_fid) return { text: '待同步 ID', cls: 'bg-sky-500/10 text-sky-700 dark:text-sky-300' }
  if (!it.fid) return { text: '未找到', cls: 'bg-amber-500/12 text-amber-700 dark:text-amber-300' }
  if (it.locked) return { text: '使用中', cls: 'bg-amber-500/12 text-amber-700 dark:text-amber-300' }
  if (it.review_required) return { text: '需确认', cls: 'bg-amber-500/12 text-amber-700 dark:text-amber-300' }
  if (it.atomic && it.is_dir) return { text: '整包保留', cls: 'bg-subtle text-ink-secondary' }
  if (it._manual) return { text: '已调整', cls: 'bg-accent/10 text-accent' }
  return null
}

function triggerExtract(item) {
  menuItem.value = null
  if (item.extract_route === 'local_7zz') emit('local-extract', item)
  else emit('extract', item)
}

defineExpose({
  collisionCount: computed(() => collisionKeys.value.size),
  unmatchedCount: computed(() => props.items.filter((it) => !it.fid && !it.deferred_fid).length),
  resolveConflictsAuto
})
</script>

<template>
  <div class="space-y-3 pb-16 md:pb-2">
    <!-- 4 Human-Friendly Summary Cards -->
    <div class="grid grid-cols-2 lg:grid-cols-4 gap-2.5">
      <button
        type="button"
        class="text-left p-3 rounded-xl border transition-all"
        :class="activeBucket === 'move' ? 'border-accent bg-accent/10 ring-1 ring-accent' : 'border-subtle bg-surface hover:border-strong'"
        @click="toggleBucket('move')"
      >
        <div class="text-xs text-ink-muted">移动分类</div>
        <div class="mt-1 flex items-baseline justify-between gap-2">
          <span class="text-xl font-semibold font-mono num-tabular text-accent">{{ stats.move }}</span>
          <span class="text-[11px] text-ink-muted truncate">搬到对应文件夹</span>
        </div>
      </button>

      <button
        type="button"
        class="text-left p-3 rounded-xl border transition-all"
        :class="activeBucket === 'rename' ? 'border-accent bg-accent/10 ring-1 ring-accent' : 'border-subtle bg-surface hover:border-strong'"
        @click="toggleBucket('rename')"
      >
        <div class="text-xs text-ink-muted">仅清理文件名</div>
        <div class="mt-1 flex items-baseline justify-between gap-2">
          <span class="text-xl font-semibold font-mono num-tabular text-ink">{{ stats.rename }}</span>
          <span class="text-[11px] text-ink-muted truncate">原地改名不挪动</span>
        </div>
      </button>

      <button
        type="button"
        class="text-left p-3 rounded-xl border transition-all"
        :class="
          activeBucket === 'trash'
            ? 'border-red-500 bg-red-500/10 ring-1 ring-red-500'
            : stats.trash > 0
              ? 'border-red-500/35 bg-red-500/[0.04] hover:border-red-500/60'
              : 'border-subtle bg-surface hover:border-strong'
        "
        @click="toggleBucket('trash')"
      >
        <div class="text-xs" :class="stats.trash > 0 ? 'text-red-700 dark:text-red-300 font-medium' : 'text-ink-muted'">移入回收站</div>
        <div class="mt-1 flex items-baseline justify-between gap-2">
          <span class="text-xl font-semibold font-mono num-tabular" :class="stats.trash > 0 ? 'text-red-600 dark:text-red-400' : 'text-ink'">{{ stats.trash }}</span>
          <span class="text-[11px] text-ink-muted truncate">{{ stats.trash > 0 ? '建议核对一下' : '无广告垃圾' }}</span>
        </div>
      </button>

      <button
        type="button"
        class="text-left p-3 rounded-xl border transition-all"
        :class="
          activeBucket === 'attention'
            ? 'border-amber-500 bg-amber-500/10 ring-1 ring-amber-500'
            : stats.attention > 0
              ? 'border-amber-500/35 bg-amber-500/[0.04] hover:border-amber-500/60'
              : 'border-subtle bg-surface hover:border-strong'
        "
        @click="toggleBucket('attention')"
      >
        <div class="text-xs" :class="stats.attention > 0 ? 'text-amber-700 dark:text-amber-300 font-medium' : 'text-ink-muted'">需要你确认</div>
        <div class="mt-1 flex items-baseline justify-between gap-2">
          <span class="text-xl font-semibold font-mono num-tabular" :class="stats.attention > 0 ? 'text-amber-600 dark:text-amber-400' : 'text-ink'">{{ stats.attention }}</span>
          <span class="text-[11px] text-ink-muted truncate">{{ stats.attention > 0 ? '冲突 / 拿不准' : '一切正常' }}</span>
        </div>
      </button>
    </div>

    <!-- Collision One-Click Auto-Fix Banner -->
    <div
      v-if="collisionKeys.size"
      class="rounded-xl bg-red-500/10 border border-red-500/30 px-3.5 py-2.5 flex items-center justify-between gap-2 flex-wrap text-xs text-red-700 dark:text-red-300"
    >
      <span class="flex items-center gap-2 font-medium">
        <PluginIcon icon="alertTriangle" class="w-4 h-4 shrink-0" />
        <span>发现 {{ collisionKeys.size }} 个文件整理后会重名，需要改名后再整理。</span>
      </span>
      <div class="flex items-center gap-2">
        <button
          type="button"
          class="h-7 px-2.5 rounded-md border border-red-500/40 bg-surface text-red-700 dark:text-red-300 font-semibold"
          @click="activeBucket = 'attention'"
        >
          查看重名项
        </button>
        <button
          type="button"
          class="h-7 px-3 rounded-md bg-red-600 hover:bg-red-700 text-white font-semibold"
          @click="resolveConflictsAuto"
        >
          一键加序号解决
        </button>
      </div>
    </div>

    <!-- Minimal Filter & Selection Bar -->
    <div class="flex items-center justify-between gap-2 flex-wrap">
      <div class="flex items-center gap-2.5 flex-1 min-w-[200px]">
        <label class="inline-flex items-center gap-2 text-xs text-ink-secondary cursor-pointer select-none shrink-0">
          <input
            type="checkbox"
            :checked="allFilteredSelected"
            :disabled="!selectableFiltered.length"
            class="w-4 h-4"
            @change="toggleSelectFiltered"
          />
          <span>全选当前 ({{ selectableFiltered.length }})</span>
        </label>
        <div class="relative flex-1 max-w-xs">
          <PluginIcon icon="search" class="w-3.5 h-3.5 text-ink-muted absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" />
          <input
            v-model="searchQuery"
            placeholder="搜索文件名或目标文件夹..."
            class="w-full h-8 pl-8 pr-3 rounded-lg text-xs border border-subtle bg-surface focus:outline-none focus:border-accent"
          />
        </div>
      </div>

      <div class="flex items-center gap-2 text-xs">
        <button
          v-if="activeBucket !== 'all' || searchQuery"
          type="button"
          class="h-8 px-2.5 rounded-lg border border-subtle bg-surface text-ink-secondary hover:text-ink"
          @click="activeBucket = 'all'; searchQuery = ''"
        >
          显示全部 ({{ items.length }})
        </button>
        <button
          v-if="undoStack.length"
          type="button"
          class="h-8 px-2.5 rounded-lg border border-amber-500/35 bg-amber-500/10 text-amber-700 dark:text-amber-300 font-semibold"
          @click="undoLast"
        >
          撤销刚才调整 ({{ undoStack.length }})
        </button>
      </div>
    </div>

    <!-- Grouped Before -> After Clean List -->
    <div v-if="!groupedSections.length" class="loom-panel rounded-xl py-12 text-center text-xs text-ink-muted">
      当前筛选下没有文件
    </div>
    <div v-else class="space-y-3">
      <section
        v-for="sec in groupedSections"
        :key="sec.label"
        class="loom-panel rounded-xl overflow-hidden"
      >
        <div class="px-3.5 py-2 bg-subtle/45 border-b border-subtle flex items-center justify-between gap-2 text-xs">
          <div class="flex items-center gap-2 min-w-0">
            <PluginIcon
              :icon="sec.order === 1 ? 'trash' : sec.order === 0 ? 'alertTriangle' : 'folder'"
              class="w-3.5 h-3.5 shrink-0"
              :class="sec.order === 1 || sec.order === 0 ? 'text-red-500' : 'text-ink-muted'"
            />
            <span class="font-semibold text-ink truncate">{{ sec.label }}</span>
          </div>
          <span class="text-ink-muted font-mono num-tabular shrink-0">{{ sec.entries.length }} 项</span>
        </div>

        <div class="divide-y divide-[var(--border-subtle)]">
          <div
            v-for="e in sec.entries"
            :key="e.key"
            class="group px-3.5 py-2.5 flex items-center gap-2.5 transition-colors"
            :class="[
              collisionKeys.has(e.key) || (e.item.fid && failedSet.has(e.item.fid))
                ? 'bg-red-500/[0.05]'
                : 'hover:bg-subtle/40',
              !e.item.selected ? 'opacity-55' : ''
            ]"
          >
            <!-- 1. Checkbox + Neutral Icon -->
            <input
              type="checkbox"
              v-model="e.item.selected"
              :disabled="(!e.item.fid && !e.item.deferred_fid) || e.item.locked"
              class="w-4 h-4 shrink-0 disabled:opacity-40"
            />
            <PluginIcon :icon="fileIconName(e.item)" class="w-4 h-4 shrink-0 text-ink-muted" />

            <!-- 2. Main Filename (Before -> After if renamed) -->
            <div class="flex-1 min-w-0">
              <input
                v-if="editingKey === e.key"
                v-model="editingDraft"
                autofocus
                @blur="finishRename(e.item)"
                @keyup.enter="finishRename(e.item)"
                @keyup.esc="editingKey = ''"
                class="w-full h-7 px-2 rounded-md text-xs font-mono bg-surface border border-accent focus:outline-none"
              />
              <template v-else>
                <div class="flex items-center gap-1.5 min-w-0">
                  <span
                    class="text-xs font-medium text-ink truncate"
                    :class="e.item.action_type === 'trash' ? 'line-through text-ink-muted' : ''"
                    :title="e.item.proposed_name"
                    @dblclick="startRename(e)"
                  >
                    {{ e.item.proposed_name }}
                  </span>
                  <span v-if="formatSize(e.item.size)" class="hidden sm:inline text-[11px] font-mono num-tabular text-ink-muted shrink-0">
                    {{ formatSize(e.item.size) }}
                  </span>
                </div>
                <div
                  v-if="e.item.proposed_name !== e.item.original_name"
                  class="text-[11px] text-ink-muted truncate mt-0.5"
                  :title="`原名：${e.item.original_name}`"
                >
                  原名：{{ e.item.original_name }}
                </div>
              </template>
            </div>

            <!-- 3. Single Highest-Priority Badge or Direct Action -->
            <div class="flex items-center gap-1.5 shrink-0">
              <button
                v-if="e.item.action_type === 'trash'"
                type="button"
                class="h-7 px-2 rounded-md border border-subtle bg-surface hover:border-strong text-[11px] font-medium text-ink-secondary whitespace-nowrap"
                @click="keepItem(e.item)"
              >
                保留不删
              </button>
              <button
                v-else-if="(e.item.extract_route === 'cloud_115' || e.item.extract_route === 'local_7zz') && e.item.pickcode"
                type="button"
                :disabled="!!extractingPickcode"
                class="h-7 px-2 rounded-md bg-accent/10 text-accent text-[11px] font-semibold whitespace-nowrap"
                @click="triggerExtract(e.item)"
              >
                {{ extractingPickcode === e.item.pickcode ? '解压中' : '解压' }}
              </button>
              <span
                v-else-if="primaryBadge(e)"
                class="px-2 py-0.5 rounded-md text-[11px] font-medium whitespace-nowrap"
                :class="primaryBadge(e).cls"
                :title="e.item.reason || ''"
              >
                {{ primaryBadge(e).text }}
              </span>

              <button
                type="button"
                title="指定分类 / 换文件夹"
                class="hidden sm:inline-flex h-7 px-2 rounded-md border border-subtle bg-surface hover:border-accent/50 hover:text-accent text-ink-secondary text-[11px] font-medium items-center whitespace-nowrap opacity-0 group-hover:opacity-100 focus:opacity-100 transition-opacity"
                @click="openMoveModal([e.item])"
              >
                改分类
              </button>
              <button
                type="button"
                title="更多操作"
                aria-label="文件更多操作"
                class="w-7 h-7 rounded-md hover:bg-subtle text-ink-muted hover:text-ink flex items-center justify-center"
                @click="menuItem = e"
              >
                <span class="text-sm leading-none font-bold">⋯</span>
              </button>
            </div>
          </div>
        </div>
      </section>
    </div>

    <!-- Unified Contextual Batch Action Bar (appears only when >= 2 items selected in view) -->
    <div
      v-if="selectedInView.length >= 2"
      class="flex flex-wrap justify-center loom-overlay fixed bottom-[calc(7.3rem+env(safe-area-inset-bottom))] md:bottom-5 left-1/2 -translate-x-1/2 w-[calc(100vw-2rem)] sm:w-auto z-30 rounded-xl bg-surface border border-subtle px-3 sm:px-4 py-2 items-center gap-2 sm:gap-3 text-xs shadow-lg"
    >
      <span class="text-ink-secondary">已选 <strong class="text-ink">{{ selectedInView.length }}</strong> 项</span>
      <button
        type="button"
        class="h-7 px-2.5 rounded-md bg-accent text-accent-fg font-semibold"
        @click="openMoveModal(selectedInView)"
      >
        指定分类 / 文件夹
      </button>
      <button
        type="button"
        class="h-7 px-2.5 rounded-md border border-subtle bg-surface hover:border-strong text-ink-secondary"
        @click="keepItems(selectedInView)"
      >
        保留不删
      </button>
      <button
        type="button"
        class="h-7 px-2.5 rounded-md border border-red-500/30 bg-red-500/10 text-red-600 dark:text-red-400 font-medium"
        @click="markTrash(selectedInView)"
      >
        标为清理
      </button>
    </div>

    <!-- Single-Item Action Sheet / Detail Modal -->
    <div
      v-if="menuItem"
      role="dialog"
      aria-modal="true"
      class="fixed inset-0 z-50 flex items-end sm:items-center justify-center bg-slate-950/50 backdrop-blur-[2px] p-0 sm:p-6"
      @click.self="menuItem = null"
    >
      <div class="loom-overlay w-full sm:max-w-md bg-surface rounded-t-xl sm:rounded-xl border border-subtle overflow-hidden">
        <div class="px-4 py-3 border-b border-subtle flex items-center justify-between gap-2">
          <div class="min-w-0">
            <div class="text-sm font-semibold text-ink truncate">{{ menuItem.item.proposed_name }}</div>
            <div v-if="menuItem.item.original_path" class="text-[11px] text-ink-muted truncate mt-0.5">
              原位置：{{ menuItem.item.original_path }}
            </div>
          </div>
          <button type="button" class="w-7 h-7 rounded-md border border-subtle text-ink-secondary flex items-center justify-center shrink-0" @click="menuItem = null">
            <PluginIcon icon="x" class="w-4 h-4" />
          </button>
        </div>
        <div class="p-3 space-y-2 text-xs">
          <div v-if="menuItem.item.reason" class="rounded-lg bg-subtle/60 px-3 py-2 text-ink-secondary">
            说明：{{ menuItem.item.reason }}
          </div>
          <div class="grid grid-cols-1 gap-1.5">
            <button type="button" class="w-full h-9 px-3 rounded-lg border border-subtle bg-surface hover:bg-subtle text-left font-medium text-ink" @click="startRename(menuItem)">
              修改整理后的文件名
            </button>
            <button type="button" class="w-full h-9 px-3 rounded-lg border border-subtle bg-surface hover:bg-subtle text-left font-medium text-ink" @click="openMoveModal([menuItem.item])">
              指定分类 / 换目标文件夹（当前：{{ targetDirOf(menuItem.item) || '原文件夹内' }}）
            </button>
            <button
              v-if="(menuItem.item.extract_route === 'cloud_115' || menuItem.item.extract_route === 'local_7zz') && menuItem.item.pickcode"
              type="button"
              class="w-full h-9 px-3 rounded-lg border border-accent/30 bg-accent/10 text-accent text-left font-medium"
              @click="triggerExtract(menuItem.item)"
            >
              立即解压此压缩包
            </button>
            <button
              v-if="menuItem.item.action_type === 'trash'"
              type="button"
              class="w-full h-9 px-3 rounded-lg border border-subtle bg-surface hover:bg-subtle text-left font-medium text-ink"
              @click="keepItem(menuItem.item); menuItem = null"
            >
              保留此文件（不移入回收站）
            </button>
            <button
              v-else
              type="button"
              class="w-full h-9 px-3 rounded-lg border border-red-500/30 bg-red-500/10 text-red-600 dark:text-red-400 text-left font-medium"
              @click="markTrash([menuItem.item]); menuItem = null"
            >
              标记为清理（移入 115 回收站）
            </button>
          </div>
        </div>
        <div class="h-[env(safe-area-inset-bottom)] sm:hidden" />
      </div>
    </div>

    <!-- Pick or Type Destination Folder Modal -->
    <div
      v-if="moveTargetItems.length"
      role="dialog"
      aria-modal="true"
      class="fixed inset-0 z-50 flex items-end sm:items-center justify-center bg-slate-950/50 backdrop-blur-[2px] p-0 sm:p-6"
      @click.self="moveTargetItems = []"
    >
      <div class="loom-overlay w-full sm:max-w-md max-h-[80vh] bg-surface rounded-t-xl sm:rounded-xl border border-subtle overflow-hidden flex flex-col">
        <div class="px-4 py-3 border-b border-subtle flex items-center justify-between">
          <h3 class="text-sm font-semibold text-ink">指定分类 / 目标文件夹（{{ moveTargetItems.length }} 项）</h3>
          <button type="button" class="w-7 h-7 rounded-md border border-subtle text-ink-secondary flex items-center justify-center" @click="moveTargetItems = []">
            <PluginIcon icon="x" class="w-4 h-4" />
          </button>
        </div>
        <div class="p-4 space-y-3.5 overflow-y-auto loom-scroll text-xs">
          <!-- Direct Category Picker -->
          <div v-if="categoryOptions.length" class="space-y-2">
            <div class="text-ink-muted font-medium">快速指定分类种类（酒店偷拍按自身日期归类，不借外层年份）：</div>
            <div class="space-y-1.5 max-h-56 overflow-y-auto loom-scroll pr-0.5">
              <div
                v-for="cat in categoryOptions"
                :key="cat.id"
                class="rounded-lg border border-subtle bg-subtle/30 p-2 space-y-1.5"
              >
                <div class="flex items-center justify-between gap-2">
                  <button
                    type="button"
                    class="flex-1 text-left font-semibold hover:text-accent transition-colors flex items-center gap-1.5 min-w-0"
                    :class="cat.mode === 'junk' ? 'text-red-600 dark:text-red-400' : 'text-ink'"
                    @click="applyMoveCategory(cat, '')"
                  >
                    <PluginIcon :icon="cat.mode === 'junk' ? 'trash' : 'folder'" class="w-3.5 h-3.5 shrink-0" />
                    <span class="truncate">{{ cat.name }}</span>
                  </button>
                  <span v-if="cat.mode === 'date_tree'" class="text-[10px] px-1.5 py-0.5 rounded bg-accent/10 text-accent shrink-0">
                    按自身日期
                  </span>
                  <span v-else-if="cat.mode === 'junk'" class="text-[10px] px-1.5 py-0.5 rounded bg-red-500/10 text-red-600 dark:text-red-400 shrink-0">
                    移入回收站
                  </span>
                </div>
                <div v-if="cat.subs.length" class="flex flex-wrap gap-1 pt-0.5">
                  <button
                    v-for="sub in cat.subs"
                    :key="sub"
                    type="button"
                    class="px-2 py-0.5 rounded-md border border-subtle bg-surface hover:border-accent/50 hover:text-accent text-[11px] text-ink-secondary transition-colors"
                    @click="applyMoveCategory(cat, sub)"
                  >
                    {{ sub }}
                  </button>
                </div>
              </div>
            </div>
          </div>

          <div class="flex gap-2">
            <input
              v-model="moveCustomDir"
              placeholder="或手动输入路径，如 酒店偷拍/2026年/2026-11（留空不移动）"
              class="flex-1 h-9 px-3 rounded-lg border border-subtle bg-subtle/50 focus:bg-surface focus:outline-none focus:border-accent"
              @keyup.enter="applyMoveFolder(moveCustomDir)"
            />
            <button type="button" class="h-9 px-3.5 rounded-lg bg-accent text-accent-fg font-semibold shrink-0" @click="applyMoveFolder(moveCustomDir)">
              确定
            </button>
          </div>
          <div v-if="existingFolders.length" class="space-y-1.5">
            <div class="text-ink-muted">或直接选已有分类文件夹：</div>
            <div class="max-h-52 overflow-y-auto divide-y divide-[var(--border-subtle)] rounded-lg border border-subtle">
              <button
                type="button"
                class="w-full px-3 py-2 text-left hover:bg-subtle/60 text-ink-secondary"
                @click="applyMoveFolder('')"
              >
                留在原文件夹内（不移动）
              </button>
              <button
                v-for="dir in existingFolders"
                :key="dir"
                type="button"
                class="w-full px-3 py-2 text-left hover:bg-subtle/60 text-ink truncate"
                @click="applyMoveFolder(dir)"
              >
                {{ dir }}
              </button>
            </div>
          </div>
        </div>
        <div class="h-[env(safe-area-inset-bottom)] sm:hidden" />
      </div>
    </div>
  </div>
</template>
