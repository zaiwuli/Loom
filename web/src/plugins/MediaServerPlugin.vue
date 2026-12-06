<script setup>
import { ref, onMounted } from 'vue'
import { api } from '../api/client'
import ToggleSwitch from '../components/ToggleSwitch.vue'

defineProps({
  plugin: { type: Object, required: true }
})
const emit = defineEmits(['toast', 'saved'])

const saving = ref(false)
const testing = ref(false)
const form = ref({
  enabled: false,
  server_type: 'jellyfin',
  endpoint: '',
  api_key: '',
  has_api_key: false,
  refresh_on_archive: true,
  refresh_on_extract: true
})

async function load() {
  try {
    const res = await api('/api/v1/plugins/media-server')
    form.value = {
      ...form.value,
      ...res,
      api_key: ''
    }
  } catch (e) {
    emit('toast', e.message)
  }
}

onMounted(load)

async function save() {
  saving.value = true
  try {
    const res = await api('/api/v1/plugins/media-server', { method: 'PUT', body: form.value })
    if (res.config) {
      form.value = { ...form.value, ...res.config, api_key: '' }
    }
    emit('saved')
    emit('toast', '媒体库自动刷新配置已保存')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    saving.value = false
  }
}

async function testRefresh() {
  testing.value = true
  try {
    await api('/api/v1/plugins/media-server/refresh', { method: 'POST' })
    emit('toast', '已成功通知媒体服务器刷新媒体库')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    testing.value = false
  }
}

defineExpose({ save, saving })
</script>

<template>
  <div class="loom-card rounded-2xl divide-y divide-[var(--border-subtle)] overflow-hidden">
    <div class="px-4 py-3.5 flex items-center justify-between gap-4">
      <div>
        <div class="text-[13px] font-medium text-ink">启用媒体库自动刷新</div>
        <div class="text-xs text-ink-muted mt-0.5">归档或解压完成后自动通知 Jellyfin / Emby 扫描入库（30 秒防抖合并）</div>
      </div>
      <ToggleSwitch v-model="form.enabled" />
    </div>

    <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
      <div>
        <div class="text-[13px] font-medium text-ink">媒体服务器类型</div>
        <div class="text-xs text-ink-muted mt-0.5">两者均兼容标准 `/Library/Refresh` 与 `X-Emby-Token` 协议</div>
      </div>
      <select v-model="form.server_type" class="w-44 h-9 px-3 rounded-lg text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent">
        <option value="jellyfin">Jellyfin</option>
        <option value="emby">Emby</option>
      </select>
    </div>

    <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
      <div>
        <div class="text-[13px] font-medium text-ink">服务器地址</div>
        <div class="text-xs text-ink-muted mt-0.5">填写内网或 Docker 同网段地址（如 http://192.168.1.10:8096）</div>
      </div>
      <input v-model="form.endpoint" placeholder="http://192.168.1.10:8096" class="w-full sm:w-64 h-9 px-3 rounded-lg font-mono text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
    </div>

    <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
      <div>
        <div class="text-[13px] font-medium text-ink">API Key（AES-256-GCM 加密保存）</div>
        <div class="text-xs text-ink-muted mt-0.5">
          {{ form.has_api_key ? '已加密保存（留空保持不变；修改服务器域名时会自动清空旧密钥）' : '在 Jellyfin/Emby 控制台 → API 密钥中创建' }}
        </div>
      </div>
      <input v-model="form.api_key" type="password" :placeholder="form.has_api_key ? '已保存（留空不变）' : '粘贴 API Key'" class="w-full sm:w-64 h-9 px-3 rounded-lg font-mono text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
    </div>

    <div class="px-4 py-3.5 flex items-center justify-between gap-4">
      <div>
        <div class="text-[13px] font-medium text-ink">归档完成后自动刷新</div>
        <div class="text-xs text-ink-muted mt-0.5">整理工作台或定时归档执行完毕后自动通知媒体库</div>
      </div>
      <ToggleSwitch v-model="form.refresh_on_archive" />
    </div>

    <div class="px-4 py-3.5 flex items-center justify-between gap-4">
      <div>
        <div class="text-[13px] font-medium text-ink">解压完成后自动刷新</div>
        <div class="text-xs text-ink-muted mt-0.5">云解压或 NAS 本地 7zz 解压完成后自动通知媒体库</div>
      </div>
      <ToggleSwitch v-model="form.refresh_on_extract" />
    </div>

    <div class="p-4 flex items-center justify-between gap-3 bg-subtle/20">
      <span class="text-xs text-ink-muted">保存配置后可点击右侧按钮验证连接与权限</span>
      <button :disabled="testing" class="shrink-0 h-9 px-4 rounded-lg border border-subtle bg-surface hover:border-accent hover:text-accent text-xs font-semibold transition disabled:opacity-50" @click="testRefresh">
        {{ testing ? '刷新中...' : '立即测试刷新媒体库' }}
      </button>
    </div>
  </div>
</template>
