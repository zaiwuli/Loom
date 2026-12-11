<script setup>
import { ref, computed, watch, onMounted, onUnmounted } from 'vue'
import PluginIcon from './PluginIcon.vue'

const props = defineProps({
  tasks: { type: Array, required: true },
  initialLoading: { type: Boolean, default: false },
  busyTaskIds: { type: Object, default: () => ({}) },
  sorterUrl: { type: String, default: '' }
})

function sorterTaskHref(t) {
  if (!props.sorterUrl || !t?.id) return ''
  return `${props.sorterUrl.replace(/\/$/, '')}/?sort_task=${t.id}`
}

const emit = defineEmits([
  'open-import',
  'select-task',
  'refresh',
  'retry-failed',
  'clear-tasks',
  'resume-task',
  'cancel-task'
])

const STATUS_LABELS = {
  queued: '排队中',
  running: '进行中',
  paused: '暂缓',
  done: '已完成',
  failed: '失败',
  canceled: '已取消'
}

const TASK_STAGE_LABELS = {
  offline_submit: '离线提交',
  offline_poll: '离线下载中',
  cloud_extract_queue: '115 云解压排队',
  extract_poll: '115 云解压中',
  local_extract: '本地 7zz 解压',
  done: '已完成'
}

const taskKindFilter = ref('') // '' | extract | offline
const taskStatFilter = ref('') // '' | active | attention | failed | completed
const taskQuery = ref('')
const taskPage = ref(1)
const taskPageSize = ref(20)
const menuOpen = ref(false)
const confirmClearOpen = ref(false)
const menuWrapRef = ref(null)

const taskStats = computed(() => {
  let active = 0
  let attention = 0
  let failed = 0
  let completed = 0
  for (const t of props.tasks) {
    if (t.status === 'running' || t.status === 'queued') active++
    else if (t.status === 'paused') attention++
    else if (t.status === 'failed') failed++
    else if (t.status === 'done') completed++
  }
  return { active, attention, failed, completed }
})

const filteredTasks = computed(() => {
  const q = taskQuery.value.trim().toLowerCase()
  return props.tasks.filter((t) => {
    if (taskKindFilter.value === 'extract' && t.kind !== 'extract') return false
    if (taskKindFilter.value === 'offline' && t.kind === 'extract') return false
    if (taskStatFilter.value === 'active' && t.status !== 'running' && t.status !== 'queued') return false
    if (taskStatFilter.value === 'attention' && t.status !== 'paused') return false
    if (taskStatFilter.value === 'failed' && t.status !== 'failed') return false
    if (taskStatFilter.value === 'completed' && t.status !== 'done') return false
    if (q) {
      const hit =
        (t.title || '').toLowerCase().includes(q) ||
        (t.detail || '').toLowerCase().includes(q)
      if (!hit) return false
    }
    return true
  })
})

const taskTotalPages = computed(() =>
  Math.max(1, Math.ceil(filteredTasks.value.length / (Number(taskPageSize.value) || 20)))
)
watch(taskTotalPages, (tp) => {
  if (taskPage.value > tp) taskPage.value = tp
})

const pagedTasks = computed(() => {
  const size = Number(taskPageSize.value) || 20
  const page = Math.min(Math.max(1, taskPage.value), taskTotalPages.value)
  return filteredTasks.value.slice((page - 1) * size, page * size)
})

function setTaskStatFilter(val) {
  taskStatFilter.value = taskStatFilter.value === val ? '' : val
  taskPage.value = 1
}

function taskKindLabel(t) {
  if (t?.kind === 'extract') return '解压任务'
  return '离线任务'
}

function taskStageLabel(t) {
  return TASK_STAGE_LABELS[t?.stage] || t?.stage || '--'
}

function taskIconName(t) {
  if (t?.kind === 'extract') return 'box'
  return 'import'
}

function formatTimeShort(ts) {
  if (!ts) return '--'
  const d = new Date(ts * 1000)
  return d.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
}

function onDocClick(e) {
  if (menuOpen.value && menuWrapRef.value && !menuWrapRef.value.contains(e.target)) {
    menuOpen.value = false
  }
}

function onKeydown(e) {
  if (e.key === 'Escape') {
    if (confirmClearOpen.value) {
      e.stopImmediatePropagation()
      confirmClearOpen.value = false
    } else if (menuOpen.value) {
      menuOpen.value = false
    }
  }
}

onMounted(() => {
  document.addEventListener('click', onDocClick)
  window.addEventListener('keydown', onKeydown, true)
})

onUnmounted(() => {
  document.removeEventListener('click', onDocClick)
  window.removeEventListener('keydown', onKeydown, true)
})
</script>

<template>
  <div class="space-y-4">
    <!-- 4-Item Unified Clickable Summary Strip (Sole Status Filter) -->
    <div class="grid grid-cols-2 lg:grid-cols-4 gap-3">
      <button
        v-for="c in [
          { k: 'active', label: '进行中', val: taskStats.active, icon: 'activity', tone: 'text-sky-600 dark:text-sky-400 bg-sky-500/10' },
          { k: 'attention', label: '待处理', val: taskStats.attention, icon: 'clock', tone: 'text-amber-600 dark:text-amber-400 bg-amber-500/10' },
          { k: 'failed', label: '处理失败', val: taskStats.failed, icon: 'alert', tone: 'text-red-600 dark:text-red-400 bg-red-500/10' },
          { k: 'completed', label: '已完成', val: taskStats.completed, icon: 'check', tone: 'text-emerald-600 dark:text-emerald-400 bg-emerald-500/10' }
        ]"
        :key="c.k"
        type="button"
        :aria-pressed="taskStatFilter === c.k"
        class="loom-panel rounded-xl px-4 py-3 text-left flex items-center justify-between gap-3 transition-colors duration-150 hover:border-strong"
        :class="taskStatFilter === c.k ? 'border-accent ring-1 ring-inset ring-accent bg-accent/[0.03]' : ''"
        @click="setTaskStatFilter(c.k)"
      >
        <div class="min-w-0">
          <div class="text-xs font-medium text-ink-muted truncate">{{ c.label }}</div>
          <div class="text-2xl font-semibold font-mono num-tabular text-ink mt-0.5">{{ c.val }}</div>
        </div>
        <div class="w-8 h-8 rounded-lg flex items-center justify-center shrink-0" :class="c.tone">
          <PluginIcon :icon="c.icon" class="w-4 h-4" />
        </div>
      </button>
    </div>

    <!-- Structured Task Table Panel -->
    <section class="loom-panel rounded-xl overflow-hidden">
      <!-- Single-Row Toolbar -->
      <div class="px-4 py-3 border-b border-subtle flex items-center justify-between gap-2.5 flex-wrap">
        <div class="flex items-center gap-2 flex-1 min-w-[240px] flex-wrap">
          <div class="inline-flex p-0.5 rounded-lg bg-subtle border border-subtle text-xs shrink-0">
            <button
              v-for="k in [
                { v: '', l: '全部任务' },
                { v: 'extract', l: '解压任务' },
                { v: 'offline', l: '离线任务' }
              ]"
              :key="k.v"
              type="button"
              class="h-7 px-2.5 rounded-md font-medium whitespace-nowrap transition-colors"
              :class="taskKindFilter === k.v ? 'bg-surface text-accent font-semibold shadow-sm' : 'text-ink-secondary hover:text-ink'"
              @click="taskKindFilter = k.v; taskPage = 1"
            >
              {{ k.l }}
            </button>
          </div>
          <div class="relative flex-1 min-w-[180px] max-w-xs">
            <PluginIcon icon="search" class="w-3.5 h-3.5 text-ink-muted absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" />
            <input
              v-model="taskQuery"
              placeholder="搜索文件名、任务名称或详情..."
              class="w-full h-8 pl-8 pr-7 rounded-lg text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:border-accent focus:outline-none transition-colors"
              @input="taskPage = 1"
            />
            <button
              v-if="taskQuery"
              type="button"
              aria-label="清空搜索词"
              class="absolute right-1.5 top-1/2 -translate-y-1/2 w-5 h-5 rounded text-ink-muted hover:text-ink flex items-center justify-center"
              @click="taskQuery = ''; taskPage = 1"
            >
              <PluginIcon icon="x" class="w-3 h-3" />
            </button>
          </div>
          <button
            v-if="taskStatFilter"
            type="button"
            class="h-7 px-2.5 rounded-md text-xs font-medium bg-accent/10 text-accent inline-flex items-center gap-1 whitespace-nowrap"
            @click="taskStatFilter = ''; taskPage = 1"
          >
            <span>已筛: {{ { active: '进行中', attention: '待处理', failed: '处理失败', completed: '已完成' }[taskStatFilter] }}</span>
            <PluginIcon icon="x" class="w-3 h-3" />
          </button>
        </div>

        <div class="flex items-center gap-2 shrink-0">
          <button
            v-if="taskStats.failed > 0"
            type="button"
            class="h-8 px-3 rounded-lg border border-red-500/30 bg-red-500/10 text-red-600 dark:text-red-400 hover:bg-red-600 hover:text-white text-xs font-semibold whitespace-nowrap transition-colors"
            @click="emit('retry-failed')"
          >
            重试失败项 ({{ taskStats.failed }})
          </button>

          <select
            v-model.number="taskPageSize"
            aria-label="每页显示数量"
            class="h-8 px-2.5 rounded-lg border border-subtle bg-surface text-xs text-ink-secondary focus:border-accent focus:outline-none"
            @change="taskPage = 1"
          >
            <option :value="20">20 条/页</option>
            <option :value="50">50 条/页</option>
            <option :value="100">100 条/页</option>
          </select>

          <button
            type="button"
            title="刷新任务列表"
            aria-label="刷新任务列表"
            class="w-8 h-8 rounded-lg border border-subtle bg-surface hover:border-strong text-ink-secondary hover:text-ink flex items-center justify-center transition-colors"
            @click="emit('refresh')"
          >
            <PluginIcon icon="refresh" class="w-3.5 h-3.5" />
          </button>

          <!-- Overflow Menu for Destructive Bulk Clear -->
          <div ref="menuWrapRef" class="relative">
            <button
              type="button"
              aria-label="更多批量操作"
              :aria-expanded="menuOpen"
              class="w-8 h-8 rounded-lg border border-subtle bg-surface hover:border-strong text-ink-secondary hover:text-ink flex items-center justify-center transition-colors"
              @click="menuOpen = !menuOpen"
            >
              <PluginIcon icon="more" class="w-4 h-4" />
            </button>
            <div
              v-if="menuOpen"
              class="loom-overlay absolute right-0 mt-1.5 w-40 rounded-lg bg-surface border border-subtle py-1 z-30 text-xs"
            >
              <button
                type="button"
                class="w-full px-3 py-2 text-left text-ink-secondary hover:bg-subtle hover:text-ink transition-colors"
                @click="menuOpen = false; emit('clear-tasks', 'terminal')"
              >
                清空已结束记录
              </button>
              <button
                type="button"
                class="w-full px-3 py-2 text-left text-red-600 dark:text-red-400 hover:bg-red-500/10 transition-colors"
                @click="menuOpen = false; confirmClearOpen = true"
              >
                清空全部任务
              </button>
            </div>
          </div>
        </div>
      </div>

      <!-- Desktop Table Header -->
      <div class="hidden md:grid md:grid-cols-[minmax(0,1fr)_136px_112px_116px_172px] md:items-center md:gap-4 px-4 h-9 border-b border-subtle bg-subtle/50 text-xs font-medium text-ink-muted">
        <span>任务名称与详情</span>
        <span>类型 / 阶段</span>
        <span class="text-center">状态</span>
        <span class="text-right">更新时间</span>
        <span class="text-right">操作</span>
      </div>

      <!-- Loading Skeleton -->
      <div v-if="initialLoading && !tasks.length" class="divide-y divide-[var(--border-subtle)]">
        <div v-for="i in 5" :key="i" class="px-4 py-3 flex items-center gap-3 animate-pulse">
          <div class="w-8 h-8 rounded-lg bg-subtle shrink-0" />
          <div class="flex-1 space-y-2">
            <div class="h-3.5 bg-subtle rounded w-2/5" />
            <div class="h-3 bg-subtle rounded w-3/5" />
          </div>
        </div>
      </div>

      <!-- Empty State -->
      <div v-else-if="!pagedTasks.length" class="py-16 px-4 text-center space-y-3">
        <div class="w-10 h-10 mx-auto rounded-lg bg-subtle border border-subtle flex items-center justify-center text-ink-muted">
          <PluginIcon icon="tasks" class="w-5 h-5" />
        </div>
        <div class="space-y-1">
          <div class="text-sm font-semibold text-ink">
            {{ tasks.length ? '当前筛选条件下暂无任务' : '暂无任务记录' }}
          </div>
          <p class="text-xs text-ink-muted max-w-sm mx-auto">
            {{ tasks.length ? '可清空筛选关键词或重置状态筛选查看全部记录。' : '点击右上角「新建离线」提交磁力链或种子，或前往解压中心扫描压缩包。' }}
          </p>
        </div>
        <div v-if="!tasks.length" class="pt-1">
          <button
            type="button"
            class="h-8 px-3.5 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold inline-flex items-center gap-1.5 transition-colors"
            @click="emit('open-import')"
          >
            <PluginIcon icon="plus" class="w-3.5 h-3.5" />
            <span>新建离线任务</span>
          </button>
        </div>
      </div>

      <!-- Rows -->
      <div v-else class="divide-y divide-[var(--border-subtle)]">
        <div
          v-for="t in pagedTasks"
          :key="t.id"
          class="px-4 py-3 flex flex-col gap-2.5 md:grid md:grid-cols-[minmax(0,1fr)_136px_112px_116px_172px] md:items-center md:gap-4 hover:bg-subtle/40 transition-colors cursor-pointer"
          @click="emit('select-task', t)"
        >
          <div class="flex items-start gap-3 min-w-0">
            <div
              class="w-8 h-8 rounded-lg shrink-0 flex items-center justify-center border border-subtle bg-subtle/60 text-ink-secondary mt-0.5"
              :class="t.status === 'failed' ? 'text-red-600 dark:text-red-400 border-red-500/20 bg-red-500/10' : ''"
            >
              <PluginIcon :icon="taskIconName(t)" class="w-4 h-4" />
            </div>
            <div class="min-w-0 flex-1">
              <div class="text-sm font-medium text-ink truncate" :title="t.title">{{ t.title }}</div>
              <div class="text-xs text-ink-muted line-clamp-1 mt-0.5">{{ t.detail || '暂无详细日志' }}</div>
            </div>
          </div>

          <div class="hidden md:block text-xs min-w-0">
            <div class="font-medium text-ink-secondary truncate">{{ taskKindLabel(t) }}</div>
            <div v-if="taskStageLabel(t) !== (STATUS_LABELS[t.status] || t.status)" class="text-ink-muted truncate mt-0.5">{{ taskStageLabel(t) }}</div>
          </div>

          <div class="flex items-center justify-between md:contents" @click.stop>
            <div class="md:flex md:justify-center md:flex-wrap md:gap-1">
              <span
                class="inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full text-xs font-medium whitespace-nowrap"
                :class="{
                  'bg-sky-500/10 text-sky-700 dark:text-sky-300': t.status === 'running' || t.status === 'queued',
                  'bg-amber-500/10 text-amber-700 dark:text-amber-300': t.status === 'paused',
                  'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300': t.status === 'done',
                  'bg-red-500/10 text-red-700 dark:text-red-300': t.status === 'failed',
                  'bg-subtle text-ink-muted': t.status === 'canceled'
                }"
              >
                <span
                  class="w-1.5 h-1.5 rounded-full shrink-0"
                  :class="{
                    'bg-sky-500 animate-pulse': t.status === 'running' || t.status === 'queued',
                    'bg-amber-500': t.status === 'paused',
                    'bg-emerald-500': t.status === 'done',
                    'bg-red-500': t.status === 'failed',
                    'bg-ink-muted/60': t.status === 'canceled'
                  }"
                />
                {{ STATUS_LABELS[t.status] || t.status }}
              </span>
              <span
                v-if="t.sorter_sorted"
                class="inline-flex items-center px-2 py-0.5 rounded-full text-[11px] font-medium bg-accent/10 text-accent whitespace-nowrap"
              >
                已整理
              </span>
            </div>

            <span class="text-xs font-mono num-tabular text-ink-muted md:text-right whitespace-nowrap">
              {{ formatTimeShort(t.updated_at || t.created_at) }}
            </span>

            <div class="flex items-center justify-end gap-1.5 shrink-0">
              <a
                v-if="sorterUrl && t.status === 'done' && (t.sortable || (t.target_cid && t.target_cid !== '0'))"
                :href="sorterTaskHref(t)"
                target="_blank"
                rel="noopener noreferrer"
                class="h-7 px-2.5 rounded-md border border-accent/35 bg-accent/10 text-accent hover:bg-accent hover:text-accent-fg text-xs font-medium inline-flex items-center gap-1 whitespace-nowrap transition-colors"
                @click.stop
              >
                <span>{{ t.sorter_sorted ? '再整理' : '去整理' }}</span>
                <PluginIcon icon="externalLink" class="w-3 h-3" />
              </a>
              <button
                type="button"
                class="h-7 px-2.5 rounded-md border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink-secondary hover:text-ink whitespace-nowrap transition-colors"
                @click="emit('select-task', t)"
              >
                详情
              </button>
              <button
                v-if="t.status === 'paused' || t.status === 'failed'"
                type="button"
                :disabled="!!busyTaskIds[t.id]"
                class="h-7 px-2.5 rounded-md border border-accent/35 bg-accent/10 text-accent hover:bg-accent hover:text-accent-fg text-xs font-medium whitespace-nowrap transition-colors disabled:opacity-45"
                @click="emit('resume-task', t.id)"
              >
                续跑
              </button>
              <button
                v-else-if="t.status === 'running' || t.status === 'queued'"
                type="button"
                :disabled="!!busyTaskIds[t.id]"
                class="h-7 px-2.5 rounded-md border border-subtle bg-surface text-ink-secondary hover:text-red-600 hover:border-red-500/30 hover:bg-red-500/10 text-xs font-medium whitespace-nowrap transition-colors disabled:opacity-45"
                @click="emit('cancel-task', t.id)"
              >
                取消
              </button>
            </div>
          </div>
        </div>
      </div>

      <!-- Pagination Footer -->
      <div class="px-4 py-2.5 border-t border-subtle bg-subtle/25 flex items-center justify-between text-xs text-ink-muted">
        <span>共 <span class="font-mono num-tabular text-ink font-medium">{{ filteredTasks.length }}</span> 条任务</span>
        <div class="flex items-center gap-2">
          <button
            type="button"
            :disabled="taskPage <= 1"
            class="h-7 px-2.5 rounded-md border border-subtle bg-surface font-medium hover:border-strong disabled:opacity-40 whitespace-nowrap transition-colors"
            @click="taskPage--"
          >
            上一页
          </button>
          <span class="font-mono num-tabular text-ink-secondary">{{ taskPage }} / {{ taskTotalPages }}</span>
          <button
            type="button"
            :disabled="taskPage >= taskTotalPages"
            class="h-7 px-2.5 rounded-md border border-subtle bg-surface font-medium hover:border-strong disabled:opacity-40 whitespace-nowrap transition-colors"
            @click="taskPage++"
          >
            下一页
          </button>
        </div>
      </div>
    </section>

    <!-- Confirm Clear All Tasks Modal -->
    <div
      v-if="confirmClearOpen"
      role="dialog"
      aria-modal="true"
      aria-labelledby="clear-tasks-title"
      class="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/50 backdrop-blur-[2px] p-4"
      @click.self="confirmClearOpen = false"
    >
      <div class="loom-overlay w-full max-w-md bg-surface rounded-xl border border-subtle overflow-hidden">
        <div class="px-5 py-3.5 border-b border-subtle flex items-center justify-between">
          <h3 id="clear-tasks-title" class="font-semibold text-lg text-ink">确认清空全部任务</h3>
          <button
            type="button"
            aria-label="关闭确认弹窗"
            class="w-7 h-7 rounded-md border border-subtle text-ink-secondary hover:text-ink flex items-center justify-center"
            @click="confirmClearOpen = false"
          >
            <PluginIcon icon="x" class="w-4 h-4" />
          </button>
        </div>
        <div class="p-5">
          <p class="text-sm text-ink-secondary leading-relaxed">
            仅清空云锦本地的任务列表记录，不会删除 115 网盘或 NAS 本地硬盘中的任何文件。
          </p>
        </div>
        <div class="px-5 py-3 border-t border-subtle bg-subtle/35 flex justify-end gap-2">
          <button
            type="button"
            class="h-8 px-3.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink-secondary"
            @click="confirmClearOpen = false"
          >
            取消
          </button>
          <button
            type="button"
            class="h-8 px-4 rounded-lg bg-red-600 hover:bg-red-700 text-white text-xs font-semibold transition-colors"
            @click="confirmClearOpen = false; emit('clear-tasks', 'all')"
          >
            确认清空
          </button>
        </div>
      </div>
    </div>
  </div>
</template>
