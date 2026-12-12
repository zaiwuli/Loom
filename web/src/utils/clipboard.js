// Copy text to the clipboard. navigator.clipboard is only available in secure
// contexts (HTTPS or localhost); NAS deployments are commonly opened over plain
// HTTP, so fall back to a temporary textarea + execCommand.
export async function copyText(text) {
  const value = String(text ?? '')
  if (!value) return false

  if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(value)
      return true
    } catch {
      // Fall through to the legacy path.
    }
  }
  return legacyCopy(value)
}

function legacyCopy(value) {
  if (typeof document === 'undefined') return false

  const el = document.createElement('textarea')
  el.value = value
  el.setAttribute('readonly', '')
  el.style.position = 'fixed'
  el.style.top = '0'
  el.style.left = '0'
  el.style.width = '1px'
  el.style.height = '1px'
  el.style.padding = '0'
  el.style.border = 'none'
  el.style.outline = 'none'
  el.style.boxShadow = 'none'
  el.style.background = 'transparent'
  el.style.opacity = '0'
  document.body.appendChild(el)

  const selection = document.getSelection()
  const ranges = []
  for (let i = 0; i < (selection?.rangeCount || 0); i++) {
    ranges.push(selection.getRangeAt(i))
  }

  try {
    el.focus()
    el.select()
    el.setSelectionRange(0, value.length)
    return document.execCommand('copy')
  } catch {
    return false
  } finally {
    document.body.removeChild(el)
    if (selection) {
      selection.removeAllRanges()
      for (const range of ranges) selection.addRange(range)
    }
  }
}
