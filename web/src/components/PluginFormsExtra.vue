<script setup>
import { ref, computed, watch } from 'vue'
import { api } from '../api/client'
import ToggleSwitch from './ToggleSwitch.vue'
import { copyText as writeClipboard } from '../utils/clipboard'

const props = defineProps({
  pluginId: { type: String, required: true }
})

const emit = defineEmits(['toast', 'reload-all'])

const saving = ref(false)
const testing = ref(false)

const tg = ref({
  enabled: false,
  bot_token: '',
  has_token: false,
  chat_id: '',
  api_base: '',
  proxy_url: '',
  bot_menu: false,
  notify_done: true,
  notify_failed: true
})

const wh = ref({
  enabled: false,
  preset: 'bark',
  url: '',
  secret: '',
  has_secret: false,
  notify_done: true,
  notify_failed: true
})

const bark = ref({
  enabled: false,
  device_key: '',
  window_sec: 90,
  strip_prefix: '',
  bark_prefix: '',
  auto_extract: true,
  forward_url: ''
})
const barkMeta = ref({ active_signals: 0, last_signal_at: 0, last_summary: '' })

const sorterLink = ref({
  enabled: false,
  sorter_url: '',
  self_url: '',
  secret: '',
  has_secret: false,
  notify_on_extract_done: true,
  notify_on_offline_done: false,
  last_paired_at: '',
  last_notify_at: ''
})
const pairing = ref(false)
const pairMsg = ref('')
const pairOk = ref(false)
const generatedSecret = ref('')

function generatePairSecret() {
  const bytes = new Uint8Array(16)
  if (typeof crypto !== 'undefined' && crypto.getRandomValues) {
    crypto.getRandomValues(bytes)
  } else {
    for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256)
  }
  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')
  sorterLink.value.secret = hex
  generatedSecret.value = hex
  copyVal(hex, '已生成 128 位配对码并复制到剪贴板')
}

const tokens = ref([])
const newTokenName = ref('')
const createdPlainToken = ref('')
const deletingTokenId = ref('')

const tgNotifyScope = computed(() => (tg.value.notify_done && tg.value.notify_failed ? 'all' : 'partial'))
const whNotifyScope = computed(() => (wh.value.notify_done && wh.value.notify_failed ? 'all' : 'partial'))

function setTgScope(mode) {
  if (mode === 'all') {
    tg.value.notify_done = true
    tg.value.notify_failed = true
  } else {
    tg.value.notify_done = false
    tg.value.notify_failed = true
  }
}

function setWhScope(mode) {
  if (mode === 'all') {
    wh.value.notify_done = true
    wh.value.notify_failed = true
  } else {
    wh.value.notify_done = false
    wh.value.notify_failed = true
  }
}

async function loadData(id) {
  try {
    if (id === 'telegram') {
      const res = await api('/api/v1/settings/telegram')
      tg.value = { ...tg.value, ...res, bot_token: '' }
    } else if (id === 'webhook') {
      const res = await api('/api/v1/settings/webhook')
      wh.value = { ...wh.value, ...res, secret: '' }
    } else if (id === 'bark_trigger') {
      const res = await api('/api/v1/settings/bark-trigger')
      if (res.config) bark.value = { ...bark.value, ...res.config }
      barkMeta.value = {
        active_signals: res.active_signals || 0,
        last_signal_at: res.last_signal_at || 0,
        last_summary: res.last_summary || ''
      }
    } else if (id === 'sorter_link') {
      const res = await api('/api/v1/settings/sorter-link')
      sorterLink.value = { ...sorterLink.value, ...res, secret: '' }
      pairMsg.value = ''
    } else if (id === 'api') {
      const res = await api('/api/v1/settings/tokens')
      tokens.value = res.items || []
    }
  } catch (e) {
    emit('toast', e.message)
  }
}

watch(
  () => props.pluginId,
  (id) => {
    if (id) loadData(id)
  },
  { immediate: true }
)

async function saveTelegram(clearToken = false) {
  saving.value = true
  try {
    const body = { ...tg.value }
    if (clearToken) {
      body.bot_token = ''
      body.clear_token = true
    }
    const res = await api('/api/v1/settings/telegram', { method: 'PUT', body })
    if (res.config) tg.value = { ...tg.value, ...res.config, bot_token: '' }
    emit('toast', clearToken ? '已清除 Telegram Bot Token' : 'Telegram 机器人配置已加密保存')
    emit('reload-all')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    saving.value = false
  }
}

async function testTelegram() {
  testing.value = true
  try {
    await api('/api/v1/settings/telegram/test', { method: 'POST' })
    emit('toast', 'Telegram 测试消息已发送')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    testing.value = false
  }
}

async function saveWebhook() {
  saving.value = true
  try {
    const res = await api('/api/v1/settings/webhook', { method: 'PUT', body: wh.value })
    if (res.config) wh.value = { ...wh.value, ...res.config, secret: '' }
    emit('toast', 'Webhook 回调配置已保存')
    emit('reload-all')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    saving.value = false
  }
}

async function testWebhook() {
  testing.value = true
  try {
    await api('/api/v1/settings/webhook/test', { method: 'POST' })
    emit('toast', 'Webhook 测试通知已发送')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    testing.value = false
  }
}

async function saveBarkTrigger() {
  saving.value = true
  try {
    const res = await api('/api/v1/settings/bark-trigger', { method: 'PUT', body: bark.value })
    if (res.config) bark.value = { ...bark.value, ...res.config }
    emit('toast', 'Bark 联动触发配置已保存')
    emit('reload-all')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    saving.value = false
  }
}

async function testBarkTrigger() {
  testing.value = true
  try {
    const res = await api('/api/v1/settings/bark-trigger/test', { method: 'POST' })
    emit('toast', `已模拟触发 Bark 信号（窗口 ${res.window_sec || bark.value.window_sec} 秒）`)
    await loadData('bark_trigger')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    testing.value = false
  }
}

function barkEndpointURL() {
  const origin = typeof window !== 'undefined' ? window.location.origin : 'http://nas:5656'
  return `${origin}/api/v1/bark/${bark.value.device_key || '<device_key>'}`
}

function resetBarkKey() {
  const bytes = new Uint8Array(12)
  crypto.getRandomValues(bytes)
  bark.value.device_key = 'loom_' + Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')
}

async function createToken() {
  saving.value = true
  try {
    const res = await api('/api/v1/settings/tokens', { method: 'POST', body: { name: newTokenName.value.trim() } })
    createdPlainToken.value = res.token || ''
    newTokenName.value = ''
    await loadData('api')
    emit('reload-all')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    saving.value = false
  }
}

async function deleteToken(id) {
  deletingTokenId.value = id
  try {
    await api(`/api/v1/settings/tokens/${encodeURIComponent(id)}`, { method: 'DELETE' })
    await loadData('api')
    emit('reload-all')
    emit('toast', '已吊销令牌')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    deletingTokenId.value = ''
  }
}

const sampleCurl = computed(() => {
  const origin = typeof window !== 'undefined' ? window.location.origin : 'http://nas:5656'
  return `# 提交离线链接\ncurl -X POST "${origin}/api/v1/offline/import" \\\n  -H "Authorization: Bearer <TOKEN>" \\\n  -H "Content-Type: application/json" \\\n  -d '{"text":"magnet:?xt=urn:btih:..."}'`
})

async function copyVal(text, okMsg) {
  const ok = await writeClipboard(text)
  emit('toast', ok ? (okMsg || '已复制') : '复制失败，请手动复制')
}

async function saveSorterLink() {
  saving.value = true
  try {
    const res = await api('/api/v1/settings/sorter-link', {
      method: 'PUT',
      body: {
        enabled: sorterLink.value.enabled,
        sorter_url: sorterLink.value.sorter_url.trim(),
        self_url: sorterLink.value.self_url.trim(),
        secret: sorterLink.value.secret.trim(),
        notify_on_extract_done: sorterLink.value.notify_on_extract_done,
        notify_on_offline_done: sorterLink.value.notify_on_offline_done
      }
    })
    sorterLink.value = { ...sorterLink.value, ...res, secret: '' }
    emit('toast', '整理工具联动配置已保存')
    emit('reload-all')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    saving.value = false
  }
}

async function pairWithSorter() {
  if (!sorterLink.value.sorter_url.trim()) {
    emit('toast', '请先填写整理工具的访问地址')
    return
  }
  pairing.value = true
  pairMsg.value = ''
  pairOk.value = false
  try {
    const selfOrigin = sorterLink.value.self_url.trim() || (typeof window !== 'undefined' ? window.location.origin : '')
    const res = await api('/api/v1/settings/sorter-link/pair', {
      method: 'POST',
      body: {
        sorter_url: sorterLink.value.sorter_url.trim(),
        self_url: selfOrigin,
        secret: sorterLink.value.secret.trim(),
        notify_on_extract_done: sorterLink.value.notify_on_extract_done,
        notify_on_offline_done: sorterLink.value.notify_on_offline_done
      }
    })
    if (res.ok) {
      pairOk.value = true
      const modeMap = { queue_only: '仅入队待确认', auto_preview: '自动生成预案', auto_safe: '安全项自动执行' }
      const modeText = modeMap[res.on_notify_mode] || '仅入队待确认'
      pairMsg.value = `配对成功！对方策略：${modeText}${res.cd2_connected ? ' · CD2 已在线' : ''}`
      emit('toast', '已与整理工具完成双向配对')
      await loadData('sorter_link')
      emit('reload-all')
    } else {
      pairOk.value = false
      pairMsg.value = res.error || '配对失败，请检查地址和网络连通性'
      emit('toast', pairMsg.value)
    }
  } catch (e) {
    pairOk.value = false
    pairMsg.value = e.message || '配对请求失败'
    emit('toast', pairMsg.value)
  } finally {
    pairing.value = false
  }
}

function save() {
  if (props.pluginId === 'telegram') return saveTelegram(false)
  if (props.pluginId === 'webhook') return saveWebhook()
  if (props.pluginId === 'bark_trigger') return saveBarkTrigger()
  if (props.pluginId === 'sorter_link') return saveSorterLink()
}

defineExpose({ save, saving })
</script>

<template>
  <!-- 1. Telegram -->
  <div v-if="pluginId === 'telegram'" class="loom-card rounded-2xl p-5 space-y-4">
    <label class="flex items-center gap-2 text-sm font-medium cursor-pointer">
      <ToggleSwitch v-model="tg.enabled" />
      <span>启用 Telegram 机器人推送通知</span>
    </label>
    <div class="grid grid-cols-1 md:grid-cols-2 gap-3">
      <div>
        <div class="flex items-center justify-between mb-1.5">
          <label class="block text-sm font-semibold text-ink-secondary">Bot Token（加密保存，只写不读）</label>
          <button v-if="tg.has_token" type="button" class="text-xs text-rose-500 hover:underline font-semibold" @click="saveTelegram(true)">清除令牌</button>
        </div>
        <input
          v-model="tg.bot_token"
          type="password"
          :placeholder="tg.has_token ? '已加密保存（留空保持不变，输入新值则替换）' : '123456:ABC-DEF...'"
          class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent"
        />
      </div>
      <div>
        <label class="block text-sm font-semibold text-ink-secondary mb-1.5">Chat ID</label>
        <input v-model="tg.chat_id" placeholder="个人或群组会话 ID" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-sm font-semibold text-ink-secondary mb-1.5">API 反代地址（可选）</label>
        <input v-model="tg.api_base" placeholder="留空直连官方，或填 https://tg-proxy.example.com" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-sm font-semibold text-ink-secondary mb-1.5">HTTP / SOCKS5 代理（仅用于 Telegram，不影响 115 直连）</label>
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
      </div>
      <div v-else class="text-xs text-ink-muted">已选择推送全部事件（离线/解压完成、任务失败告警）。</div>
    </div>
    <label class="flex items-center gap-2 text-xs text-ink-secondary cursor-pointer">
      <input type="checkbox" v-model="tg.bot_menu" class="w-4 h-4 accent-[rgb(var(--accent))]" />
      <span>启用机器人快捷指令与按钮面板（支持 /menu、直发链接离线、/status、/tasks、/retry、/cancel、/scan、/bark、/logs、/clearcache）</span>
    </label>
    <div class="flex items-center gap-2">
      <button type="button" :disabled="testing" class="h-10 px-4 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold disabled:opacity-50" @click="testTelegram">{{ testing ? '发送中...' : '发送测试消息' }}</button>
    </div>
  </div>

  <!-- 2. Webhook -->
  <div v-else-if="pluginId === 'webhook'" class="loom-card rounded-2xl p-5 space-y-4">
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
      </div>
      <div v-else class="text-xs text-ink-muted">已选择推送全部事件（任务完成、异常失败）。</div>
    </div>
    <div class="flex items-center gap-2">
      <button type="button" :disabled="testing" class="h-10 px-4 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold disabled:opacity-50" @click="testWebhook">{{ testing ? '测试中...' : '发送测试通知' }}</button>
    </div>
  </div>

  <!-- 3. Bark Trigger -->
  <div v-else-if="pluginId === 'bark_trigger'" class="loom-card rounded-2xl p-5 space-y-4">
    <label class="flex items-center gap-2 text-sm font-medium cursor-pointer">
      <ToggleSwitch v-model="bark.enabled" />
      <span>启用 Bark 通知反向联动触发（90 秒合并窗口防抖扫描解压）</span>
    </label>
    <div class="rounded-xl bg-subtle/60 border border-subtle p-3.5 space-y-2">
      <div class="flex items-center justify-between gap-2 text-xs">
        <span class="font-semibold text-ink-secondary">Loom 专属 Bark 接收地址</span>
        <button type="button" class="text-accent hover:underline font-semibold shrink-0" @click="copyVal(barkEndpointURL(), '已复制 Bark 接收地址')">复制地址</button>
      </div>
      <code class="block text-xs font-mono break-all bg-surface px-2.5 py-2 rounded-lg border border-subtle text-ink">{{ barkEndpointURL() }}</code>
      <div class="flex items-center gap-2">
        <input v-model="bark.device_key" placeholder="自定义 Device Key" class="flex-1 min-w-0 h-9 px-3 rounded-lg text-xs font-mono border border-subtle bg-surface focus:outline-none focus:border-accent" />
        <button type="button" class="shrink-0 h-9 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold" @click="resetBarkKey">随机重置 Key</button>
      </div>
    </div>
    <div class="grid grid-cols-1 md:grid-cols-3 gap-4">
      <div>
        <label class="block text-sm font-semibold text-ink-secondary mb-1.5">合并防抖窗口（秒，10–600）</label>
        <input v-model.number="bark.window_sec" type="number" min="10" max="600" class="w-full h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-sm font-semibold text-ink-secondary mb-1.5">剥离虚拟挂载前缀（可选）</label>
        <input v-model="bark.strip_prefix" placeholder="如 /115open" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-sm font-semibold text-ink-secondary mb-1.5">路径前缀过滤（可选）</label>
        <input v-model="bark.bark_prefix" placeholder="如 /最近接收/AVDB" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
    </div>
    <div>
      <label class="block text-sm font-semibold text-ink-secondary mb-1.5">透传转发至真实 Bark 地址（可选）</label>
      <input v-model="bark.forward_url" placeholder="https://api.day.app/<your_real_key>" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
    </div>
    <label class="flex items-center gap-2 text-xs text-ink-secondary cursor-pointer">
      <ToggleSwitch v-model="bark.auto_extract" />
      <span>窗口到期定向扫描发现压缩包时，自动提交 115 云端解压</span>
    </label>
    <div class="flex items-center justify-between gap-2 flex-wrap pt-1">
      <button type="button" :disabled="testing" class="h-9 px-4 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold disabled:opacity-50" @click="testBarkTrigger">{{ testing ? '发送中...' : '模拟收到一条 Bark 信号' }}</button>
      <span v-if="barkMeta.last_summary" class="text-xs text-ink-muted">{{ barkMeta.last_summary }}</span>
    </div>
  </div>

  <!-- 3.5. 云锦整理 Bidirectional Link -->
  <div v-else-if="pluginId === 'sorter_link'" class="loom-card rounded-2xl p-5 space-y-4">
    <div class="flex items-center justify-between gap-3 flex-wrap">
      <label class="flex items-center gap-2 text-sm font-medium cursor-pointer">
        <ToggleSwitch v-model="sorterLink.enabled" />
        <span>启用与云锦整理的双向联动</span>
      </label>
      <a
        v-if="sorterLink.enabled && sorterLink.sorter_url"
        :href="sorterLink.sorter_url"
        target="_blank"
        rel="noopener noreferrer"
        class="h-8 px-3 rounded-lg border border-accent/30 bg-accent/10 text-accent hover:bg-accent hover:text-accent-fg text-xs font-semibold inline-flex items-center gap-1 transition"
      >
        <span>打开云锦整理 ↗</span>
      </a>
    </div>

    <p class="text-xs text-ink-muted leading-relaxed">
      点击「生成配对码」并复制到云锦整理，填写对方地址后点击「一键配对连接」即可互通。以后你在云锦解压完压缩包，云锦整理会立刻收到新任务提醒（默认仅加入待整理，不自动乱扫网盘）。
    </p>

    <div class="grid grid-cols-1 md:grid-cols-2 gap-3">
      <div>
        <label class="block text-sm font-semibold text-ink-secondary mb-1.5">云锦整理地址</label>
        <input
          v-model="sorterLink.sorter_url"
          placeholder="例如 http://192.168.1.10:5657"
          class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent"
        />
      </div>
      <div>
        <div class="flex items-center justify-between mb-1.5">
          <label class="block text-sm font-semibold text-ink-secondary">配对码（必填，两边保持一致）</label>
          <button type="button" class="text-xs text-accent hover:underline font-semibold" @click="generatePairSecret">生成配对码</button>
        </div>
        <input
          v-model="sorterLink.secret"
          type="password"
          :placeholder="sorterLink.has_secret ? '已加密保存（留空保持不变）' : '点击上方「生成配对码」或手动输入'"
          class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent"
        />
      </div>
    </div>

    <div v-if="generatedSecret" class="p-3 rounded-xl bg-emerald-500/10 border border-emerald-500/30 flex items-center justify-between gap-2 text-xs">
      <div class="min-w-0">
        <div class="font-semibold text-emerald-700 dark:text-emerald-300">已生成新配对码（请复制到云锦整理中粘贴）：</div>
        <code class="font-mono break-all text-ink">{{ generatedSecret }}</code>
      </div>
      <button type="button" class="shrink-0 h-8 px-3 rounded-lg bg-emerald-600 text-white font-semibold" @click="copyVal(generatedSecret, '已复制配对码')">复制</button>
    </div>

    <div>
      <label class="block text-sm font-semibold text-ink-secondary mb-1.5">本机云锦访问地址（可选，留空自动识别）</label>
      <input
        v-model="sorterLink.self_url"
        placeholder="容器跨主机或反代时可填，如 http://192.168.1.10:5656"
        class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent"
      />
    </div>

    <div class="rounded-xl bg-subtle/50 border border-subtle p-3.5 space-y-2.5">
      <div class="text-xs font-semibold text-ink-secondary">何时实时通知云锦整理</div>
      <label class="flex items-center gap-2 text-xs text-ink-secondary cursor-pointer">
        <input type="checkbox" v-model="sorterLink.notify_on_extract_done" class="w-4 h-4 accent-[rgb(var(--accent))]" />
        <span>115 云端解压完成后立刻通知云锦整理（推荐）</span>
      </label>
      <label class="flex items-center gap-2 text-xs text-ink-secondary cursor-pointer">
        <input type="checkbox" v-model="sorterLink.notify_on_offline_done" class="w-4 h-4 accent-[rgb(var(--accent))]" />
        <span>115 离线下载完成后也通知云锦整理（纯视频不需解压时可选）</span>
      </label>
    </div>

    <div class="flex items-center gap-3 flex-wrap pt-1">
      <button
        type="button"
        :disabled="pairing || !sorterLink.sorter_url.trim()"
        class="h-10 px-4 rounded-xl bg-accent hover:bg-accent-hover text-accent-fg text-sm font-semibold disabled:opacity-45 transition"
        @click="pairWithSorter"
      >
        {{ pairing ? '正在握手配对...' : '一键配对连接' }}
      </button>
      <span v-if="sorterLink.last_paired_at" class="text-xs text-ink-muted">
        上次配对：{{ sorterLink.last_paired_at.replace('T', ' ').slice(0, 19) }}
      </span>
    </div>

    <div
      v-if="pairMsg"
      class="rounded-xl px-3.5 py-2.5 text-xs border"
      :class="pairOk ? 'bg-emerald-500/10 border-emerald-500/30 text-emerald-700 dark:text-emerald-300' : 'bg-red-500/10 border-red-500/30 text-red-700 dark:text-red-300'"
    >
      {{ pairMsg }}
    </div>
  </div>

  <!-- 4. API Tokens -->
  <div v-else-if="pluginId === 'api'" class="loom-card rounded-2xl p-5 grid grid-cols-1 lg:grid-cols-12 gap-5 items-start">
    <div class="lg:col-span-7 space-y-4">
      <p class="text-sm text-ink-secondary">生成独立访问令牌用于快捷指令、浏览器脚本或自动化接入。</p>
      <div class="flex gap-2">
        <input v-model="newTokenName" placeholder="令牌备注名（如 快捷指令 / 自动化脚本）" class="flex-1 min-w-0 h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
        <button type="button" :disabled="saving" class="shrink-0 h-10 px-4 rounded-xl bg-accent text-accent-fg text-xs font-semibold disabled:opacity-50" @click="createToken">生成新令牌</button>
      </div>
      <div v-if="createdPlainToken" class="p-3.5 rounded-xl bg-emerald-50 dark:bg-emerald-950/40 border border-emerald-200 dark:border-emerald-800 space-y-2">
        <div class="text-xs font-semibold text-emerald-700 dark:text-emerald-300">新令牌仅显示这一次，请立即复制保存：</div>
        <div class="flex items-center gap-2">
          <code class="flex-1 min-w-0 text-xs font-mono break-all bg-surface px-2.5 py-1.5 rounded-lg border border-emerald-200 dark:border-emerald-800">{{ createdPlainToken }}</code>
          <button type="button" class="shrink-0 h-8 px-3 rounded-lg bg-emerald-600 text-white text-xs font-semibold" @click="copyVal(createdPlainToken, '已复制新令牌')">复制</button>
        </div>
      </div>
      <div v-if="!tokens.length" class="py-5 text-center text-xs text-ink-muted border border-dashed border-subtle rounded-xl">暂无外部访问令牌（当前局域网免鉴权）</div>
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
        <span>外部调用示例</span>
        <button type="button" class="text-accent hover:underline" @click="copyVal(sampleCurl, '已复制 curl 示例')">复制示例</button>
      </div>
      <pre class="text-xs font-mono overflow-x-auto text-ink-secondary">{{ sampleCurl }}</pre>
    </div>
  </div>
</template>
