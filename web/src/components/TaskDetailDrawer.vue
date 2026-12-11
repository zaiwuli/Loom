<script setup>
import { watch, onUnmounted } from 'vue'
import { pushOverlay, popOverlay } from '../utils/overlayStack'
import { displayCIDName } from '../api/cidNames'
import PluginIcon from './PluginIcon.vue'

const props = defineProps({
  task: { type: Object, default: null },
  busy: { type: Boolean, default: false },
  sorterUrl: { type: String, default: '' }
})

function sorterTaskHref(t) {
  if (!props.sorterUrl || !t?.id) return ''
  return `${props.sorterUrl.replace(/\/$/, '')}/?sort_task=${t.id}`
}

function canSort(t) {
  return !!props.sorterUrl && t?.status === 'done' && (!!t.sortable || !!(t.target_cid && t.target_cid !== '0'))
}

const emit = defineEmits(['close', 'resume', 'cancel'])

const STATUS_LABELS = {
  queued: '排队中',
  running: '进行中',
  paused: '暂缓',
  done: '已完成',
  failed: '失败',
  canceled: '已取消'
}

const STAGE_LABELS = {
  offline_submit: '离线提交',
  offline_poll: '离线下载中',
  cloud_extract_queue: '115 云解压排队',
  extract_poll: '115 云解压中',
  local_extract: '本地 7zz 解压',
  done: '已完成'
}

function taskKindLabel(t) {
  return t?.kind === 'extract' ? '解压任务' : '离线任务'
}

function formatTimeShort(ts) {
  if (!ts) return '--'
  const d = new Date(ts * 1000)
  return d.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
}

const OVERLAY_ID = 'task-detail-drawer'

watch(
  () => !!props.task,
  (open) => {
    if (open) {
      pushOverlay(OVERLAY_ID, () => emit('close'))
    } else {
      popOverlay(OVERLAY_ID)
    }
  }
)

onUnmounted(() => {
  popOverlay(OVERLAY_ID)
})
</script>

<template>
  <div
    v-if="task"
    role="dialog"
    aria-modal="true"
    aria-labelledby="task-detail-title"
    class="fixed inset-0 z-40 bg-slate-950/45 backdrop-blur-[2px] flex justify-end items-end sm:items-stretch"
    @click.self="emit('close')"
  >
    <div class="loom-drawer w-full sm:w-[480px] max-w-full h-[85dvh] sm:h-full bg-surface rounded-t-xl sm:rounded-none sm:border-l border-subtle flex flex-col overflow-hidden">
      <div class="px-5 py-4 border-b border-subtle flex items-center justify-between gap-3 shrink-0">
        <div class="flex items-center gap-2 min-w-0">
          <span class="px-2 py-0.5 rounded-md text-xs font-medium bg-subtle border border-subtle text-ink-secondary shrink-0">
            {{ taskKindLabel(task) }}
          </span>
          <span v-if="task.sorter_sorted" class="px-2 py-0.5 rounded-md text-xs font-medium bg-accent/10 text-accent shrink-0">
            已整理
          </span>
          <h2 id="task-detail-title" class="text-lg font-semibold text-ink truncate">
            任务详情 <span class="font-mono num-tabular text-ink-muted">#{{ task.id }}</span>
          </h2>
        </div>
        <button
          type="button"
          aria-label="关闭任务详情抽屉"
          class="w-8 h-8 rounded-lg border border-subtle bg-surface hover:border-strong text-ink-secondary hover:text-ink flex items-center justify-center shrink-0 transition-colors"
          @click="emit('close')"
        >
          <PluginIcon icon="x" class="w-4 h-4" />
        </button>
      </div>

      <div class="flex-1 overflow-y-auto loom-scroll p-5 space-y-4">
        <div>
          <div class="text-xs font-medium text-ink-muted mb-1">任务名称</div>
          <div class="text-sm font-semibold text-ink break-all leading-relaxed">{{ task.title }}</div>
        </div>

        <div class="grid grid-cols-2 gap-3 rounded-lg bg-subtle/45 border border-subtle p-3.5 text-xs">
          <div>
            <span class="text-ink-muted block mb-0.5">当前状态</span>
            <span class="font-semibold text-ink">{{ STATUS_LABELS[task.status] || task.status }}</span>
          </div>
          <div>
            <span class="text-ink-muted block mb-0.5">执行阶段</span>
            <span class="font-semibold text-ink">{{ STAGE_LABELS[task.stage] || task.stage || '--' }}</span>
          </div>
          <div class="col-span-2">
            <span class="text-ink-muted block mb-0.5">目标目录</span>
            <span class="font-medium text-ink break-all">
              {{ task.target_cid ? displayCIDName(task.target_cid, '', '--') : '--' }}
            </span>
          </div>
          <div>
            <span class="text-ink-muted block mb-0.5">创建时间</span>
            <span class="font-mono num-tabular text-ink">{{ formatTimeShort(task.created_at) }}</span>
          </div>
          <div>
            <span class="text-ink-muted block mb-0.5">更新时间</span>
            <span class="font-mono num-tabular text-ink">{{ formatTimeShort(task.updated_at) }}</span>
          </div>
        </div>

        <div>
          <div class="text-xs font-medium text-ink-muted mb-1.5">详细进度信息</div>
          <div class="p-3.5 rounded-lg bg-subtle/45 border border-subtle text-xs text-ink-secondary whitespace-pre-wrap break-all leading-relaxed font-mono">
            {{ task.detail || '暂无详细日志' }}
          </div>
        </div>

        <div v-if="task.source_uri">
          <div class="text-xs font-medium text-ink-muted mb-1.5">来源地址 / 文件标识</div>
          <div class="p-3.5 rounded-lg bg-subtle/45 border border-subtle font-mono text-xs text-ink-secondary break-all leading-relaxed">
            {{ task.source_uri }}
          </div>
        </div>
      </div>

      <div class="px-5 pt-3 pb-[calc(0.75rem+env(safe-area-inset-bottom))] sm:pb-3.5 border-t border-subtle bg-subtle/35 flex items-center justify-end gap-2 flex-wrap shrink-0">
        <a
          v-if="canSort(task)"
          :href="sorterTaskHref(task)"
          target="_blank"
          rel="noopener noreferrer"
          class="h-8 px-3.5 rounded-lg border border-accent/35 bg-accent/10 text-accent hover:bg-accent hover:text-accent-fg text-xs font-semibold whitespace-nowrap transition-colors inline-flex items-center gap-1.5"
          @click="emit('close')"
        >
          <span>{{ task.sorter_sorted ? '再整理' : '去整理' }}</span>
          <PluginIcon icon="externalLink" class="w-3.5 h-3.5" />
        </a>
        <button
          v-if="task.status === 'paused' || task.status === 'failed'"
          type="button"
          :disabled="busy"
          class="h-8 px-3.5 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold whitespace-nowrap transition-colors disabled:opacity-45"
          @click="emit('resume', task.id); emit('close')"
        >
          续跑任务
        </button>
        <button
          v-else-if="task.status === 'running' || task.status === 'queued'"
          type="button"
          :disabled="busy"
          class="h-8 px-3.5 rounded-lg border border-red-500/30 bg-red-500/10 text-red-600 dark:text-red-400 hover:bg-red-600 hover:text-white text-xs font-semibold whitespace-nowrap transition-colors disabled:opacity-45"
          @click="emit('cancel', task.id); emit('close')"
        >
          取消任务
        </button>
      </div>
    </div>
  </div>
</template>
