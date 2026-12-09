<script setup>
import { ref, watch, onMounted } from 'vue'
import { api } from '../api/client'
import { displayCIDName, rememberCIDName } from '../api/cidNames'
import ToggleSwitch from './ToggleSwitch.vue'

const props = defineProps({
  pluginId: { type: String, required: true },
  rules: { type: Object, default: null },
  gitPlanCfg: { type: Object, required: true }
})
const emit = defineEmits(['open-picker', 'save-rules', 'save-git', 'saved', 'toast', 'jump-workbench'])

const saving = ref(false)
const testing = ref(false)
const foldingRunning = ref(false)
let loadSeq = 0

// 1. Sources

// 2. Year rules (bound to props.rules)
const yearForm = ref({ delete_before_year: 2020, overridesText: '' })
const quickOverrideYear = ref(new Date().getFullYear())

function parseYearOverrideLines(text) {
  return String(text || '')
    .split('\n')
    .map((l) => l.trim())
    .filter((l) => l.includes('='))
    .map((l) => {
      const i = l.lastIndexOf('=')
      const left = l.slice(0, i).trim()
      const yr = Number(l.slice(i + 1).trim())
      const isCid = /^[1-9]\d{3,}$/.test(left)
      return { left, isCid, year: yr }
    })
    .filter((x) => x.left && Number.isFinite(x.year) && x.year >= 1990 && x.year <= 2099)
}

function pickYearOverrideFolder() {
  emit('open-picker', (f) => {
    if (!f?.cid) return
    if (f.name) rememberCIDName(f.cid, f.name)
    const yr = Number(quickOverrideYear.value)
    const safeYear = Number.isFinite(yr) && yr >= 1990 && yr <= 2099 ? yr : new Date().getFullYear()
    const lines = String(yearForm.value.overridesText || '')
      .split('\n')
      .map((l) => l.trim())
      .filter(Boolean)
    const idx = lines.findIndex((l) => l.split('=')[0].trim() === String(f.cid))
    const entry = `${f.cid}=${safeYear}`
    if (idx >= 0) lines[idx] = entry
    else lines.push(entry)
    yearForm.value.overridesText = lines.join('\n')
  })
}

function removeYearOverrideAt(idx) {
  const rows = parseYearOverrideLines(yearForm.value.overridesText)
  rows.splice(idx, 1)
  yearForm.value.overridesText = rows.map((x) => `${x.left}=${x.year}`).join('\n')
}

// 3. Junk & Dedup (bound to props.rules)
const junkForm = ref({ small_video_mb: 100, ad_keyword_max_mb: 20, ad_exts_text: '', ad_keywords_text: '' })
const newAdExt = ref('')
const newAdKeyword = ref('')

function parseChipList(text, sepRe) {
  return String(text || '').split(sepRe).map((s) => s.trim()).filter(Boolean)
}
function addAdExts() {
  const incoming = parseChipList(newAdExt.value, /[,，\s]+/).map((s) => (s.startsWith('.') ? s.toLowerCase() : '.' + s.toLowerCase()))
  if (!incoming.length) return
  const cur = parseChipList(junkForm.value.ad_exts_text, /[,，\s]+/)
  for (const x of incoming) {
    if (!cur.includes(x)) cur.push(x)
  }
  junkForm.value.ad_exts_text = cur.join(', ')
  newAdExt.value = ''
}
function removeAdExt(idx) {
  const cur = parseChipList(junkForm.value.ad_exts_text, /[,，\s]+/)
  cur.splice(idx, 1)
  junkForm.value.ad_exts_text = cur.join(', ')
}
function addAdKeywords() {
  const incoming = parseChipList(newAdKeyword.value, /[,，\n]+/)
  if (!incoming.length) return
  const cur = parseChipList(junkForm.value.ad_keywords_text, /[,，\n]+/)
  for (const x of incoming) {
    if (!cur.includes(x)) cur.push(x)
  }
  junkForm.value.ad_keywords_text = cur.join('\n')
  newAdKeyword.value = ''
}
function removeAdKeyword(idx) {
  const cur = parseChipList(junkForm.value.ad_keywords_text, /[,，\n]+/)
  cur.splice(idx, 1)
  junkForm.value.ad_keywords_text = cur.join('\n')
}

// 4. Media extensions (bound to props.rules)
const mediaForm = ref({ video: '', image: '', audio: '', archive: '', subtitle: '' })

// 5. Schedules
const schedules = ref([])

// 6. Folding
const folding = ref({ enabled: false, keep_days: 7, parent_cid: '', parent_name: '', targets: [], dest_mode: 'local', dest_root_cid: '', dest_root_name: '', clean_empty: true, archive_title: '历史归档' })

// 7. Telegram
const tg = ref({ enabled: false, bot_token: '', has_token: false, chat_id: '', api_base: '', proxy_url: '', bot_menu: true, notify_done: true, notify_failed: true, notify_archive: true })
const tgNotifyScope = ref('all') // all | partial
function syncTgScope() {
  tgNotifyScope.value = (tg.value.notify_done && tg.value.notify_failed && tg.value.notify_archive) ? 'all' : 'partial'
}
function setTgScope(mode) {
  tgNotifyScope.value = mode
  if (mode === 'all') {
    tg.value.notify_done = true
    tg.value.notify_failed = true
    tg.value.notify_archive = true
  }
}

// 8. Webhook
const wh = ref({ enabled: false, preset: 'bark', url: '', secret: '', has_secret: false, notify_done: true, notify_failed: true, notify_archive: true })
const whNotifyScope = ref('all') // all | partial
function syncWhScope() {
  whNotifyScope.value = (wh.value.notify_done && wh.value.notify_failed && wh.value.notify_archive) ? 'all' : 'partial'
}
function setWhScope(mode) {
  whNotifyScope.value = mode
  if (mode === 'all') {
    wh.value.notify_done = true
    wh.value.notify_failed = true
    wh.value.notify_archive = true
  }
}

// 9. Bark Trigger
const bark = ref({ enabled: false, device_key: '', window_sec: 90, scan_cid: '', scan_name: '', strip_prefix: '', bark_prefix: '', auto_extract: true, forward_url: '' })
const barkMeta = ref({ active_signals: 0, last_signal_at: 0, last_summary: '' })

// 10. API Tokens
const tokens = ref([])
const newTokenName = ref('')
const createdPlainToken = ref('')

// 11. Undo History
const undoRuns = ref([])
const undoLoading = ref(false)
const undoBusyId = ref('')

function syncFromRules() {
  const r = props.rules
  if (!r) return
  yearForm.value = {
    delete_before_year: r.delete_before_year ?? 2020,
    overridesText: (r.folder_year_overrides || [])
      .map((x) => `${x.cid || x.keyword || x.folder}=${x.year}`)
      .join('\n')
  }
  junkForm.value = {
    small_video_mb: r.small_video_mb ?? 100,
    ad_keyword_max_mb: r.ad_keyword_max_mb ?? 20,
    ad_exts_text: (r.ad_exts || []).join(', '),
    ad_keywords_text: (r.ad_keywords || []).join('\n')
  }
  const me = r.media_extensions || {}
  mediaForm.value = {
    video: (me.video || ['.mp4', '.mkv', '.avi', '.mov', '.wmv', '.ts', '.m2ts', '.flv', '.webm']).join(', '),
    image: (me.image || ['.jpg', '.jpeg', '.png', '.webp', '.gif', '.bmp']).join(', '),
    audio: (me.audio || ['.mp3', '.flac', '.wav', '.aac', '.m4a', '.ogg']).join(', '),
    archive: (me.archive || ['.zip', '.rar', '.7z', '.tar', '.gz', '.001']).join(', '),
    subtitle: (me.subtitle || ['.srt', '.ass', '.ssa', '.vtt', '.sub']).join(', ')
  }
}

async function loadPluginData(id) {
  const seq = ++loadSeq
  syncFromRules()
  try {
    if (id === 'schedules') {
      const res = await api('/api/v1/settings/schedules')
      if (seq === loadSeq) schedules.value = res.items || []
    } else if (id === 'folding') {
      const res = await api('/api/v1/settings/folding')
      if (seq === loadSeq) {
        const targets = Array.isArray(res.targets) ? res.targets : (res.parent_cid ? [{ cid: res.parent_cid, name: res.parent_name || '' }] : [])
        folding.value = {
          ...folding.value,
          ...res,
          targets,
          dest_mode: res.dest_mode === 'unified' ? 'unified' : 'local',
          dest_root_cid: res.dest_root_cid || '',
          dest_root_name: res.dest_root_name || ''
        }
      }
    } else if (id === 'telegram') {
      const res = await api('/api/v1/settings/telegram')
      if (seq === loadSeq) { tg.value = { ...tg.value, ...res, bot_token: res.bot_token || '' }; syncTgScope() }
    } else if (id === 'webhook') {
      const res = await api('/api/v1/settings/webhook')
      if (seq === loadSeq) { wh.value = { ...wh.value, ...res, secret: '' }; syncWhScope() }
    } else if (id === 'bark_trigger') {
      const res = await api('/api/v1/settings/bark-trigger')
      if (seq === loadSeq) {
        if (res.config) bark.value = { ...bark.value, ...res.config }
        barkMeta.value = { active_signals: res.active_signals || 0, last_signal_at: res.last_signal_at || 0, last_summary: res.last_summary || '' }
      }
    } else if (id === 'api') {
      const res = await api('/api/v1/settings/tokens')
      if (seq === loadSeq) tokens.value = res.items || []
    } else if (id === 'undo_history') {
      undoLoading.value = true
      try {
        const res = await api('/api/v1/workbench/undo-runs')
        if (seq === loadSeq) undoRuns.value = res.items || []
      } finally {
        if (seq === loadSeq) undoLoading.value = false
      }
    }
  } catch (e) {
    emit('toast', e.message)
  }
}

onMounted(() => loadPluginData(props.pluginId))
watch(() => props.pluginId, (id) => loadPluginData(id))
watch(() => props.rules, () => syncFromRules(), { deep: true })

function saveYearRules() {
  if (!props.rules) return
  const next = JSON.parse(JSON.stringify(props.rules))
  const parsedYear = Number(yearForm.value.delete_before_year)
  next.delete_before_year = Number.isFinite(parsedYear) && parsedYear >= 0 ? parsedYear : 2020
  next.folder_year_overrides = parseYearOverrideLines(yearForm.value.overridesText).map((x) =>
    x.isCid ? { cid: x.left, year: x.year } : { keyword: x.left, year: x.year }
  )
  emit('save-rules', next, '年份与日期规则已保存')
}

function splitTokens(str) {
  return String(str || '').split(/[,，\n]/).map((s) => s.trim()).filter(Boolean)
}

function saveJunkRules() {
  if (!props.rules) return
  const next = JSON.parse(JSON.stringify(props.rules))
  next.small_video_mb = Number(junkForm.value.small_video_mb) || 0
  next.ad_keyword_max_mb = Number(junkForm.value.ad_keyword_max_mb) || 0
  next.ad_exts = splitTokens(junkForm.value.ad_exts_text)
  next.ad_keywords = splitTokens(junkForm.value.ad_keywords_text)
  emit('save-rules', next, '广告过滤与查重规则已保存')
}

function saveMediaExts() {
  if (!props.rules) return
  const next = JSON.parse(JSON.stringify(props.rules))
  next.media_extensions = {
    video: splitTokens(mediaForm.value.video),
    image: splitTokens(mediaForm.value.image),
    audio: splitTokens(mediaForm.value.audio),
    archive: splitTokens(mediaForm.value.archive),
    subtitle: splitTokens(mediaForm.value.subtitle)
  }
  emit('save-rules', next, '媒体文件扩展名已保存')
}

function addSchedule() {
  schedules.value.push({
    id: `sched_${Date.now()}`,
    name: `定时归档 #${schedules.value.length + 1}`,
    enabled: true,
    cron_expr: '0 3 * * *',
    target_cid: '',
    output_root_cid: '',
    depth: 3,
    policy: 'plan_only',
    max_auto_items: 50
  })
}

function removeSchedule(idx) {
  schedules.value.splice(idx, 1)
}

function pickScheduleTarget(idx) {
  emit('open-picker', (f) => {
    schedules.value[idx].target_cid = f.cid
    schedules.value[idx].target_name = f.name
    if (!schedules.value[idx].name || schedules.value[idx].name.startsWith('定时归档')) {
      schedules.value[idx].name = `定时归档：${f.name}`
    }
  })
}

async function saveSchedules() {
  saving.value = true
  try {
    const res = await api('/api/v1/settings/schedules', { method: 'PUT', body: { items: schedules.value } })
    schedules.value = res.items || []
    emit('saved')
    emit('toast', '定时自动归档计划已保存')
  } catch (e) { emit('toast', e.message) }
  finally { saving.value = false }
}

function addFoldingTarget() {
  emit('open-picker', (f) => {
    if (!f?.cid) return
    const list = Array.isArray(folding.value.targets) ? [...folding.value.targets] : []
    if (list.some((t) => t.cid === f.cid)) {
      emit('toast', `目录「${f.name || f.cid}」已在折叠列表中`)
      return
    }
    list.push({ cid: f.cid, name: f.name || '' })
    folding.value.targets = list
  })
}

function removeFoldingTarget(idx) {
  folding.value.targets = (folding.value.targets || []).filter((_, i) => i !== idx)
}

function pickFoldingDestRoot() {
  emit('open-picker', (f) => {
    if (!f?.cid) return
    folding.value.dest_root_cid = f.cid
    folding.value.dest_root_name = f.name || ''
  })
}

async function saveFolding() {
  saving.value = true
  try {
    const res = await api('/api/v1/settings/folding', { method: 'PUT', body: folding.value })
    if (res.config) folding.value = res.config
    if (props.rules) {
      const next = JSON.parse(JSON.stringify(props.rules))
      next.auto_clean_empty_date_shells = !!folding.value.clean_empty
      emit('save-rules', next, '日期目录自动折叠策略已保存')
    } else {
      emit('saved')
    emit('toast', '日期目录自动折叠策略已保存')
    }
  } catch (e) { emit('toast', e.message) }
  finally { saving.value = false }
}

async function saveTelegram() {
  saving.value = true
  try {
    const res = await api('/api/v1/settings/telegram', { method: 'PUT', body: tg.value })
    if (res.config) { tg.value = { ...tg.value, ...res.config, bot_token: res.config.bot_token || '' }; syncTgScope() }
    emit('saved')
    emit('toast', 'Telegram 通知配置已保存')
  } catch (e) { emit('toast', e.message) }
  finally { saving.value = false }
}

async function testTelegram() {
  testing.value = true
  try {
    await api('/api/v1/settings/telegram/test', { method: 'POST' })
    emit('toast', 'Telegram 测试消息已发送，请检查聊天窗口')
  } catch (e) { emit('toast', e.message) }
  finally { testing.value = false }
}

async function saveWebhook() {
  saving.value = true
  try {
    const res = await api('/api/v1/settings/webhook', { method: 'PUT', body: wh.value })
    if (res.config) { wh.value = { ...wh.value, ...res.config, secret: '' }; syncWhScope() }
    emit('saved')
    emit('toast', 'Webhook 回调配置已保存')
  } catch (e) { emit('toast', e.message) }
  finally { saving.value = false }
}

async function testWebhook() {
  testing.value = true
  try {
    await api('/api/v1/settings/webhook/test', { method: 'POST' })
    emit('toast', 'Webhook 测试回调发送成功')
  } catch (e) { emit('toast', e.message) }
  finally { testing.value = false }
}

async function createToken() {
  saving.value = true
  try {
    const res = await api('/api/v1/settings/tokens', { method: 'POST', body: { name: newTokenName.value } })
    createdPlainToken.value = res.token || ''
    newTokenName.value = ''
    await loadPluginData('api')
    emit('saved')
    emit('toast', '已生成新令牌，请立即复制保存')
  } catch (e) { emit('toast', e.message) }
  finally { saving.value = false }
}

const deletingTokenId = ref('')
async function deleteToken(id) {
  if (!id || deletingTokenId.value) return
  if (!window.confirm('确认吊销该外部 API 访问令牌？吊销后使用该令牌的脚本将无法访问。')) return
  deletingTokenId.value = id
  try {
    await api(`/api/v1/settings/tokens/${id}`, { method: 'DELETE' })
    tokens.value = tokens.value.filter((t) => t.id !== id)
    emit('saved')
    emit('toast', '令牌已吊销')
  } catch (e) { emit('toast', e.message) }
  finally { deletingTokenId.value = '' }
}

function formatTimeShort(ts) {
  if (!ts) return '--'
  const d = new Date(ts * 1000)
  return d.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
}

async function rollbackUndoRun(id) {
  if (!id || undoBusyId.value) return
  undoBusyId.value = id
  try {
    const res = await api(`/api/v1/workbench/undo-runs/${id}/rollback`, { method: 'POST', timeoutMs: 120000 })
    emit('toast', `已还原 ${res.restored || 0} 项${res.failed ? `，失败 ${res.failed} 项` : ''}`)
    await loadPluginData('undo_history')
    emit('saved')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    undoBusyId.value = ''
  }
}

async function copyVal(text, label = '已复制') {
  try {
    await navigator.clipboard.writeText(text)
    emit('toast', label)
  } catch {
    emit('toast', '复制失败，请手动选中复制')
  }
}

const sampleCurl = `curl -X POST http://<NAS_IP>:5656/api/v1/tasks/magnet \\
  -H "Content-Type: application/json" \\
  -H "Authorization: Bearer <你的令牌>" \\
  -d '{"text":"magnet:?xt=urn:btih:..."}'`

async function runFoldingNow() {
  foldingRunning.value = true
  try {
    const res = await api('/api/v1/folding/run', { method: 'POST', timeoutMs: 60000 })
    emit('toast', `日期目录折叠完成：共收纳 ${res.moved || 0} 个过期目录`)
  } catch (e) { emit('toast', e.message) }
  finally { foldingRunning.value = false }
}

function resetBarkKey() {
  const bytes = new Uint8Array(12)
  crypto.getRandomValues(bytes)
  bark.value.device_key = 'loom_' + Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')
}

function barkEndpointURL() {
  const base = typeof window !== 'undefined' ? window.location.origin : 'http://<NAS_IP>:5656'
  return `${base}/api/v1/bark/${bark.value.device_key || '<key>'}`
}

async function saveBarkTrigger() {
  saving.value = true
  try {
    const res = await api('/api/v1/settings/bark-trigger', { method: 'PUT', body: bark.value })
    if (res.config) bark.value = { ...bark.value, ...res.config }
    emit('saved')
    emit('toast', 'Bark 联动触发配置已保存')
  } catch (e) { emit('toast', e.message) }
  finally { saving.value = false }
}

async function testBarkTrigger() {
  testing.value = true
  try {
    const res = await api('/api/v1/settings/bark-trigger/test', { method: 'POST' })
    emit('toast', `已模拟收到 Bark 信号，将在 ${res.window_sec || 90} 秒合并窗口到期后触发扫描`)
    await loadPluginData('bark_trigger')
  } catch (e) { emit('toast', e.message) }
  finally { testing.value = false }
}

function save() {
  const id = props.pluginId
  if (id === 'year_rules') return saveYearRules()
  if (id === 'junk') return saveJunkRules()
  if (id === 'media_exts') return saveMediaExts()
  if (id === 'schedules') return saveSchedules()
  if (id === 'folding') return saveFolding()
  if (id === 'ai') return emit('save-git')
  if (id === 'telegram') return saveTelegram()
  if (id === 'webhook') return saveWebhook()
  if (id === 'bark_trigger') return saveBarkTrigger()
}

defineExpose({ save, saving })
</script>

<template>
  <!-- 2. Year Rules -->
  <div v-if="pluginId === 'year_rules'" class="grid grid-cols-1 lg:grid-cols-12 gap-5 items-start">
    <div class="lg:col-span-4 space-y-1.5">
      <label class="block text-sm font-semibold text-ink-secondary">旧资源年份阈值</label>
      <input v-model.number="yearForm.delete_before_year" type="number" min="0" max="2035" class="w-full sm:w-48 h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      <p class="text-xs text-ink-muted">早于该年份的资源归入待删除/旧资源桶；填 0 可关闭旧年份隔离</p>
    </div>
    <div class="lg:col-span-8 space-y-3">
      <div class="flex items-center justify-between gap-2 flex-wrap">
        <label class="block text-sm font-semibold text-ink-secondary">指定目录强制年份映射（格式：<code class="font-mono text-xs px-1 py-0.5 rounded bg-subtle">CID=年份</code>，每行一条）</label>
        <div class="flex items-center gap-1.5">
          <input
            v-model.number="quickOverrideYear"
            type="number"
            min="1990"
            max="2099"
            title="选目录时默认填入的年份"
            class="w-20 h-8 px-2 rounded-lg text-xs font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent"
          />
          <button
            type="button"
            class="h-8 px-3 rounded-lg bg-accent/10 text-accent hover:bg-accent hover:text-accent-fg text-xs font-semibold transition-colors whitespace-nowrap"
            @click="pickYearOverrideFolder"
          >
            + 选择 115 目录
          </button>
        </div>
      </div>
      <textarea
        v-model="yearForm.overridesText"
        rows="4"
        placeholder="3580023465454863623=2026&#10;3578717223914571707=2025"
        class="w-full p-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent"
      ></textarea>
      <p class="text-xs text-ink-muted">
        该 CID 及其子目录下的无年份文件会自动补全此年份并归入对应年份目录（不覆盖文件自身已标注的年份）；点「选择 115 目录」可自动填入 CID。
      </p>
      <div v-if="parseYearOverrideLines(yearForm.overridesText).length" class="flex flex-wrap gap-2 pt-0.5">
        <span
          v-for="(row, idx) in parseYearOverrideLines(yearForm.overridesText)"
          :key="row.left + '_' + idx"
          class="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg text-xs border border-subtle bg-subtle/50 text-ink"
        >
          <span class="font-mono text-ink-secondary">{{ row.left }}</span>
          <span v-if="row.isCid" class="text-ink-muted">({{ displayCIDName(row.left, '', '目录') }})</span>
          <span class="font-semibold text-accent">→ {{ row.year }}年</span>
          <button type="button" class="text-ink-muted hover:text-rose-500 text-sm leading-none ml-0.5" title="移除" @click="removeYearOverrideAt(idx)">×</button>
        </span>
      </div>
    </div>
  </div>

  <div v-else-if="pluginId === 'junk'" class="space-y-5">
    <div class="grid grid-cols-1 md:grid-cols-2 gap-4">
      <div class="rounded-xl border border-subtle bg-subtle/30 p-4 space-y-3">
        <div class="flex items-start justify-between gap-3">
          <div>
            <div class="text-[15px] font-bold text-ink">小视频过滤阈值</div>
            <p class="text-xs text-ink-muted mt-0.5">小于该体积的视频将自动归入待清理</p>
          </div>
          <div class="flex items-center gap-1.5 shrink-0">
            <input v-model.number="junkForm.small_video_mb" type="number" min="0" class="w-24 h-10 px-3 rounded-xl text-base font-mono font-bold text-right border border-subtle bg-surface focus:outline-none focus:border-accent" />
            <span class="text-sm font-semibold text-ink-muted">MB</span>
          </div>
        </div>
        <div class="flex items-center gap-2 flex-wrap">
          <span class="text-xs text-ink-muted">常用预设：</span>
          <button v-for="v in [50, 100, 150, 200]" :key="v" class="px-2.5 py-1 rounded-lg text-xs font-semibold transition" :class="junkForm.small_video_mb === v ? 'bg-accent text-accent-fg' : 'bg-surface border border-subtle text-ink-secondary hover:text-ink'" @click="junkForm.small_video_mb = v">{{ v }} MB</button>
        </div>
      </div>

      <div class="rounded-xl border border-subtle bg-subtle/30 p-4 space-y-3">
        <div class="flex items-start justify-between gap-3">
          <div>
            <div class="text-[15px] font-bold text-ink">含广告词文件体积上限</div>
            <p class="text-xs text-ink-muted mt-0.5">命中广告词且小于此体积的文件才判定为垃圾</p>
          </div>
          <div class="flex items-center gap-1.5 shrink-0">
            <input v-model.number="junkForm.ad_keyword_max_mb" type="number" min="0" class="w-24 h-10 px-3 rounded-xl text-base font-mono font-bold text-right border border-subtle bg-surface focus:outline-none focus:border-accent" />
            <span class="text-sm font-semibold text-ink-muted">MB</span>
          </div>
        </div>
        <div class="flex items-center gap-2 flex-wrap">
          <span class="text-xs text-ink-muted">常用预设：</span>
          <button v-for="v in [10, 20, 50]" :key="v" class="px-2.5 py-1 rounded-lg text-xs font-semibold transition" :class="junkForm.ad_keyword_max_mb === v ? 'bg-accent text-accent-fg' : 'bg-surface border border-subtle text-ink-secondary hover:text-ink'" @click="junkForm.ad_keyword_max_mb = v">{{ v }} MB</button>
        </div>
      </div>
    </div>

    <div class="grid grid-cols-1 lg:grid-cols-12 gap-5 items-start">
      <div class="lg:col-span-5 rounded-xl border border-subtle p-4 space-y-3.5">
        <div class="flex items-center justify-between">
          <div>
            <div class="text-[15px] font-bold text-ink">广告 / 垃圾文件后缀</div>
            <p class="text-xs text-ink-muted mt-0.5">匹配以下后缀自动归入待清理</p>
          </div>
          <span class="text-xs font-mono text-ink-muted">{{ parseChipList(junkForm.ad_exts_text, /[,，\s]+/).length }} 项</span>
        </div>
        <div class="flex gap-2">
          <input v-model="newAdExt" placeholder="输入后缀如 .exe 按回车添加" class="flex-1 h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" @keyup.enter="addAdExts" />
          <button class="shrink-0 h-10 px-4 rounded-xl bg-accent hover:bg-accent-hover text-accent-fg text-sm font-semibold" @click="addAdExts">添加</button>
        </div>
        <div class="flex flex-wrap gap-2">
          <span v-for="(ext, idx) in parseChipList(junkForm.ad_exts_text, /[,，\s]+/)" :key="ext + idx" class="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl text-sm font-mono bg-subtle border border-subtle text-ink">
            <span>{{ ext }}</span>
            <button class="text-ink-muted hover:text-rose-500 text-base leading-none" title="移除" @click="removeAdExt(idx)">×</button>
          </span>
        </div>
      </div>

      <div class="lg:col-span-7 rounded-xl border border-subtle p-4 space-y-3.5">
        <div class="flex items-center justify-between">
          <div>
            <div class="text-[15px] font-bold text-ink">广告关键词胶囊墙</div>
            <p class="text-xs text-ink-muted mt-0.5">支持逗号分隔一次添加多个词，点击 × 即可移除</p>
          </div>
          <span class="text-xs font-mono text-ink-muted">{{ parseChipList(junkForm.ad_keywords_text, /[,，\n]+/).length }} 词</span>
        </div>
        <div class="flex gap-2">
          <input v-model="newAdKeyword" placeholder="输入新广告词（支持逗号一次加多个），按回车添加" class="flex-1 h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" @keyup.enter="addAdKeywords" />
          <button class="shrink-0 h-10 px-4 rounded-xl bg-accent hover:bg-accent-hover text-accent-fg text-sm font-semibold" @click="addAdKeywords">添加</button>
        </div>
        <div class="flex flex-wrap gap-2">
          <span v-for="(kw, idx) in parseChipList(junkForm.ad_keywords_text, /[,，\n]+/)" :key="kw + idx" class="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl text-sm bg-subtle border border-subtle text-ink">
            <span>{{ kw }}</span>
            <button class="text-ink-muted hover:text-rose-500 text-base leading-none" title="移除" @click="removeAdKeyword(idx)">×</button>
          </span>
        </div>
      </div>
    </div>
  </div>

  <!-- 4. Media Extensions -->
  <div v-else-if="pluginId === 'media_exts'" class="space-y-3.5">
    <p class="text-sm text-ink-secondary">逗号分隔，需带英文句点（如 `.mp4, .mkv`），决定扫描时的资源类型识别与套包绑定。</p>
    <div class="grid grid-cols-1 md:grid-cols-2 gap-4">
      <div v-for="field in [
        { key: 'video', label: '视频扩展名' },
        { key: 'image', label: '图片扩展名' },
        { key: 'audio', label: '音频扩展名' },
        { key: 'archive', label: '压缩包扩展名' },
        { key: 'subtitle', label: '字幕/伴随文件扩展名' }
      ]" :key="field.key">
        <label class="block text-sm font-semibold text-ink-secondary mb-1">{{ field.label }}</label>
        <input v-model="mediaForm[field.key]" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
    </div>
  </div>

  <!-- 5. Schedules -->
  <div v-else-if="pluginId === 'schedules'" class="space-y-4">
    <div class="flex items-center justify-between gap-2">
      <p class="text-sm text-ink-secondary">按 Cron 计划定期扫描指定 115 目录，默认「仅生成预览方案」确保安全。</p>
      <button class="shrink-0 h-9 px-3 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold" @click="addSchedule">+ 新建计划</button>
    </div>
    <div v-if="!schedules.length" class="py-6 text-center text-xs text-ink-muted border border-dashed border-subtle rounded-xl">暂无定时归档计划</div>
    <div v-else class="grid grid-cols-1 xl:grid-cols-2 gap-3">
    <div v-for="(sc, i) in schedules" :key="sc.id || i" class="p-3.5 rounded-xl border border-subtle space-y-2.5">
      <div class="flex items-center justify-between gap-2">
        <div class="flex items-center gap-2 flex-1 min-w-0 text-xs font-semibold">
          <input type="checkbox" v-model="sc.enabled" class="w-4 h-4 accent-[rgb(var(--accent))] shrink-0" />
          <input v-model="sc.name" class="flex-1 min-w-0 h-8 px-2 rounded-lg border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent text-xs font-semibold" />
        </div>
        <button class="text-xs text-rose-500 font-semibold" @click="removeSchedule(i)">删除</button>
      </div>
      <div class="grid grid-cols-1 md:grid-cols-3 gap-2 text-xs">
        <input v-model="sc.cron_expr" placeholder="Cron（如 0 3 * * *）" class="h-9 px-2.5 rounded-lg font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
        <div class="flex gap-1">
          <button type="button" :title="sc.target_cid ? `CID: ${sc.target_cid}` : ''" class="flex-1 min-w-0 h-9 px-2.5 rounded-lg text-left border border-subtle bg-subtle/60 hover:border-strong truncate" :class="sc.target_cid ? 'text-ink font-medium' : 'text-ink-muted'" @click="pickScheduleTarget(i)">{{ displayCIDName(sc.target_cid, sc.target_name, '选择 115 源目录') }}</button>
          <button class="shrink-0 px-2 rounded-lg border border-subtle bg-surface hover:border-strong font-semibold" @click="pickScheduleTarget(i)">选目录</button>
        </div>
        <select v-model="sc.policy" class="h-9 px-2.5 rounded-lg border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent">
          <option value="plan_only">仅扫描预览（推荐）</option>
          <option value="auto_safe_only">自动安全执行（≤50项）</option>
        </select>
      </div>
    </div>
    </div>
  </div>

  <!-- 6. Folding -->
  <div v-else-if="pluginId === 'folding'" class="space-y-4">
    <label class="flex items-center gap-2 text-sm font-medium cursor-pointer">
      <ToggleSwitch v-model="folding.enabled" />
      <span>启用日期目录自动折叠（将过期 `YYYY-MM-DD` 目录收纳进历史归档）</span>
    </label>
    <div class="grid grid-cols-1 md:grid-cols-2 gap-4">
      <div>
        <label class="block text-sm font-semibold text-ink-secondary mb-1.5">保留最近几天不折叠</label>
        <input v-model.number="folding.keep_days" type="number" min="1" max="365" class="w-full h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-sm font-semibold text-ink-secondary mb-1.5">归档收纳目录名</label>
        <input v-model="folding.archive_title" placeholder="历史归档" class="w-full h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
    </div>
    <div class="rounded-xl bg-subtle/50 border border-subtle p-3.5 space-y-3">
      <div class="flex items-center justify-between gap-2 flex-wrap">
        <span class="text-sm font-semibold text-ink-secondary">收纳位置模式</span>
        <div class="inline-flex p-0.5 rounded-lg bg-surface border border-subtle gap-0.5 text-xs">
          <button type="button" class="h-7 px-3 rounded-md font-medium transition" :class="folding.dest_mode !== 'unified' ? 'bg-accent text-accent-fg font-semibold' : 'text-ink-secondary hover:text-ink'" @click="folding.dest_mode = 'local'">各自就地（默认）</button>
          <button type="button" class="h-7 px-3 rounded-md font-medium transition" :class="folding.dest_mode === 'unified' ? 'bg-accent text-accent-fg font-semibold' : 'text-ink-secondary hover:text-ink'" @click="folding.dest_mode = 'unified'">统一总目录</button>
        </div>
      </div>
      <div v-if="folding.dest_mode === 'unified'" class="space-y-2 pt-0.5">
        <div class="flex gap-2">
          <button type="button" :title="folding.dest_root_cid ? `CID: ${folding.dest_root_cid}` : ''" class="flex-1 min-w-0 h-10 px-3 rounded-xl text-sm text-left border border-subtle bg-surface hover:border-strong truncate transition" :class="folding.dest_root_cid ? 'text-ink font-medium' : 'text-ink-muted'" @click="pickFoldingDestRoot">{{ displayCIDName(folding.dest_root_cid, folding.dest_root_name, '点击选择 115 统一收纳目录') }}</button>
          <button type="button" class="shrink-0 h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold" @click="pickFoldingDestRoot">选目录</button>
        </div>
        <p class="text-xs text-ink-muted">所有作用父目录统一收纳到此目录；配置多个父目录时会自动按来源目录名分子夹，避免同日期目录重名冲突。</p>
      </div>
      <div v-else class="text-xs text-ink-muted">在每个作用父目录内部各自创建「{{ folding.archive_title || '历史归档' }}/YYYY年/YYYY-MM/」收纳过期日期文件夹。</div>
    </div>
    <div>
      <div class="flex items-center justify-between gap-2 mb-1.5">
        <label class="block text-sm font-semibold text-ink-secondary">作用父目录（支持多目录）</label>
        <button type="button" class="shrink-0 h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold" @click="addFoldingTarget">+ 添加目录</button>
      </div>
      <div v-if="!folding.targets?.length" class="py-4 px-3 text-center text-xs text-ink-muted border border-dashed border-subtle rounded-xl">暂未选择目录，点击右上角「+ 添加目录」可添加多个 115 父目录</div>
      <div v-else class="flex flex-wrap gap-2">
        <span v-for="(t, idx) in folding.targets" :key="t.cid" :title="`CID: ${t.cid}`" class="inline-flex items-center gap-1.5 h-9 pl-3 pr-2 rounded-xl border border-subtle bg-subtle/60 text-sm text-ink font-medium">
          <span class="truncate max-w-[220px]">{{ displayCIDName(t.cid, t.name) }}</span>
          <button type="button" class="w-5 h-5 rounded-md text-ink-muted hover:text-rose-500 hover:bg-rose-500/10 flex items-center justify-center text-xs" @click="removeFoldingTarget(idx)" aria-label="移除目录">×</button>
        </span>
      </div>
    </div>
    <label class="flex items-center gap-2 text-xs text-ink-secondary cursor-pointer">
      <input type="checkbox" v-model="folding.clean_empty" class="w-4 h-4 accent-[rgb(var(--accent))]" />
      <span>归档完成后自动清理搬空的空文件夹（防风控限速，保护系统目录与当天日期目录）</span>
    </label>
    <div class="flex items-center gap-2">
      <button :disabled="foldingRunning" class="h-9 px-4 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold disabled:opacity-50" @click="runFoldingNow">{{ foldingRunning ? '执行中...' : '立即执行一次折叠' }}</button>
    </div>
  </div>

  <!-- 7. AI Helper -->
  <div v-else-if="pluginId === 'ai'" class="space-y-4">
    <p class="text-sm text-ink-secondary leading-relaxed">
      支持在整理中心一键把脱敏目录清单（<code>LOOM1:</code>）推送到 Git 仓库的 <code>trees/</code> 目录，交给外部 AI 按 <code>PROMPT.md</code> 生成整理方案与规则补丁后，再从 <code>plans/</code> 目录一键拉取预览。
    </p>
    <div class="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-4 gap-3">
      <div>
        <label class="block text-xs font-semibold text-ink-secondary mb-1">GitHub 仓库</label>
        <input v-model="gitPlanCfg.repo" placeholder="如 zaiwuli/loom-plans" class="w-full h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-xs font-semibold text-ink-secondary mb-1">分支</label>
        <input v-model="gitPlanCfg.branch" placeholder="main" class="w-full h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-xs font-semibold text-ink-secondary mb-1">目录树上传目录</label>
        <input v-model="gitPlanCfg.trees_dir" placeholder="trees" class="w-full h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-xs font-semibold text-ink-secondary mb-1">AI 方案拉取目录</label>
        <input v-model="gitPlanCfg.plans_dir" placeholder="plans" class="w-full h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
    </div>
    <div class="grid grid-cols-1 md:grid-cols-2 gap-3">
      <div>
        <label class="block text-xs font-semibold text-ink-secondary mb-1">GitHub Token（一键上传目录树与清理仓库需开启 Contents: Read and write 权限）</label>
        <input v-model="gitPlanCfg.token" type="password" :placeholder="gitPlanCfg.has_token ? '已加密保存 Token（留空不变；如需一键上传/清理请确保具备读写权限）' : '填写具备 Contents 读写权限的 GitHub Token（私有库必填）'" class="w-full h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-xs font-semibold text-ink-secondary mb-1">HTTP / SOCKS5 代理（仅 Git 推拉使用，不影响 115 直连）</label>
        <input v-model="gitPlanCfg.proxy_url" :placeholder="gitPlanCfg.effective_proxy_url ? `留空自动复用 Telegram 代理：${gitPlanCfg.effective_proxy_url}` : '留空自动复用 Telegram 代理，或填 http://192.168.1.2:7890（填 direct 强制直连）'" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
    </div>
    <label class="flex items-center gap-2.5 text-sm text-ink-secondary cursor-pointer">
      <ToggleSwitch v-model="gitPlanCfg.auto_clean_after_exec" />
      <span>整理执行完成后自动清理仓库中本次用到的方案（<code>plans/</code>）与目录树（<code>trees/</code>）</span>
    </label>
    <div class="flex items-center gap-2 flex-wrap">
      <button class="h-10 px-4 rounded-xl border border-accent/30 text-accent hover:bg-accent/10 text-sm font-semibold" @click="emit('jump-workbench')">前往整理中心使用 Git 方案</button>
    </div>
  </div>

  <!-- 7.5 Undo History -->
  <div v-else-if="pluginId === 'undo_history'" class="space-y-4">
    <div class="flex items-center justify-between gap-3 flex-wrap">
      <p class="text-sm text-ink-secondary">每次整理工作台的移动与改名批次都会记录在这里（保留近 10 次），随时可一键原样还原。</p>
      <button type="button" :disabled="undoLoading" class="shrink-0 h-9 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold text-ink-secondary hover:text-ink disabled:opacity-50" @click="loadPluginData('undo_history')">
        {{ undoLoading ? '刷新中...' : '刷新记录' }}
      </button>
    </div>
    <div v-if="undoLoading && !undoRuns.length" class="py-10 text-center text-xs text-ink-muted">正在加载撤回记录...</div>
    <div v-else-if="!undoRuns.length" class="py-12 text-center text-xs text-ink-muted rounded-xl border border-dashed border-subtle">
      暂无可撤回的整理记录
    </div>
    <div v-else class="divide-y divide-[var(--border-subtle)] rounded-xl border border-subtle overflow-hidden">
      <div v-for="u in undoRuns" :key="u.id" class="flex items-center justify-between gap-4 p-4 bg-surface hover:bg-subtle/40 transition-colors">
        <div class="min-w-0 space-y-1">
          <div class="text-sm font-semibold text-ink truncate">{{ u.summary }}</div>
          <div class="text-xs text-ink-muted font-mono num-tabular">{{ formatTimeShort(u.created_at) }} · 共 {{ u.count }} 项</div>
        </div>
        <button
          v-if="!u.rolled_back"
          type="button"
          :disabled="!!undoBusyId"
          class="shrink-0 h-9 px-4 rounded-xl bg-amber-600 hover:bg-amber-700 text-white text-xs font-semibold disabled:opacity-50 transition-colors"
          @click="rollbackUndoRun(u.id)"
        >
          {{ undoBusyId === u.id ? '还原中...' : '一键还原' }}
        </button>
        <span v-else class="shrink-0 px-3 py-1 rounded-full text-xs bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 font-medium">
          已还原
        </span>
      </div>
    </div>
  </div>

  <!-- 8. Telegram -->
  <div v-else-if="pluginId === 'telegram'" class="space-y-4">
    <label class="flex items-center gap-2 text-sm font-medium cursor-pointer">
      <ToggleSwitch v-model="tg.enabled" />
      <span>启用 Telegram 机器人推送通知</span>
    </label>
    <div class="grid grid-cols-1 md:grid-cols-2 gap-3">
      <div>
        <label class="block text-sm font-semibold text-ink-secondary mb-1.5">Bot Token</label>
        <input v-model="tg.bot_token" placeholder="123456:ABC-DEF..." class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-sm font-semibold text-ink-secondary mb-1.5">Chat ID</label>
        <input v-model="tg.chat_id" placeholder="个人或群组会话 ID" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-sm font-semibold text-ink-secondary mb-1.5">API 反代地址（可选，国内 NAS 推荐）</label>
        <input v-model="tg.api_base" placeholder="留空直连官方，或填 https://tg-proxy.example.com" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-sm font-semibold text-ink-secondary mb-1.5">HTTP / SOCKS5 代理（可选，仅用于 Telegram 与 Git 方案，不影响 115 直连）</label>
        <input v-model="tg.proxy_url" placeholder="如 http://192.168.1.2:7890 或 socks5://..." class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
    </div>
    <div class="rounded-xl bg-subtle/50 border border-subtle p-3.5 space-y-3">
      <div class="flex items-center justify-between gap-2 flex-wrap">
        <span class="text-sm font-semibold text-ink-secondary">推送事件范围</span>
        <div class="inline-flex p-0.5 rounded-lg bg-surface border border-subtle gap-0.5 text-xs">
          <button type="button" class="h-7 px-3 rounded-md font-medium transition" :class="tgNotifyScope === 'all' ? 'bg-accent text-accent-fg font-semibold' : 'text-ink-secondary hover:text-ink'" @click="setTgScope('all')">全部通知</button>
          <button type="button" class="h-7 px-3 rounded-md font-medium transition" :class="tgNotifyScope === 'partial' ? 'bg-accent text-accent-fg font-semibold' : 'text-ink-secondary hover:text-ink'" @click="setTgScope('partial')">部分通知</button>
        </div>
      </div>
      <div v-if="tgNotifyScope === 'partial'" class="flex items-center gap-4 flex-wrap text-xs pt-1">
        <label class="flex items-center gap-1.5 cursor-pointer"><input type="checkbox" v-model="tg.notify_done" class="w-4 h-4 accent-[rgb(var(--accent))]" /> 离线/解压完成</label>
        <label class="flex items-center gap-1.5 cursor-pointer"><input type="checkbox" v-model="tg.notify_failed" class="w-4 h-4 accent-[rgb(var(--accent))]" /> 任务失败告警</label>
        <label class="flex items-center gap-1.5 cursor-pointer"><input type="checkbox" v-model="tg.notify_archive" class="w-4 h-4 accent-[rgb(var(--accent))]" /> 归档完成汇总</label>
      </div>
      <div v-else class="text-xs text-ink-muted">已选择推送全部事件（离线/解压完成、任务失败告警、归档完成汇总）。</div>
    </div>
    <label class="flex items-center gap-2 text-xs text-ink-secondary cursor-pointer">
      <input type="checkbox" v-model="tg.bot_menu" class="w-4 h-4 accent-[rgb(var(--accent))]" />
      <span>启用机器人快捷指令与按钮面板（支持 /menu、直发磁力/ed2k 离线、/status、/tasks、/retry、/scan、/organize、/fold、/bark、/logs）</span>
    </label>
    <div class="flex items-center gap-2">
      <button :disabled="testing" class="h-10 px-4 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold disabled:opacity-50" @click="testTelegram">{{ testing ? '发送中...' : '发送测试消息' }}</button>
    </div>
  </div>

  <!-- 9. Webhook -->
  <div v-else-if="pluginId === 'webhook'" class="space-y-4">
    <label class="flex items-center gap-2 text-sm font-medium cursor-pointer">
      <ToggleSwitch v-model="wh.enabled" />
      <span>启用 Webhook 通用回调通知</span>
    </label>
    <div class="grid grid-cols-1 md:grid-cols-3 gap-3">
      <div>
        <label class="block text-sm font-semibold text-ink-secondary mb-1.5">推送渠道模板</label>
        <select v-model="wh.preset" class="w-full h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent">
          <option value="bark">Bark (iOS 推送)</option>
          <option value="wecom">企业微信机器人</option>
          <option value="feishu">飞书自定义机器人</option>
          <option value="custom">通用 JSON POST</option>
        </select>
      </div>
      <div class="md:col-span-2">
        <label class="block text-sm font-semibold text-ink-secondary mb-1.5">回调 URL</label>
        <input v-model="wh.url" placeholder="https://api.day.app/<your_key>/ 或企微/飞书 Webhook URL" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
    </div>
    <div class="md:max-w-xl">
      <label class="block text-sm font-semibold text-ink-secondary mb-1.5">回调密钥（可选，通过 X-Webhook-Secret 请求头发送）</label>
      <input v-model="wh.secret" type="password" :placeholder="wh.has_secret ? '已加密保存（留空保持不变）' : '可选签名密钥'" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
    </div>
    <div class="rounded-xl bg-subtle/50 border border-subtle p-3.5 space-y-3">
      <div class="flex items-center justify-between gap-2 flex-wrap">
        <span class="text-sm font-semibold text-ink-secondary">推送事件范围</span>
        <div class="inline-flex p-0.5 rounded-lg bg-surface border border-subtle gap-0.5 text-xs">
          <button type="button" class="h-7 px-3 rounded-md font-medium transition" :class="whNotifyScope === 'all' ? 'bg-accent text-accent-fg font-semibold' : 'text-ink-secondary hover:text-ink'" @click="setWhScope('all')">全部通知</button>
          <button type="button" class="h-7 px-3 rounded-md font-medium transition" :class="whNotifyScope === 'partial' ? 'bg-accent text-accent-fg font-semibold' : 'text-ink-secondary hover:text-ink'" @click="setWhScope('partial')">部分通知</button>
        </div>
      </div>
      <div v-if="whNotifyScope === 'partial'" class="flex items-center gap-4 flex-wrap text-xs pt-1">
        <label class="flex items-center gap-1.5 cursor-pointer"><input type="checkbox" v-model="wh.notify_done" class="w-4 h-4 accent-[rgb(var(--accent))]" /> 任务完成</label>
        <label class="flex items-center gap-1.5 cursor-pointer"><input type="checkbox" v-model="wh.notify_failed" class="w-4 h-4 accent-[rgb(var(--accent))]" /> 异常失败</label>
        <label class="flex items-center gap-1.5 cursor-pointer"><input type="checkbox" v-model="wh.notify_archive" class="w-4 h-4 accent-[rgb(var(--accent))]" /> 归档完成</label>
      </div>
      <div v-else class="text-xs text-ink-muted">已选择推送全部事件（任务完成、异常失败、归档完成）。</div>
    </div>
    <div class="flex items-center gap-2">
      <button :disabled="testing" class="h-10 px-4 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold disabled:opacity-50" @click="testWebhook">{{ testing ? '测试中...' : '发送测试通知' }}</button>
    </div>
  </div>

  <!-- 10. Bark Trigger -->
  <div v-else-if="pluginId === 'bark_trigger'" class="space-y-4">
    <label class="flex items-center gap-2 text-sm font-medium cursor-pointer">
      <ToggleSwitch v-model="bark.enabled" />
      <span>启用 Bark 通知反向联动触发（90 秒合并窗口防抖扫描解压）</span>
    </label>
    <div class="rounded-xl bg-subtle/60 border border-subtle p-3.5 space-y-2">
      <div class="flex items-center justify-between gap-2 text-xs">
        <span class="font-semibold text-ink-secondary">Loom 专属 Bark 接收地址（填到外部脚本/115 监控工具的 Bark 推送处）</span>
        <button class="text-accent hover:underline font-semibold shrink-0" @click="copyVal(barkEndpointURL(), '已复制 Bark 接收地址')">复制地址</button>
      </div>
      <code class="block text-xs font-mono break-all bg-surface px-2.5 py-2 rounded-lg border border-subtle text-ink">{{ barkEndpointURL() }}</code>
      <div class="flex items-center gap-2">
        <input v-model="bark.device_key" placeholder="自定义 Device Key" class="flex-1 min-w-0 h-9 px-3 rounded-lg text-xs font-mono border border-subtle bg-surface focus:outline-none focus:border-accent" />
        <button class="shrink-0 h-9 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold" @click="resetBarkKey">随机重置 Key</button>
      </div>
    </div>
    <div class="grid grid-cols-1 md:grid-cols-3 gap-4">
      <div>
        <label class="block text-sm font-semibold text-ink-secondary mb-1.5">合并防抖窗口（秒，默认 90 秒）</label>
        <input v-model.number="bark.window_sec" type="number" min="10" max="600" class="w-full h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-sm font-semibold text-ink-secondary mb-1.5">剥离虚拟挂载前缀（可选）</label>
        <input v-model="bark.strip_prefix" placeholder="如 /115open（去掉 OpenList/CD2 挂载根名）" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-sm font-semibold text-ink-secondary mb-1.5">路径前缀过滤（可选，留空按通知路径扫描）</label>
        <input v-model="bark.bark_prefix" placeholder="如 /最近接收/AVDB（留空则匹配任意路径）" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
    </div>
    <div>
      <label class="block text-sm font-semibold text-ink-secondary mb-1.5">透传转发至真实 Bark 地址（可选，同步转发到手机）</label>
      <input v-model="bark.forward_url" placeholder="https://api.day.app/<你自己的真实Key>" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
    </div>
    <label class="flex items-center gap-2 text-xs text-ink-secondary cursor-pointer">
      <ToggleSwitch v-model="bark.auto_extract" />
      <span>窗口到期定向刷新发现压缩包时，自动提交 115 云端解压到「解压输出/YYYY-MM-DD/」</span>
    </label>
    <div class="flex items-center justify-between gap-2 flex-wrap pt-1">
      <button :disabled="testing" class="h-9 px-4 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold disabled:opacity-50" @click="testBarkTrigger">{{ testing ? '发送中...' : '模拟收到一条 Bark 信号' }}</button>
      <span v-if="barkMeta.last_summary" class="text-xs text-ink-muted">{{ barkMeta.last_summary }}</span>
    </div>
  </div>

  <!-- 10. API Tokens -->
  <div v-else-if="pluginId === 'api'" class="grid grid-cols-1 lg:grid-cols-12 gap-5 items-start">
    <div class="lg:col-span-7 space-y-4">
      <p class="text-sm text-ink-secondary">生成独立访问令牌用于 iOS 快捷指令、浏览器扩展或 NAS 自动化脚本向 Loom 提交离线任务。</p>
      <div class="flex gap-2">
        <input v-model="newTokenName" placeholder="令牌备注名（如 iPhone 快捷指令）" class="flex-1 min-w-0 h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
        <button :disabled="saving" class="shrink-0 h-10 px-4 rounded-xl bg-accent text-accent-fg text-xs font-semibold disabled:opacity-50" @click="createToken">生成新令牌</button>
      </div>
      <div v-if="createdPlainToken" class="p-3.5 rounded-xl bg-emerald-50 dark:bg-emerald-950/40 border border-emerald-200 dark:border-emerald-800 space-y-2">
        <div class="text-xs font-semibold text-emerald-700 dark:text-emerald-300">新令牌仅显示这一次，请立即复制保存：</div>
        <div class="flex items-center gap-2">
          <code class="flex-1 min-w-0 text-xs font-mono break-all bg-surface px-2.5 py-1.5 rounded-lg border border-emerald-200 dark:border-emerald-800">{{ createdPlainToken }}</code>
          <button class="shrink-0 h-8 px-3 rounded-lg bg-emerald-600 text-white text-xs font-semibold" @click="copyVal(createdPlainToken, '已复制新令牌')">复制</button>
        </div>
      </div>
      <div v-if="!tokens.length" class="py-5 text-center text-xs text-ink-muted border border-dashed border-subtle rounded-xl">暂无外部访问令牌</div>
      <div v-else class="space-y-2">
        <div v-for="t in tokens" :key="t.id" class="flex items-center justify-between gap-2 px-3.5 py-2.5 rounded-xl border border-subtle">
          <div>
            <div class="text-sm font-semibold">{{ t.name }}</div>
            <div class="text-xs font-mono text-ink-muted">{{ t.prefix }}</div>
          </div>
          <button type="button" :disabled="deletingTokenId === t.id" class="text-xs text-rose-500 font-semibold disabled:opacity-50" @click="deleteToken(t.id)">{{ deletingTokenId === t.id ? '吊销中...' : '吊销' }}</button>
        </div>
      </div>
    </div>
    <div class="lg:col-span-5 rounded-xl bg-subtle/60 border border-subtle p-3.5 space-y-2">
      <div class="flex items-center justify-between text-xs font-semibold text-ink-secondary">
        <span>外部提交离线示例（curl / 快捷指令）</span>
        <button class="text-accent hover:underline" @click="copyVal(sampleCurl, '已复制 curl 示例')">复制示例</button>
      </div>
      <pre class="text-xs font-mono overflow-x-auto text-ink-secondary">{{ sampleCurl }}</pre>
    </div>
  </div>
</template>
