// Let the parent continue scrolling when a tab or chip strip reaches its edge.
export function scrollStrip(el: HTMLElement | undefined, event: WheelEvent) {
  if (!el || event.ctrlKey || event.metaKey || event.shiftKey || Math.abs(event.deltaX) >= Math.abs(event.deltaY)) return
  const previous = el.scrollLeft
  const unit = event.deltaMode === 1 ? 32 : event.deltaMode === 2 ? el.clientWidth : 1
  el.scrollLeft += event.deltaY * unit
  if (el.scrollLeft !== previous) event.preventDefault()
}
