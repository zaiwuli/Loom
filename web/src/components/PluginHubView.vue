<script setup>
import { ref, computed } from 'vue'
import { displayCIDName } from '../api/cidNames'
import PathCenterView from './PathCenterView.vue'
import PluginFormsExtra from './PluginFormsExtra.vue'
import PluginIcon from './PluginIcon.vue'
import ToggleSwitch from './ToggleSwitch.vue'

const props = defineProps({
  plugins: { type: Array, required: true },
  pluginStatuses: { type: Object, default: () => ({}) },
  activePluginId: { type: String, default: '' },
  health: { type: Object, required: true },
  p115Form: { type: Object, required: true },
  unpackForm: { type: Object, required: true },
  savedPasswords: { type: Array, default: () => [] },
  passwordLines: { type: String, default: '' },
  initDirsBusy: { type: Boolean, default: false },
  cacheStatus: { type: Object, default: () => ({ sevenzip_available: false, cache_mb: '0.0', cache_files: 0 }) },
  cacheClearing: { type: Boolean, default: false }
})

const emit = defineEmits([
  'select-plugin',
  'open-picker',
  'toast',
  'save-p115',
  'save-unpack',
  'init-dirs',
  'clear-cache',
  'paths-saved',
  'reload-all',
  'update:passwordLines'
])

const CATEGORY_LABELS = {
  storage: '连接与路径',
  extract: '解压与密码本',
  ingest: '自动触发',
  notify: '集成与通知'
}

const PLUGIN_STATUS_STYLES = {
  active: { pill: 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 ring-emerald-500/30 font-semibold', dot: 'bg-emerald-500' },
  idle: { pill: 'bg-accent/10 text-accent ring-accent/25 font-medium', dot: 'bg-accent' },
  warn: { pill: 'bg-amber-500/15 text-amber-700 dark:text-amber-300 ring-amber-500/30 font-semibold', dot: 'bg-amber-500' },
  off: { pill: 'bg-slate-500/10 text-ink-muted ring-slate-500/20 font-medium', dot: 'bg-slate-400' }
}

const pathCenterRef = ref(null)
const extraFormRef = ref(null)

const deleteConfirmOpen = ref(false)
const deleteConfirmInput = ref('')
const pendingAction = ref('')

const allReadyPlugins = computed(() => props.plugins.filter((p) => p.ready))

const groupedPlugins = computed(() => {
  const order = ['storage', 'extract', 'ingest', 'notify']
  return order
    .map((cat) => ({
      cat,
      label: CATEGORY_LABELS[cat],
      items: allReadyPlugins.value.filter((p) => p.category === cat)
    }))
    .filter((g) => g.items.length > 0)
})

const effectivePlugin = computed(() => {
  if (!props.activePluginId) return null
  return allReadyPlugins.value.find((p) => p.id === props.activePluginId) || null
})

function getPluginStatus(pl) {
  const id = pl?.id || ''
  if (id === 'cloud115') {
    if (props.health.cookie_decrypt_error) return { state: 'warn', label: 'Cookie 解密失败' }
    if (props.health.p115_risk?.circuit_open) return { state: 'warn', label: '风控冷却中' }
    return props.health.p115_connected ? { state: 'active', label: '115 已连接' } : { state: 'warn', label: '未连接' }
  }
  if (id === 'storage') {
    return props.unpackForm.extract_output_cid ? { state: 'active', label: '已设输出目录' } : { state: 'idle', label: '待选输出目录' }
  }
  if (id === 'unpack') {
    return props.unpackForm.output_date_dir ? { state: 'active', label: '按日期输出' } : { state: 'idle', label: '直接输出' }
  }
  if (id === 'passwords') {
    const n = props.unpackForm.password_count || 0
    return n > 0 ? { state: 'active', label: `${n} 条密码` } : { state: 'off', label: '暂无密码' }
  }
  if (props.pluginStatuses[id]) return props.pluginStatuses[id]
  return { state: 'idle', label: '已就绪' }
}

const pwdLineModel = computed({
  get: () => props.passwordLines,
  set: (v) => emit('update:passwordLines', v)
})

const currentPasswords = computed(() => (Array.isArray(props.unpackForm.passwords) ? props.unpackForm.passwords : []))

const passwordsDirty = computed(() => {
  if (pwdLineModel.value.trim().length > 0) return true
  const cur = currentPasswords.value
  const saved = Array.isArray(props.savedPasswords) ? props.savedPasswords : []
  if (cur.length !== saved.length) return true
  for (let i = 0; i < cur.length; i++) {
    if (cur[i] !== saved[i]) return true
  }
  return false
})

function appendDraftPasswords() {
  const lines = pwdLineModel.value
    .split(/\r?\n/)
    .map((x) => x.trim())
    .filter(Boolean)
  if (!lines.length) return
  if (!Array.isArray(props.unpackForm.passwords)) {
    props.unpackForm.passwords = []
  }
  const existing = new Set(props.unpackForm.passwords)
  let added = 0
  let skipped = 0
  for (const pwd of lines) {
    if (existing.has(pwd)) {
      skipped++
      continue
    }
    existing.add(pwd)
    props.unpackForm.passwords.push(pwd)
    added++
  }
  pwdLineModel.value = ''
  if (added === 0 && skipped > 0) {
    emit('toast', '输入的密码已存在，已自动去重')
  } else if (skipped > 0) {
    emit('toast', `已追加 ${added} 条新密码（跳过 ${skipped} 条重复），请点击右上角「保存」`)
  }
}

function removePasswordAt(idx) {
  if (!Array.isArray(props.unpackForm.passwords)) return
  props.unpackForm.passwords.splice(idx, 1)
}

const activeSaving = computed(() => {
  const id = effectivePlugin.value?.id
  if (id === 'storage') return !!pathCenterRef.value?.saving
  if (['bark_trigger', 'sorter_link', 'telegram', 'webhook', 'api'].includes(id)) return !!extraFormRef.value?.saving
  return false
})

function onOriginalActionChange(e) {
  const next = e.target.value
  if (next === 'delete' && props.unpackForm.original_action !== 'delete') {
    pendingAction.value = 'delete'
    deleteConfirmInput.value = ''
    deleteConfirmOpen.value = true
    e.target.value = props.unpackForm.original_action
    return
  }
  props.unpackForm.original_action = next
}

function confirmDeleteAction() {
  if (deleteConfirmInput.value.trim() !== '删除') return
  props.unpackForm.original_action = pendingAction.value || 'delete'
  deleteConfirmOpen.value = false
  deleteConfirmInput.value = ''
}

async function handleSaveActive() {
  const id = effectivePlugin.value?.id
  if (!id) return
  if (id === 'cloud115') emit('save-p115')
  else if (id === 'unpack') emit('save-unpack', { mode: 'unpack' })
  else if (id === 'passwords') emit('save-unpack', { mode: 'passwords' })
  else if (id === 'storage') pathCenterRef.value?.save?.()
  else if (['bark_trigger', 'sorter_link', 'telegram', 'webhook'].includes(id)) extraFormRef.value?.save?.()
}

function refreshPathCenter() {
  pathCenterRef.value?.refresh?.()
}

defineExpose({ refreshPathCenter })
</script>

<template>
  <!-- Settings Hub Overview -->
  <div v-if="!effectivePlugin" class="max-w-5xl mx-auto space-y-6">
    <section v-for="grp in groupedPlugins" :key="grp.cat" class="space-y-2.5">
      <h2 class="text-xs font-semibold uppercase tracking-wider text-ink-muted px-1">{{ grp.label }}</h2>
      <div class="grid grid-cols-1 md:grid-cols-2 gap-3">
        <button
          v-for="pl in grp.items"
          :key="pl.id"
          type="button"
          class="loom-card rounded-xl p-4 text-left hover:border-strong transition flex items-start gap-3.5"
          @click="emit('select-plugin', pl)"
        >
          <div class="w-10 h-10 rounded-xl bg-accent/10 text-accent flex items-center justify-center shrink-0">
            <PluginIcon :icon="pl.icon" class="w-5 h-5" />
          </div>
          <div class="min-w-0 flex-1 space-y-1">
            <div class="flex items-center justify-between gap-2">
              <span class="font-semibold text-sm text-ink truncate">{{ pl.name }}</span>
              <span
                class="shrink-0 inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full text-[11px] ring-1 ring-inset"
                :class="PLUGIN_STATUS_STYLES[getPluginStatus(pl).state]?.pill"
              >
                <span class="w-1.5 h-1.5 rounded-full" :class="PLUGIN_STATUS_STYLES[getPluginStatus(pl).state]?.dot" />
                {{ getPluginStatus(pl).label }}
              </span>
            </div>
            <p class="text-xs text-ink-muted line-clamp-2 leading-relaxed">{{ pl.desc }}</p>
          </div>
        </button>
      </div>
    </section>

    <!-- Maintenance Card -->
    <section class="space-y-2.5">
      <h2 class="text-xs font-semibold uppercase tracking-wider text-ink-muted px-1">维护</h2>
      <div class="loom-card rounded-xl p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-3">
        <div>
          <div class="text-sm font-semibold text-ink">本地 7-Zip 缓存维护</div>
          <div class="text-xs text-ink-muted mt-0.5">
            7-Zip：{{ cacheStatus.sevenzip_available ? '已就绪' : '未检测到' }} · 临时缓存 {{ cacheStatus.cache_mb || '0.0' }} MB（{{ cacheStatus.cache_files || 0 }} 个文件）
          </div>
        </div>
        <div class="flex items-center gap-2 shrink-0 flex-wrap">
          <button
            type="button"
            :disabled="cacheClearing"
            class="h-9 px-3.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold transition disabled:opacity-50"
            @click="emit('clear-cache')"
          >
            {{ cacheClearing ? '清理中...' : '清理缓存' }}
          </button>
        </div>
      </div>
    </section>
  </div>

  <!-- Active Setting Panel -->
  <div v-else class="max-w-5xl mx-auto space-y-4">
    <div class="flex items-center justify-between gap-3 flex-wrap">
      <div class="min-w-0">
        <p class="text-xs text-ink-muted">{{ effectivePlugin.desc }}</p>
      </div>
      <div class="flex items-center gap-2 shrink-0">
        <button
          type="button"
          class="h-9 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold text-ink-secondary hover:text-ink inline-flex items-center gap-1.5 transition"
          @click="emit('select-plugin', null)"
        >
          <PluginIcon icon="arrowLeft" class="w-3.5 h-3.5" />
          <span>返回设置</span>
        </button>
        <button
          v-if="effectivePlugin.id !== 'api'"
          type="button"
          :disabled="activeSaving"
          class="h-9 px-4 rounded-xl bg-accent hover:bg-accent-hover text-accent-fg text-sm font-semibold whitespace-nowrap transition disabled:opacity-50"
          @click="handleSaveActive"
        >
          {{ activeSaving ? '保存中...' : '保存' }}
        </button>
      </div>
    </div>

    <!-- 1. 115 Connection + Read-Only Risk Control Panel -->
    <div v-if="effectivePlugin.id === 'cloud115'" class="grid grid-cols-1 lg:grid-cols-2 gap-4 items-start">
      <div class="loom-card rounded-2xl p-4 space-y-2.5">
        <div class="flex items-center justify-between text-xs">
          <label for="p115-cookie-input" class="font-semibold text-ink">115 Cookie</label>
          <span v-if="p115Form.has_cookie" class="text-emerald-600 dark:text-emerald-400 font-medium">已加密保存</span>
        </div>
        <textarea
          id="p115-cookie-input"
          v-model="p115Form.cookie"
          rows="4"
          :placeholder="p115Form.has_cookie ? '留空保持不变，粘贴新 Cookie 则替换' : '粘贴 UID=...; CID=...; SEID=...'"
          class="w-full p-3.5 rounded-xl font-mono text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent"
        />
      </div>
      <div class="loom-card rounded-2xl p-4 space-y-3 text-xs">
        <div class="text-sm font-semibold text-ink">115 风控状态</div>
        <div class="grid grid-cols-3 gap-2">
          <div class="rounded-lg bg-subtle/50 border border-subtle p-2.5">
            <div class="text-ink-muted">熔断状态</div>
            <div class="font-semibold mt-0.5" :class="health.p115_risk?.circuit_open ? 'text-red-600' : 'text-emerald-600'">
              {{ health.p115_risk?.circuit_open ? '冷却中' : '正常' }}
            </div>
          </div>
          <div class="rounded-lg bg-subtle/50 border border-subtle p-2.5">
            <div class="text-ink-muted">小时预算</div>
            <div class="font-mono font-semibold text-ink mt-0.5">{{ health.p115_risk?.hour_used || 0 }} / {{ health.p115_risk?.hour_limit || 400 }}</div>
          </div>
          <div class="rounded-lg bg-subtle/50 border border-subtle p-2.5">
            <div class="text-ink-muted">日预算</div>
            <div class="font-mono font-semibold text-ink mt-0.5">{{ health.p115_risk?.day_used || 0 }} / {{ health.p115_risk?.day_limit || 2800 }}</div>
          </div>
        </div>
      </div>
    </div>

    <!-- 2. Path & Mount Center -->
    <PathCenterView
      v-else-if="effectivePlugin.id === 'storage'"
      ref="pathCenterRef"
      :init-dirs-busy="initDirsBusy"
      @open-picker="(v) => emit('open-picker', v)"
      @init-dirs="emit('init-dirs')"
      @saved="(v) => emit('paths-saved', v)"
      @toast="(m) => emit('toast', m)"
    />

    <!-- 3. Unpack Policy -->
    <div v-else-if="effectivePlugin.id === 'unpack'" class="grid grid-cols-1 lg:grid-cols-2 gap-4 items-start">
      <div class="loom-card rounded-2xl divide-y divide-[var(--border-subtle)] overflow-hidden">
        <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
          <div class="min-w-0 flex-1">
            <div class="text-[15px] font-semibold text-ink">默认解压输出目录</div>
          </div>
          <div class="flex gap-2 w-full sm:w-72 shrink-0">
            <button
              type="button"
              class="flex-1 h-10 px-3.5 rounded-xl text-sm text-left bg-subtle/60 border border-subtle hover:border-strong flex items-center justify-between gap-2 min-w-0 transition"
              @click="emit('open-picker', (f) => { unpackForm.extract_output_cid = f.cid; unpackForm.extract_output_name = f.name })"
            >
              <span class="truncate" :class="unpackForm.extract_output_cid ? 'text-ink font-medium' : 'text-ink-muted'">
                {{ displayCIDName(unpackForm.extract_output_cid, unpackForm.extract_output_name, '留空则解压至源目录') }}
              </span>
              <span v-if="unpackForm.extract_output_cid" class="text-xs text-ink-muted hover:text-rose-500 px-1" @click.stop="unpackForm.extract_output_cid = ''; unpackForm.extract_output_name = ''">×</span>
            </button>
            <button type="button" class="shrink-0 h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold whitespace-nowrap" @click="emit('open-picker', (f) => { unpackForm.extract_output_cid = f.cid; unpackForm.extract_output_name = f.name })">选目录</button>
          </div>
        </div>
        <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
          <div class="min-w-0 flex-1">
            <div class="text-[15px] font-semibold text-ink">解压成功后原包处置</div>
            <div class="text-xs text-ink-muted mt-0.5">云端与本地通用</div>
            <div
              v-if="unpackForm.original_action === 'archive' && !unpackForm.original_archive_cid"
              class="text-xs text-amber-600 dark:text-amber-400 mt-1"
            >
              未配置「原包留存目录」，请先到「目录与路径中心」选择，否则原包不会移走
            </div>
          </div>
          <select :value="unpackForm.original_action" class="w-full sm:w-72 shrink-0 h-10 px-3.5 rounded-xl text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" @change="onOriginalActionChange">
            <option value="archive">移入原包留存（推荐）</option>
            <option value="keep">保留在原目录</option>
            <option value="delete">直接删除原包（高危）</option>
          </select>
        </div>
      </div>

      <div class="loom-card rounded-2xl divide-y divide-[var(--border-subtle)] overflow-hidden">
        <div class="px-4 py-3.5 flex items-center justify-between gap-4">
          <div class="min-w-0 flex-1">
            <div class="text-[15px] font-semibold text-ink">离线完成后自动接力解压</div>
            <div class="text-xs text-ink-muted mt-0.5">自动扫描并全部加入串行解压队列</div>
          </div>
          <ToggleSwitch v-model="unpackForm.auto_extract_offline" class="shrink-0" aria-label="离线完成后自动接力解压" />
        </div>
        <div class="px-4 py-3.5 flex items-center justify-between gap-4">
          <div class="min-w-0 flex-1">
            <div class="text-[15px] font-semibold text-ink">按当天日期建子目录</div>
            <div class="text-xs text-ink-muted mt-0.5">输出路径：解压输出/YYYY-MM-DD/压缩包名/</div>
          </div>
          <ToggleSwitch v-model="unpackForm.output_date_dir" class="shrink-0" aria-label="按当天日期建子目录" />
        </div>
        <div class="px-4 py-3.5 flex items-center justify-between gap-4">
          <div class="min-w-0 flex-1">
            <div class="text-[15px] font-semibold text-ink">自动提层去套娃</div>
            <div class="text-xs text-ink-muted mt-0.5">单层嵌套子目录自动提层至同名目录</div>
          </div>
          <ToggleSwitch v-model="unpackForm.squash_root" class="shrink-0" aria-label="自动提层去套娃" />
        </div>
      </div>
    </div>

    <!-- 4. Password Book (Plaintext Pills + Append Input) -->
    <div v-else-if="effectivePlugin.id === 'passwords'" class="loom-card rounded-2xl p-5 space-y-4">
      <div class="flex items-center justify-between gap-2 flex-wrap">
        <div class="flex items-center gap-2 flex-wrap text-xs text-ink-secondary">
          <span>
            密码本使用 AES-256-GCM 加密落盘，支持明文查看与随时补充。当前共
            <span class="font-mono font-semibold text-ink">{{ currentPasswords.length }}</span> 条密码。
          </span>
          <span
            v-if="passwordsDirty"
            class="inline-flex items-center px-2 py-0.5 rounded-full text-[11px] font-semibold bg-amber-500/15 text-amber-700 dark:text-amber-300 ring-1 ring-inset ring-amber-500/30"
          >
            有未保存变更
          </span>
        </div>
        <button
          v-if="currentPasswords.length > 0 || unpackForm.has_passwords"
          type="button"
          class="h-8 px-3 rounded-lg border border-red-500/30 bg-red-500/10 text-red-600 dark:text-red-400 text-xs font-semibold hover:bg-red-600 hover:text-white transition"
          @click="emit('save-unpack', { clearPasswords: true })"
        >
          清空密码本
        </button>
      </div>

      <!-- Plaintext Password Pills -->
      <div class="space-y-2">
        <div class="text-xs font-semibold text-ink-muted">已添加密码</div>
        <div
          v-if="currentPasswords.length > 0"
          class="flex flex-wrap gap-2 p-3.5 rounded-xl bg-subtle/40 border border-subtle"
        >
          <span
            v-for="(pwd, idx) in currentPasswords"
            :key="`${pwd}-${idx}`"
            class="inline-flex items-center gap-1.5 max-w-full pl-3 pr-1.5 py-1 rounded-full bg-surface border border-subtle text-sm font-mono text-ink shadow-xs"
          >
            <span class="select-text break-all">{{ pwd }}</span>
            <button
              type="button"
              :aria-label="`删除密码 ${pwd}`"
              title="删除该密码"
              class="w-5 h-5 rounded-full flex items-center justify-center text-ink-muted hover:text-red-600 hover:bg-red-500/10 transition shrink-0"
              @click="removePasswordAt(idx)"
            >
              ×
            </button>
          </span>
        </div>
        <div
          v-else
          class="py-6 px-4 text-center text-xs text-ink-muted rounded-xl border border-dashed border-subtle bg-subtle/20"
        >
          暂无已保存密码，可在下方输入单条密码或粘贴多行密码批量追加
        </div>
      </div>

      <!-- Append Input Box -->
      <div class="space-y-2">
        <label for="pwd-book-textarea" class="block text-xs font-semibold text-ink-muted">
          补充新密码（自动去重，不会覆盖已有密码）
        </label>
        <textarea
          id="pwd-book-textarea"
          v-model="pwdLineModel"
          rows="4"
          placeholder="输入新密码后按 Enter 或点击「添加」追加到上方列表；也支持一次粘贴多行密码批量追加"
          class="w-full p-3.5 rounded-xl font-mono text-sm leading-6 bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent resize-y"
          @keydown.enter.exact.prevent="appendDraftPasswords"
        />
        <div class="flex items-center justify-between gap-3 flex-wrap">
          <p class="text-xs text-ink-muted">
            按 <kbd class="px-1.5 py-0.5 rounded bg-subtle border border-subtle font-mono text-[11px]">Enter</kbd> 快速追加，<kbd class="px-1.5 py-0.5 rounded bg-subtle border border-subtle font-mono text-[11px]">Shift+Enter</kbd> 换行；直接点击右上角「保存」也会自动合并输入框内未添加的密码。
          </p>
          <button
            type="button"
            :disabled="!pwdLineModel.trim()"
            class="h-8 px-3.5 rounded-lg bg-accent/10 text-accent ring-1 ring-inset ring-accent/25 hover:bg-accent hover:text-accent-fg text-xs font-semibold transition disabled:opacity-40"
            @click="appendDraftPasswords"
          >
            + 添加到列表
          </button>
        </div>
      </div>
    </div>

    <!-- 5. Extra Built-in Modules: bark_trigger / sorter_link / telegram / webhook / api -->
    <PluginFormsExtra
      v-else-if="['bark_trigger', 'sorter_link', 'telegram', 'webhook', 'api'].includes(effectivePlugin.id)"
      ref="extraFormRef"
      :plugin-id="effectivePlugin.id"
      @toast="(m) => emit('toast', m)"
      @reload-all="emit('reload-all')"
    />

    <!-- High-Risk Delete Original Action Confirmation Modal -->
    <div
      v-if="deleteConfirmOpen"
      role="dialog"
      aria-modal="true"
      class="fixed inset-0 z-50 bg-slate-950/50 backdrop-blur-[2px] flex items-center justify-center p-4"
      @click.self="deleteConfirmOpen = false"
      @keydown.esc="deleteConfirmOpen = false"
    >
      <div class="w-full max-w-md rounded-2xl bg-surface border border-subtle p-5 space-y-4">
        <h3 class="text-base font-bold text-red-600 dark:text-red-400">高危操作确认：启用解压后删除原包</h3>
        <p class="text-xs text-ink-secondary leading-relaxed">
          启用后，每次解压成功都会删除源压缩包（本地后端为<strong>永久删除且不可恢复</strong>，115 后端移入回收站）。请输入「删除」两个字以确认：
        </p>
        <input
          v-model="deleteConfirmInput"
          placeholder="请输入：删除"
          class="w-full h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-red-500"
        />
        <div class="flex justify-end gap-2">
          <button type="button" class="h-9 px-3.5 rounded-lg border border-subtle text-xs font-semibold" @click="deleteConfirmOpen = false">取消</button>
          <button
            type="button"
            :disabled="deleteConfirmInput.trim() !== '删除'"
            class="h-9 px-3.5 rounded-lg bg-red-600 text-white text-xs font-semibold disabled:opacity-40"
            @click="confirmDeleteAction"
          >
            确认启用
          </button>
        </div>
      </div>
    </div>
  </div>
</template>
