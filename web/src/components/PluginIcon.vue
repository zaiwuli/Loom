<script setup>
import { computed } from 'vue'

const props = defineProps({
  icon: { type: String, default: 'box' },
  color: { type: String, default: '' },
  badge: { type: Boolean, default: false },
  active: { type: Boolean, default: false },
  size: { type: String, default: 'md' } // sm | md | lg
})

const COLOR_THEMES = {
  blue: 'from-blue-500 to-blue-600 text-white ring-white/25 shadow-sm shadow-blue-500/25',
  indigo: 'from-indigo-500 to-indigo-600 text-white ring-white/25 shadow-sm shadow-indigo-500/25',
  violet: 'from-violet-500 to-purple-600 text-white ring-white/25 shadow-sm shadow-violet-500/25',
  purple: 'from-purple-500 to-fuchsia-600 text-white ring-white/25 shadow-sm shadow-purple-500/25',
  pink: 'from-pink-500 to-rose-500 text-white ring-white/25 shadow-sm shadow-pink-500/25',
  rose: 'from-rose-500 to-red-600 text-white ring-white/25 shadow-sm shadow-rose-500/25',
  orange: 'from-orange-400 to-orange-600 text-white ring-white/25 shadow-sm shadow-orange-500/25',
  amber: 'from-amber-400 to-orange-500 text-white ring-white/25 shadow-sm shadow-amber-500/25',
  teal: 'from-teal-400 to-emerald-600 text-white ring-white/25 shadow-sm shadow-teal-500/25',
  cyan: 'from-cyan-400 to-sky-600 text-white ring-white/25 shadow-sm shadow-cyan-500/25',
  sky: 'from-sky-400 to-blue-600 text-white ring-white/25 shadow-sm shadow-sky-500/25',
  slate: 'from-slate-500 to-slate-700 text-white ring-white/20 shadow-sm shadow-slate-500/20',
  steel: 'from-slate-600 to-indigo-700 text-white ring-white/20 shadow-sm shadow-indigo-900/25'
}

const SIZE_MAP = {
  sm: { box: 'w-8 h-8 rounded-[9px]', svg: 'w-4 h-4' },
  md: { box: 'w-10 h-10 rounded-[11px]', svg: 'w-[19px] h-[19px]' },
  lg: { box: 'w-12 h-12 rounded-[14px]', svg: 'w-6 h-6' }
}

// Unified 24x24, 1.75px stroke, round cap & join SVG icon set
const ICON_PATHS = {
  // Primary navigation
  tasks: ['M9 11l3 3L22 4', 'M21 12v7a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11'],
  import: ['M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4', 'M7 10l5 5 5-5', 'M12 15V3'],
  extract: ['M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z', 'm3.3 7 8.7 5 8.7-5', 'M12 22V12'],
  plugins: ['M3 3h7v7H3z', 'M14 3h7v7h-7z', 'M14 14h7v7h-7z', 'M3 14h7v7H3z'],
  logs: ['M4 17l6-6-6-6', 'M12 19h8'],

  // High-frequency actions & navigation controls
  plus: ['M12 5v14', 'M5 12h14'],
  x: ['M18 6 6 18', 'M6 6l12 12'],
  upload: ['M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4', 'M17 8l-5-5-5 5', 'M12 3v12'],
  refresh: ['M21 12a9 9 0 1 1-2.64-6.36', 'M21 3v6h-6'],
  search: ['M11 4a7 7 0 1 0 0 14 7 7 0 0 0 0-14Z', 'm21 21-4.3-4.3'],
  filter: ['M22 3H2l8 9.46V19l4 2v-8.54L22 3Z'],
  more: ['M12 5h.01', 'M12 12h.01', 'M12 19h.01'],
  chevronDown: ['m6 9 6 6 6-6'],
  chevronRight: ['m9 18 6-6-6-6'],
  arrowRight: ['M5 12h14', 'm12 5 7 7-7 7'],
  arrowLeft: ['M19 12H5', 'm12 19-7-7 7-7'],
  arrowUp: ['M12 19V5', 'm5 12 7-7 7 7'],
  edit: ['M12 20h9', 'M16.5 3.5a2.12 2.12 0 1 1 3 3L7 19l-4 1 1-4Z'],
  crosshair: ['M12 5a7 7 0 1 0 0 14 7 7 0 0 0 0-14Z', 'M12 2v3', 'M12 19v3', 'M2 12h3', 'M19 12h3'],
  scissors: ['M6 3a3 3 0 1 0 0 6 3 3 0 0 0 0-6Z', 'M6 15a3 3 0 1 0 0 6 3 3 0 0 0 0-6Z', 'M20 4 8.12 15.88', 'M14.47 14.48 20 20', 'M8.12 8.12 12 12'],
  trash: ['M3 6h18', 'M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2', 'M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6', 'M10 11v6', 'M14 11v6'],
  undo: ['M3 7v6h6', 'M21 17a9 9 0 0 0-9-9 9 9 0 0 0-6 2.3L3 13'],
  copy: ['M8 8h12v12H8z', 'M4 16V4h12'],

  // Views & status
  list: ['M8 6h13', 'M8 12h13', 'M8 18h13', 'M3 6h.01', 'M3 12h.01', 'M3 18h.01'],
  grid: ['M3 3h7v7H3z', 'M14 3h7v7h-7z', 'M14 14h7v7h-7z', 'M3 14h7v7H3z'],
  sun: ['M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8Z', 'M12 2v2', 'M12 20v2', 'M4.93 4.93l1.41 1.41', 'M17.66 17.66l1.41 1.41', 'M2 12h2', 'M20 12h2', 'M6.34 17.66l-1.41 1.41', 'M19.07 4.93l-1.41 1.41'],
  moon: ['M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z'],
  activity: ['M22 12h-4l-3 9L9 3l-3 9H2'],
  alert: ['M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20Z', 'M12 8v4', 'M12 16h.01'],
  alertTriangle: ['m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3Z', 'M12 9v4', 'M12 17h.01'],
  check: ['M22 11.08V12a10 10 0 1 1-5.93-9.14', 'm9 11 3 3L22 4'],
  checkSimple: ['M20 6 9 17l-5-5'],

  // Files & media
  folder: ['M4 20h16a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.93a2 2 0 0 1-1.66-.9l-.82-1.2A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13c0 1.1.9 2 2 2Z'],
  file: ['M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z', 'M14 2v4a2 2 0 0 0 2 2h4'],
  fileLock: ['M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h4', 'M14 2v4a2 2 0 0 0 2 2h4', 'M15 15h6v5h-6z', 'M16.5 15v-1.5a1.5 1.5 0 0 1 3 0V15'],
  image: ['M5 3h14a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2Z', 'M9 7a2 2 0 1 0 0 4 2 2 0 0 0 0-4Z', 'm21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21'],
  film: ['M4 4h16a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2Z', 'M7 4v16', 'M17 4v16', 'M2 12h20'],
  box: ['M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z', 'm3.3 7 8.7 5 8.7-5', 'M12 22V12'],

  // Built-in plugin semantics
  cloud: ['M17.5 19H9a7 7 0 1 1 6.71-9h1.79a4.5 4.5 0 1 1 0 9Z'],
  key: ['m15.5 7.5 2.3 2.3a1 1 0 0 0 1.4 0l2.1-2.1a1 1 0 0 0 0-1.4L19 4', 'm21 2-9.6 9.6', 'M7.5 11a4.5 4.5 0 1 0 0 9 4.5 4.5 0 0 0 0-9Z'],
  scan: ['M3 7V5a2 2 0 0 1 2-2h2', 'M17 3h2a2 2 0 0 1 2 2v2', 'M21 17v2a2 2 0 0 1-2 2h-2', 'M7 21H5a2 2 0 0 1-2-2v-2', 'M7 12h10'],
  layers: ['m12 2 9 4.5-9 4.5L3 6.5 12 2Z', 'm3 12 9 4.5 9-4.5', 'm3 17.5 9 4.5 9-4.5'],
  code: ['m16 18 6-6-6-6', 'm8 6-6 6 6 6'],
  bell: ['M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9', 'M10.3 21a1.94 1.94 0 0 0 3.4 0'],
  radar: ['M12 10a2 2 0 1 0 0 4 2 2 0 0 0 0-4Z', 'M16.24 7.76a6 6 0 0 1 0 8.49', 'M7.76 16.24a6 6 0 0 1 0-8.49', 'M19.07 4.93a10 10 0 0 1 0 14.14', 'M4.93 19.07a10 10 0 0 1 0-14.14'],
  calendar: ['M8 2v4', 'M16 2v4', 'M3 10h18', 'M5 4h14a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2Z'],
  shield: ['M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10Z', 'm9 12 2 2 4-4'],
  clock: ['M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20Z', 'M12 6v6l4 2'],
  archive: ['M3 4h18v4H3z', 'M5 8v10a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8', 'M10 12h4'],
  sparkles: ['m12 3-1.9 5.8a2 2 0 0 1-1.3 1.3L3 12l5.8 1.9a2 2 0 0 1 1.3 1.3L12 21l1.9-5.8a2 2 0 0 1 1.3-1.3L21 12l-5.8-1.9a2 2 0 0 1-1.3-1.3L12 3Z'],
  send: ['m22 2-7 20-4-9-9-4Z', 'M22 2 11 13'],
  link: ['M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71', 'M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71'],
  externalLink: ['M15 3h6v6', 'M10 14 21 3', 'M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6'],
  webhook: ['M18 16.98h-5.99c-1.1 0-1.95.94-2.48 1.9A4 4 0 0 1 2 17c.01-.7.2-1.4.57-2', 'm6 17 3.13-5.78c.53-.97.1-2.18-.5-3.1a4 4 0 1 1 6.89-4.06', 'm12 6 3.13 5.73C15.66 12.7 16.9 13 18 13a4 4 0 0 1 0 8'],
  lock: ['M5 11h14a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-7a2 2 0 0 1 2-2Z', 'M7 11V7a5 5 0 0 1 10 0v4'],
  hardDrive: ['M22 12H2', 'M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11Z', 'M6 16h.01', 'M10 16h.01'],
  inbox: ['M22 12h-6l-2 3h-4l-2-3H2', 'M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11Z'],
  workbench: ['M3 5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z', 'M10 3v18', 'M3 10h7'],
  rules: ['M4 6h16', 'M4 12h10', 'M4 18h14', 'M17 10a2 2 0 1 0 0 4 2 2 0 0 0 0-4Z'],
  records: ['M3 12a9 9 0 1 0 3-6.7L3 8', 'M3 3v5h5', 'M12 7v5l3 2'],
  tree: ['M6 3v12', 'M6 9h6', 'M6 15h6', 'M12 6h8v5h-8z', 'M12 13h8v5h-8z'],
  server: ['M3 4h18v6H3z', 'M3 14h18v6H3z', 'M7 7h.01', 'M7 17h.01'],
  eye: ['M2 12s3.5-6 10-6 10 6 10 6-3.5 6-10 6-10-6-10-6Z', 'M12 9.5a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5Z'],
  settings: ['M12 9a3 3 0 1 0 0 6 3 3 0 0 0 0-6Z', 'M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33h.08a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82v.08a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1Z'],
  chevronLeft: ['m15 18-6-6 6-6'],
  play: ['M6 4l14 8-14 8V4Z'],
  pause: ['M6 4h4v16H6z', 'M14 4h4v16h-4z'],
  stop: ['M5 5h14v14H5z'],
  git: ['M6 3v12', 'M18 6a3 3 0 1 0 0 6 3 3 0 0 0 0-6Z', 'M6 15a3 3 0 1 0 0 6 3 3 0 0 0 0-6Z', 'M18 12a9 9 0 0 1-9 9']
}

const paths = computed(() => ICON_PATHS[props.icon] || ICON_PATHS.box)
const sizeCls = computed(() => SIZE_MAP[props.size] || SIZE_MAP.md)
const colorCls = computed(() => (props.color ? COLOR_THEMES[props.color] || COLOR_THEMES.blue : ''))
const showBadge = computed(() => props.badge || !!props.color)
</script>

<template>
  <div
    v-if="showBadge"
    aria-hidden="true"
    class="shrink-0 flex items-center justify-center transition-colors duration-150"
    :class="[
      sizeCls.box,
      colorCls
        ? ['bg-gradient-to-br ring-1 ring-inset', colorCls]
        : active
          ? 'border bg-accent/10 border-accent/30 text-accent'
          : 'border bg-subtle border-subtle text-ink-secondary'
    ]"
  >
    <svg
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      stroke-width="1.75"
      stroke-linecap="round"
      stroke-linejoin="round"
      :class="sizeCls.svg"
    >
      <path v-for="(d, i) in paths" :key="i" :d="d" />
    </svg>
  </div>
  <svg
    v-else
    aria-hidden="true"
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    stroke-width="1.75"
    stroke-linecap="round"
    stroke-linejoin="round"
  >
    <path v-for="(d, i) in paths" :key="i" :d="d" />
  </svg>
</template>
