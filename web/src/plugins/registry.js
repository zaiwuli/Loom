import MediaServerPlugin from './MediaServerPlugin.vue'

/**
 * Standardized Built-in Plugin UI Registry
 *
 * Adding a new Loom plugin UI requires ONLY:
 * 1. Create `web/src/plugins/<MyPlugin>.vue`
 *    - Props: `{ plugin, rules, gitPlanCfg }`
 *    - Emits: `open-picker`, `toast`, `saved`, `jump-workbench`
 *    - Expose: `defineExpose({ save, saving })`
 * 2. Register 1 line below: `<plugin_id>: MyPlugin`
 *
 * Zero changes to App.vue required!
 */
export const PLUGIN_COMPONENTS = {
  media_server: MediaServerPlugin
}

export function getPluginComponent(id) {
  return PLUGIN_COMPONENTS[id] || null
}
