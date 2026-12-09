<script setup>
import { ref, computed, onMounted } from 'vue'
import { api } from '../api/client'
import { displayCIDName } from '../api/cidNames'
import { getPluginComponent } from '../plugins/registry'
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
  idle: { pill: 'bg-accent/12 text-accent ring-accent/25 font-medium', dot: 'bg-accent' },
  warn: { pill: 'bg-amber-500/15 text-amber-700 dark:text-amber-300 ring-amber-500/30 font-semibold', dot: 'bg-amber-500' },
  off: { pill: 'bg-slate-500/10 text-ink-muted ring-slate-500/20 font-medium', dot: 'bg-slate-400' }
}

const pathCenterRef = ref(null)
const extraFormRef = ref(null)
const customPluginRef = ref(null)

const handoffCfg = ref({ enabled: true, retention_days: 30 })
const handoffDir = ref('')
const legacyExportFile = ref('')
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
    return n > 0 ? { state: 'active', label: `${n} 条（已加密）` } : { state: 'off', label: '暂无密码' }
  }
  if (props.pluginStatuses[id]) return props.pluginStatuses[id]
  return { state: 'idle', label: '已就绪' }
}

const pwdLineModel = computed({
  get: () => props.passwordLines,
  set: (v) => emit('update:passwordLines', v)
})

const activeSaving = computed(() => {
  const id = effectivePlugin.value?.id
  if (id === 'storage') return !!pathCenterRef.value?.saving
  if (['bark_trigger', 'telegram', 'webhook', 'api'].includes(id)) return !!extraFormRef.value?.saving
  return false
})

async function loadHandoffAndMaintenance() {
  try {
    const [hRes, mRes] = await Promise.allSettled([
      api('/api/v1/settings/handoff'),
      api('/api/v1/maintenance/legacy-export')
    ])
    if (hRes.status === 'fulfilled' && hRes.value?.config) {
      handoffCfg.value = hRes.value.config
      handoffDir.value = hRes.value.handoff_dir || ''
    }
    if (mRes.status === 'fulfilled' && mRes.value?.available) {
      legacyExportFile.value = mRes.value.file || ''
    }
  } catch {}
}

onMounted(loadHandoffAndMaintenance)

async function saveHandoff() {
  try {
    const res = await api('/api/v1/settings/handoff', { method: 'PUT', body: handoffCfg.value })
    if (res.config) handoffCfg.value = res.config
    emit('toast', '交接配置已保存')
  } catch (e) {
    emit('toast', e.message)
  }
}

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
  else if (id === 'unpack') {
    emit('save-unpack')
    await saveHandoff()
  } else if (id === 'passwords') emit('save-unpack')
  else if (id === 'storage') pathCenterRef.value?.save?.()
  else if (['bark_trigger', 'telegram', 'webhook'].includes(id)) extraFormRef.value?.save?.()
  else customPluginRef.value?.save?.()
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
      <h2 class="text-xs font-semibold uppercase tracking-wider text-ink-muted px-1">维护与迁移</h2>
      <div class="loom-card rounded-xl p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-3">
        <div>
          <div class="text-sm font-semibold text-ink">本地 7-Zip 缓存维护</div>
          <div class="text-xs text-ink-muted mt-0.5">
            7-Zip：{{ cacheStatus.sevenzip_available ? '已就绪' : '未检测到' }} · 临时缓存 {{ cacheStatus.cache_mb || '0.0' }} MB（{{ cacheStatus.cache_files || 0 }} 个文件）
          </div>
        </div>
        <div class="flex items-center gap-2 shrink-0 flex-wrap">
          <a
            v-if="legacyExportFile"
            href="/api/v1/maintenance/legacy-export?download=1"
            class="h-9 px-3.5 rounded-lg border border-accent/35 bg-accent/10 text-accent hover:bg-accent hover:text-accent-fg text-xs font-semibold inline-flex items-center transition"
          >
            下载旧配置导出（供 loom-sorter 导入）
          </a>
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
          <label for="p115-cookie-input" class="font-semibold text-ink">115 Cookie（AES-256-GCM 加密，只写不读）</label>
          <span v-if="p115Form.has_cookie" class="text-emerald-600 dark:text-emerald-400 font-medium">已设置</span>
        </div>
        <textarea
          id="p115-cookie-input"
          v-model="p115Form.cookie"
          rows="4"
          :placeholder="p115Form.has_cookie ? '已加密保存（留空保持不变，粘贴新 Cookie 则替换）' : '粘贴 UID=...; CID=...; SEID=...'"
          class="w-full p-3.5 rounded-xl font-mono text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent"
        />
      </div>
      <div class="loom-card rounded-2xl divide-y divide-[var(--border-subtle)] overflow-hidden">
        <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
          <div>
            <div class="text-[15px] font-semibold text-ink">云根目录 CID</div>
            <div class="text-xs text-ink-muted mt-0.5">
              作为 115 扫描与目录初始化的默认根锚点<span v-if="p115Form.cloud_root_cid" class="text-accent font-medium"> · {{ displayCIDName(p115Form.cloud_root_cid, p115Form.cloud_root_name) }}</span>
            </div>
          </div>
          <div class="flex gap-2 w-full sm:w-auto">
            <button
              type="button"
              class="flex-1 sm:w-52 h-10 px-3.5 rounded-xl text-sm text-left bg-subtle/60 border border-subtle hover:border-strong flex items-center justify-between gap-2 min-w-0 transition"
              @click="emit('open-picker', (f) => { p115Form.cloud_root_cid = f.cid; p115Form.cloud_root_name = f.name })"
            >
              <span class="truncate" :class="p115Form.cloud_root_cid ? 'text-ink font-medium' : 'text-ink-muted'">
                {{ displayCIDName(p115Form.cloud_root_cid, p115Form.cloud_root_name, '115 根目录（默认）') }}
              </span>
              <span v-if="p115Form.cloud_root_cid" class="text-xs text-ink-muted hover:text-rose-500 px-1" @click.stop="p115Form.cloud_root_cid = ''; p115Form.cloud_root_name = ''">×</span>
            </button>
            <button type="button" class="shrink-0 h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold whitespace-nowrap" @click="emit('open-picker', (f) => { p115Form.cloud_root_cid = f.cid; p115Form.cloud_root_name = f.name })">选目录</button>
          </div>
        </div>
        <div class="p-4 space-y-2 text-xs">
          <div class="text-sm font-semibold text-ink">115 风控状态（只读）</div>
          <div class="grid grid-cols-3 gap-2">
            <div class="rounded-lg bg-subtle/50 border border-subtle p-2.5">
              <div class="text-ink-muted">熔断状态</div>
              <div class="font-semibold mt-0.5" :class="health.p115_risk?.circuit_open ? 'text-red-600' : 'text-emerald-600'">
                {{ health.p115_risk?.circuit_open ? '冷却中' : '正常闭合' }}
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

    <!-- 3. Unpack Policy + Handoff Config -->
    <div v-else-if="effectivePlugin.id === 'unpack'" class="grid grid-cols-1 lg:grid-cols-2 gap-4 items-start">
      <div class="loom-card rounded-2xl divide-y divide-[var(--border-subtle)] overflow-hidden">
        <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
          <div>
            <div class="text-[15px] font-semibold text-ink">默认解压输出目录 CID</div>
            <div class="text-xs text-ink-muted mt-0.5">云解压产物统一落盘到此目录</div>
          </div>
          <div class="flex gap-2 w-full sm:w-auto">
            <button
              type="button"
              class="flex-1 sm:w-52 h-10 px-3.5 rounded-xl text-sm text-left bg-subtle/60 border border-subtle hover:border-strong flex items-center justify-between gap-2 min-w-0 transition"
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
          <div>
            <div class="text-[15px] font-semibold text-ink">解压成功后原包处置</div>
            <div class="text-xs text-ink-muted mt-0.5">云端与本地解压统一复用此策略（默认移入原包留存）</div>
          </div>
          <select :value="unpackForm.original_action" class="h-10 px-3.5 rounded-xl text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" @change="onOriginalActionChange">
            <option value="archive">移入原包留存（推荐）</option>
            <option value="keep">保留在原目录不动</option>
            <option value="delete">解压成功后直接删除原包（高危）</option>
          </select>
        </div>
        <div class="p-4 space-y-2">
          <div class="flex items-center justify-between gap-3">
            <div>
              <div class="text-[15px] font-semibold text-ink">交接清单（Handoff v1）</div>
              <div class="text-xs text-ink-muted mt-0.5">解压完成后原子写入 Manifest 供独立下游工具消费（目录：{{ handoffDir || 'work:/.loom-handoff' }}）</div>
            </div>
            <ToggleSwitch v-model="handoffCfg.enabled" aria-label="启用交接清单" />
          </div>
          <div class="flex items-center justify-between gap-2 pt-1 text-xs">
            <span class="text-ink-muted">Manifest 保留天数（7–90 天，过期仅删清单不动文件）</span>
            <input v-model.number="handoffCfg.retention_days" type="number" min="7" max="90" class="w-24 h-8 px-2.5 rounded-lg font-mono text-xs bg-subtle/60 border border-subtle" />
          </div>
        </div>
      </div>

      <div class="loom-card rounded-2xl divide-y divide-[var(--border-subtle)] overflow-hidden">
        <div class="px-4 py-3.5 flex items-center justify-between gap-4">
          <div>
            <div class="text-[15px] font-semibold text-ink">离线完成后自动接力云解压</div>
            <div class="text-xs text-ink-muted mt-0.5">默认开启，115 离线完成后自动扫描落盘目录并提交压缩包云解压（上限 5 个）</div>
          </div>
          <ToggleSwitch v-model="unpackForm.auto_extract_offline" aria-label="离线完成后自动接力云解压" />
        </div>
        <div class="px-4 py-3.5 flex items-center justify-between gap-4">
          <div>
            <div class="text-[15px] font-semibold text-ink">按当天日期创建子目录（YYYY-MM-DD）</div>
            <div class="text-xs text-ink-muted mt-0.5">默认开启，解压产物落盘到「解压输出/YYYY-MM-DD/」</div>
          </div>
          <ToggleSwitch v-model="unpackForm.output_date_dir" aria-label="按当天日期创建子目录" />
        </div>
        <div class="px-4 py-3.5 flex items-center justify-between gap-4">
          <div>
            <div class="text-[15px] font-semibold text-ink">自动去除多余单层包裹目录（SquashRoot）</div>
            <div class="text-xs text-ink-muted mt-0.5">避免解压后出现多余嵌套目录</div>
          </div>
          <ToggleSwitch v-model="unpackForm.squash_root" aria-label="自动去除多余单层包裹目录" />
        </div>
      </div>
    </div>

    <!-- 4. Password Book (Write-Only) -->
    <div v-else-if="effectivePlugin.id === 'passwords'" class="loom-card rounded-2xl p-5 space-y-3">
      <div class="flex items-center justify-between gap-2 flex-wrap">
        <div class="text-xs text-ink-secondary">
          密码本采用 AES-256-GCM 加密存储且只写不读。当前已保存 <span class="font-mono font-semibold text-ink">{{ unpackForm.password_count || 0 }}</span> 条密码。
        </div>
        <button
          v-if="unpackForm.has_passwords"
          type="button"
          class="h-8 px-3 rounded-lg border border-red-500/30 bg-red-500/10 text-red-600 dark:text-red-400 text-xs font-semibold hover:bg-red-600 hover:text-white transition"
          @click="emit('save-unpack', { clearPasswords: true })"
        >
          清空密码本
        </button>
      </div>
      <textarea
        id="pwd-book-textarea"
        v-model="pwdLineModel"
        rows="12"
        placeholder="留空保存将保留现有密码本；输入新列表（每行一条）并点击「保存」将替换全部密码"
        class="w-full min-h-[38vh] p-4 rounded-xl font-mono text-sm leading-6 bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent resize-y"
      />
    </div>

    <!-- 5. Extra Built-in Modules: bark_trigger / telegram / webhook / api -->
    <PluginFormsExtra
      v-else-if="['bark_trigger', 'telegram', 'webhook', 'api'].includes(effectivePlugin.id)"
      ref="extraFormRef"
      :plugin-id="effectivePlugin.id"
      @toast="(m) => emit('toast', m)"
      @reload-all="emit('reload-all')"
    />

    <!-- 6. Extensible Registry Plugin -->
    <component
      :is="getPluginComponent(effectivePlugin.id)"
      v-else-if="getPluginComponent(effectivePlugin.id)"
      ref="customPluginRef"
      @toast="(m) => emit('toast', m)"
    />

    <!-- High-Risk Delete Original Action Confirmation Modal -->
    <div
      v-if="deleteConfirmOpen"
      role="dialog"
      aria-modal="true"
      class="fixed inset-0 z-50 bg-slate-950/50 backdrop-blur-[2px] flex items-center justify-center p-4"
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
