const stack = []
let savedOverflow = ''

function onGlobalKeydown(e) {
  if (e.key !== 'Escape' || stack.length === 0) return
  const top = stack[stack.length - 1]
  if (top && typeof top.onClose === 'function') {
    e.stopImmediatePropagation()
    top.onClose()
  }
}

export function pushOverlay(id, onClose) {
  if (stack.some((x) => x.id === id)) return
  if (stack.length === 0) {
    savedOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    window.addEventListener('keydown', onGlobalKeydown, true)
  }
  stack.push({ id, onClose })
}

export function popOverlay(id) {
  const idx = stack.findIndex((x) => x.id === id)
  if (idx === -1) return
  stack.splice(idx, 1)
  if (stack.length === 0) {
    document.body.style.overflow = savedOverflow
    window.removeEventListener('keydown', onGlobalKeydown, true)
  }
}
