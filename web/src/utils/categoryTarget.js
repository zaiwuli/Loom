// Helpers for picking target categories directly in Workbench preview views.
// Strictly uses only dates embedded in the item's own filename (never outer download folders).

export function extractOwnDate(name) {
  const s = String(name || '')
  let m = s.match(/(20\d{2}|19\d{2})[-./年](\d{1,2})[-./月](\d{1,2})日?/)
  if (m) {
    const year = +m[1], month = +m[2], day = +m[3]
    if (year >= 1990 && year <= 2099 && month >= 1 && month <= 12 && day >= 1 && day <= 31) {
      return { year, month, day }
    }
  }
  m = s.match(/(?:^|[^0-9])(20\d{2})(0[1-9]|1[0-2])(0[1-9]|[12]\d|3[01])(?:[^0-9]|$)/)
  if (m) {
    return { year: +m[1], month: +m[2], day: +m[3] }
  }
  m = s.match(/(20\d{2}|19\d{2})[-./年](\d{1,2})月?/)
  if (m) {
    const year = +m[1], month = +m[2]
    if (year >= 1990 && year <= 2099 && month >= 1 && month <= 12) {
      return { year, month, day: 0 }
    }
  }
  m = s.match(/(?:^|[^0-9])(20\d{2}|19\d{2})(?:年)?(?:[^0-9]|$)/)
  if (m) {
    const year = +m[1]
    if (year >= 1990 && year <= 2099) {
      return { year, month: 0, day: 0 }
    }
  }
  m = s.match(/(?:^|[^0-9])(\d{1,2})[-./月](\d{1,2})日?(?:[^0-9]|$)/)
  if (m) {
    const month = +m[1], day = +m[2]
    if (month >= 1 && month <= 12 && day >= 1 && day <= 31) {
      return { year: 0, month, day }
    }
  }
  return { year: 0, month: 0, day: 0 }
}

export function computeDateTreeSubdir(baseTarget, item) {
  const base = String(baseTarget || '').replace(/\\/g, '/').replace(/^\/+|\/+$/g, '')
  const dt = extractOwnDate(item?.original_name || item?.proposed_name || '')
  if (dt.year > 1990 && dt.month >= 1 && dt.month <= 12) {
    const mm = String(dt.month).padStart(2, '0')
    return `${base}/${dt.year}年/${dt.year}-${mm}`
  }
  if (dt.year > 1990) {
    return `${base}/${dt.year}年/未标注月份`
  }
  if (dt.month >= 1 && dt.month <= 12) {
    return `${base}/未标注日期/仅标注月日_无年份`
  }
  return `${base}/未标注日期/未标注年份_有文字描述`
}

export function buildCategoryOptions(categories) {
  const enabled = (categories || [])
    .filter((c) => c && c.enabled !== false)
    .slice()
    .sort((a, b) => (a.priority ?? 50) - (b.priority ?? 50))

  return enabled.map((c) => {
    const base = String(c.target_path || c.name || '').replace(/\\/g, '/').replace(/^\/+|\/+$/g, '')
    const subs = (c.sub_rules || [])
      .map((sr) => String(sr?.folder || '').replace(/\\/g, '/').replace(/^\/+|\/+$/g, ''))
      .filter(Boolean)
    return {
      id: c.id || base,
      name: c.name || base,
      base,
      mode: c.mode || 'keyword_sub',
      subs: Array.from(new Set(subs))
    }
  })
}

export function applyCategoryToItem(item, catOpt, subFolder = '') {
  if (!item || !catOpt) return
  if (catOpt.mode === 'junk') {
    item.action_type = 'trash'
    item.category = catOpt.name
    item.target_subdir = catOpt.base || '待清理'
    item.review_required = false
    item._manual = true
    return
  }
  if (item.action_type === 'trash') item.action_type = 'move'
  item.category = catOpt.name
  if (catOpt.mode === 'date_tree' && !subFolder) {
    item.target_subdir = computeDateTreeSubdir(catOpt.base, item)
  } else if (subFolder) {
    const cleanSub = String(subFolder).replace(/\\/g, '/').replace(/^\/+|\/+$/g, '')
    item.target_subdir = catOpt.base ? `${catOpt.base}/${cleanSub}` : cleanSub
  } else {
    item.target_subdir = catOpt.base
  }
  item.review_required = false
  item._manual = true
}
