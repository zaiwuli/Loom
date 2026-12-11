export const STATUS_LABELS = {
  queued: '排队中',
  running: '进行中',
  paused: '暂缓',
  done: '已完成',
  failed: '失败',
  canceled: '已取消'
}

export const STAGE_LABELS = {
  offline_submit: '离线提交',
  offline_poll: '离线下载中',
  cloud_extract_queue: '115 云解压排队',
  extract_poll: '115 云解压中',
  local_extract: '本地 7zz 解压',
  done: '已完成'
}

export function taskKindLabel(t) {
  return t?.kind === 'extract' ? '解压任务' : '离线任务'
}

export function formatTimeShort(ts) {
  if (!ts) return '--'
  const d = new Date(ts * 1000)
  return d.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
}

export function sorterTaskHref(sorterUrl, t) {
  if (!sorterUrl || !t?.id) return ''
  return `${sorterUrl.replace(/\/$/, '')}/?sort_task=${t.id}`
}
