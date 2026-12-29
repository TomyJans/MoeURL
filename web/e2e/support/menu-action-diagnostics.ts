import { randomUUID } from 'node:crypto'
import type { Page, TestInfo } from '@playwright/test'

/** Retains a bounded semantic event sequence only when the original action fails. */
export async function withMenuActionDiagnostics<T>(page: Page, info: Pick<TestInfo, 'attach'>, name: string, action: () => Promise<T>): Promise<T> {
  const key = '__moeurlMenuActionDiagnostics_' + randomUUID()
  let installed = false
  try {
    await page.evaluate(key => {
      const events: object[] = []
      const types = ['pointerdown', 'pointerup', 'mousedown', 'mouseup', 'click', 'focusin']
      const capture = (event: Event) => {
        const element = event.target instanceof Element ? event.target : null
        const target = element?.closest('[role="menuitem"], [role="menu"], button, [role="dialog"]') ?? element
        const role = target?.getAttribute('role') ?? null
        const disabled = target?.closest('[role="menuitem"], button')?.getAttribute('aria-disabled') ?? null
        if (events.length === 64) events.shift()
        events.push({
          type: event.type,
          time: performance.now(),
          tag: target?.tagName ?? null,
          role: role && ['menuitem', 'menu', 'button', 'dialog'].includes(role) ? role : null,
          ariaDisabled: disabled === 'true' || disabled === 'false' ? disabled : null,
          menuPresent: !!document.querySelector('[role="menu"]'),
          dialogPresent: !!document.querySelector('[role="dialog"]'),
        })
      }
      for (const type of types) document.addEventListener(type, capture, true)
      Object.assign(window, { [key]: { events, remove: () => { for (const type of types) document.removeEventListener(type, capture, true) } } })
    }, key)
    installed = true
  } catch { /* Diagnostics must not prevent the original browser action. */ }
  try {
    return await action()
  } catch (error) {
    if (installed) {
      try {
        const events = await page.evaluate(key => (window as unknown as Record<string, { events: object[] }>)[key]?.events ?? [], key)
        await info.attach(name, { body: Buffer.from(JSON.stringify(events)), contentType: 'application/json' })
      } catch { /* Keep the original failure when the page or attachment is unavailable. */ }
    }
    throw error
  } finally {
    if (installed) {
      try {
        await page.evaluate(key => {
          const captures = window as unknown as Record<string, { remove: () => void }>
          captures[key]?.remove()
          delete captures[key]
        }, key)
      } catch { /* A closed or replaced document already retired its listeners. */ }
    }
  }
}
