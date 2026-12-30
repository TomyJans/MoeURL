import type { Locator } from '@playwright/test'

/** Observes menu positioning after real hover input before the caller's original click. */
export async function waitForMenuActionReady(item: Locator, timeoutMs = 2_000): Promise<void> {
  const started = performance.now()
  await item.hover({ timeout: timeoutMs })
  const remaining = timeoutMs - (performance.now() - started)
  if (remaining <= 0) throw new Error('Menu positioning deadline expired after hover')
  await item.evaluate((element, deadline) => new Promise<void>((resolve, reject) => {
    const timeout = deadline - Date.now()
    if (timeout <= 0) {
      reject(new Error('Menu positioning deadline expired before observation'))
      return
    }
    let frame = 0, previous = '', stable = 0, finished = false
    /** Retires both observers for success, deadline and invalidated menu state. */
    function finish(error?: Error) {
      if (finished) return
      finished = true
      clearTimeout(timer)
      cancelAnimationFrame(frame)
      if (error) reject(error)
      else resolve()
    }
    const timer = setTimeout(() => finish(new Error('Menu positioning did not become stable')), timeout)
    /** Reads layout and hit testing without changing scroll, focus or DOM state. */
    function sample() {
      const menu = element.closest('[role="menu"]')
      const overlay = element.closest('.v-overlay__content')
      if (!element.isConnected || !menu || !overlay || !menu.getClientRects().length) {
        finish(new Error('Menu closed before positioning became stable'))
        return
      }
      if (element.getAttribute('aria-disabled') === 'true' || element.hasAttribute('disabled')) {
        finish(new Error('Menu item is disabled'))
        return
      }
      const box = element.getBoundingClientRect()
      const hit = document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2)
      const animationRunning = overlay.getAnimations({ subtree: true }).some(animation => animation.pending || animation.playState === 'running')
      const key = [box.x, box.y, box.width, box.height].join(',')
      const ready = box.width > 0 && box.height > 0 && hit !== null && element.contains(hit) && !animationRunning
      stable = ready && key === previous ? stable + 1 : 0
      previous = key
      if (stable >= 3) finish()
      else frame = requestAnimationFrame(sample)
    }
    frame = requestAnimationFrame(sample)
  }), Date.now() + remaining, { timeout: remaining })
}
