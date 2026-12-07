<script setup>
import { computed } from 'vue'

const props = defineProps({
  icon: { type: String, default: 'box' },
  color: { type: String, default: '' }, // when provided, renders Apple-style solid-gradient squircle badge
  size: { type: String, default: 'md' } // sm | md | lg | raw
})

const COLOR_THEMES = {
  blue:   'from-blue-500 to-blue-600 text-white ring-white/25 shadow-sm shadow-blue-500/25',
  indigo: 'from-indigo-500 to-indigo-600 text-white ring-white/25 shadow-sm shadow-indigo-500/25',
  violet: 'from-violet-500 to-purple-600 text-white ring-white/25 shadow-sm shadow-violet-500/25',
  purple: 'from-purple-500 to-fuchsia-600 text-white ring-white/25 shadow-sm shadow-purple-500/25',
  pink:   'from-pink-500 to-rose-500 text-white ring-white/25 shadow-sm shadow-pink-500/25',
  rose:   'from-rose-500 to-red-600 text-white ring-white/25 shadow-sm shadow-rose-500/25',
  orange: 'from-orange-400 to-orange-600 text-white ring-white/25 shadow-sm shadow-orange-500/25',
  amber:  'from-amber-400 to-orange-500 text-white ring-white/25 shadow-sm shadow-amber-500/25',
  teal:   'from-teal-400 to-emerald-600 text-white ring-white/25 shadow-sm shadow-teal-500/25',
  cyan:   'from-cyan-400 to-sky-600 text-white ring-white/25 shadow-sm shadow-cyan-500/25',
  sky:    'from-sky-400 to-blue-600 text-white ring-white/25 shadow-sm shadow-sky-500/25',
  slate:  'from-slate-500 to-slate-700 text-white ring-white/20 shadow-sm shadow-slate-500/20',
  steel:  'from-slate-600 to-indigo-700 text-white ring-white/20 shadow-sm shadow-indigo-900/25'
}

const SIZE_MAP = {
  sm: { box: 'w-8 h-8 rounded-[9px]', svg: 'w-4 h-4' },
  md: { box: 'w-10 h-10 rounded-[11px]', svg: 'w-[19px] h-[19px]' },
  lg: { box: 'w-12 h-12 rounded-[14px]', svg: 'w-6 h-6' }
}

const ICON_PATHS = {
  tasks: ['M9 11l3 3L22 4', 'M21 12v7a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11'],
  import: ['M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4', 'M7 10l5 5 5-5', 'M12 15V3'],
  workbench: ['M12 3l1.9 5.8a2 2 0 0 0 1.3 1.3L21 12l-5.8 1.9a2 2 0 0 0-1.3 1.3L12 21l-1.9-5.8a2 2 0 0 0-1.3-1.3L3 12l5.8-1.9a2 2 0 0 0 1.3-1.3Z'],
  plugins: ['M3 3h7v7H3z', 'M14 3h7v7h-7z', 'M14 14h7v7h-7z', 'M3 14h7v7H3z'],
  logs: ['M4 17l6-6-6-6', 'M12 19h8'],
  sun: ['M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8Z', 'M12 2v2', 'M12 20v2', 'M4.93 4.93l1.41 1.41', 'M17.66 17.66l1.41 1.41', 'M2 12h2', 'M20 12h2', 'M6.34 17.66l-1.41 1.41', 'M19.07 4.93l-1.41 1.41'],
  moon: ['M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z'],
  plus: ['M12 5v14', 'M5 12h14'],
  arrowRight: ['M5 12h14', 'm12 5 7 7-7 7'],
  arrowLeft: ['M19 12H5', 'm12 19-7-7 7-7'],
  search: ['M11 4a7 7 0 1 0 0 14 7 7 0 0 0 0-14Z', 'm21 21-4.3-4.3'],
  list: ['M8 6h13', 'M8 12h13', 'M8 18h13', 'M3 6h.01', 'M3 12h.01', 'M3 18h.01'],
  grid: ['M3 3h7v7H3z', 'M14 3h7v7h-7z', 'M14 14h7v7h-7z', 'M3 14h7v7H3z'],
  crosshair: ['M12 5a7 7 0 1 0 0 14 7 7 0 0 0 0-14Z', 'M12 2v3', 'M12 19v3', 'M2 12h3', 'M19 12h3'],
  scissors: ['M6 3a3 3 0 1 0 0 6 3 3 0 0 0 0-6Z', 'M6 15a3 3 0 1 0 0 6 3 3 0 0 0 0-6Z', 'M20 4 8.12 15.88', 'M14.47 14.48 20 20', 'M8.12 8.12 12 12'],
  cloud: ['M17.5 19H9a7 7 0 1 1 6.71-9h1.79a4.5 4.5 0 1 1 0 9Z'],
  folder: ['M4 20h16a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.93a2 2 0 0 1-1.66-.9l-.82-1.2A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13c0 1.1.9 2 2 2Z'],
  file: ['M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z', 'M14 2v4a2 2 0 0 0 2 2h4'],
  image: ['M5 3h14a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2Z', 'M9 7a2 2 0 1 0 0 4 2 2 0 0 0 0-4Z', 'm21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21'],
  box: ['M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z', 'm3.3 7 8.7 5 8.7-5', 'M12 22V12'],
  key: ['m15.5 7.5 2.3 2.3a1 1 0 0 0 1.4 0l2.1-2.1a1 1 0 0 0 0-1.4L19 4', 'm21 2-9.6 9.6', 'M7.5 11a4.5 4.5 0 1 0 0 9 4.5 4.5 0 0 0 0-9Z'],
  scan: ['M3 7V5a2 2 0 0 1 2-2h2', 'M17 3h2a2 2 0 0 1 2 2v2', 'M21 17v2a2 2 0 0 1-2 2h-2', 'M7 21H5a2 2 0 0 1-2-2v-2', 'M7 12h10'],
  layers: ['m12 2 9 4.5-9 4.5L3 6.5 12 2Z', 'm3 12 9 4.5 9-4.5', 'm3 17.5 9 4.5 9-4.5'],
  edit: ['M12 20h9', 'M16.5 3.5a2.12 2.12 0 1 1 3 3L7 19l-4 1 1-4Z'],
  code: ['m16 18 6-6-6-6', 'm8 6-6 6 6 6'],
  bell: ['M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9', 'M10.3 21a1.94 1.94 0 0 0 3.4 0'],
  radar: ['M12 10a2 2 0 1 0 0 4 2 2 0 0 0 0-4Z', 'M16.24 7.76a6 6 0 0 1 0 8.49', 'M7.76 16.24a6 6 0 0 1 0-8.49', 'M19.07 4.93a10 10 0 0 1 0 14.14', 'M4.93 19.07a10 10 0 0 1 0-14.14'],
  calendar: ['M8 2v4', 'M16 2v4', 'M3 10h18', 'M5 4h14a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2Z'],
  shield: ['M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10Z', 'm9 12 2 2 4-4'],
  film: ['M4 4h16a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2Z', 'M7 4v16', 'M17 4v16', 'M2 12h20'],
  clock: ['M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20Z', 'M12 6v6l4 2'],
  archive: ['M3 4h18v4H3z', 'M5 8v10a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8', 'M10 12h4'],
  sparkles: ['m12 3-1.9 5.8a2 2 0 0 1-1.3 1.3L3 12l5.8 1.9a2 2 0 0 1 1.3 1.3L12 21l1.9-5.8a2 2 0 0 1 1.3-1.3L21 12l-5.8-1.9a2 2 0 0 1-1.3-1.3L12 3Z'],
  send: ['m22 2-7 20-4-9-9-4Z', 'M22 2 11 13'],
  webhook: ['M18 16.98h-5.99c-1.1 0-1.95.94-2.48 1.9A4 4 0 0 1 2 17c.01-.7.2-1.4.57-2', 'm6 17 3.13-5.78c.53-.97.1-2.18-.5-3.1a4 4 0 1 1 6.89-4.06', 'm12 6 3.13 5.73C15.66 12.7 16.9 13 18 13a4 4 0 0 1 0 8'],
  lock: ['M5 11h14a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-7a2 2 0 0 1 2-2Z', 'M7 11V7a5 5 0 0 1 10 0v4'],
  activity: ['M22 12h-4l-3 9L9 3l-3 9H2'],
  alert: ['M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20Z', 'M12 8v4', 'M12 16h.01'],
  check: ['M22 11.08V12a10 10 0 1 1-5.93-9.14', 'm9 11 3 3L22 4']
}

const paths = computed(() => ICON_PATHS[props.icon] || ICON_PATHS.box)
const themeCls = computed(() => COLOR_THEMES[props.color] || COLOR_THEMES.blue)
const sizeCls = computed(() => SIZE_MAP[props.size] || SIZE_MAP.md)
</script>

<template>
  <div v-if="color" class="shrink-0 flex items-center justify-center bg-gradient-to-br ring-1 ring-inset" :class="[themeCls, sizeCls.box]">
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" :class="sizeCls.svg">
      <path v-for="(d, i) in paths" :key="i" :d="d" />
    </svg>
  </div>
  <svg v-else viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">
    <path v-for="(d, i) in paths" :key="i" :d="d" />
  </svg>
</template>
