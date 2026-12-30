import { randomUUID } from 'node:crypto'
import { writeFile } from 'node:fs/promises'
import type { Page, TestInfo } from '@playwright/test'

/** Retains a bounded semantic event sequence only when the original action fails. */
export async function withMenuActionDiagnostics<T>(page: Page, info: Pick<TestInfo, 'attach' | 'outputPath'>, name: string, action: () => Promise<T>): Promise<T> {
  const key = '__moeurlMenuActionDiagnostics_' + randomUUID()
  let remaining = 500
  let finished = false
  /** Bounds cumulative diagnostic waiting without changing the original action deadline. */
  async function diagnostic<Value>(operation: () => Promise<Value>): Promise<Value | undefined> {
    if (remaining <= 0) return
    const started = performance.now()
    let timer: ReturnType<typeof setTimeout> | number | undefined
    try {
      return await Promise.race([
        Promise.resolve().then(operation),
        new Promise<undefined>(resolve => { timer = setTimeout(resolve, remaining) }),
      ])
    } catch { return undefined } finally {
      clearTimeout(timer)
      remaining = Math.max(0, remaining - (performance.now() - started))
    }
  }
  /** Queues idempotent removal even after the waiting budget has been consumed. */
  function cleanup() {
    const pending = Promise.resolve().then(() => page.evaluate(key => {
      const captures = window as unknown as Record<string, { remove: () => void }>
      captures[key]?.remove()
      delete captures[key]
    }, key))
    void pending.catch(() => undefined)
    return diagnostic(() => pending)
  }
  const installation = Promise.resolve().then(() => page.evaluate(key => {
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
    return true
  }, key))
  // A deadline ends waiting only. A late installation still needs its own cleanup.
  void installation.then(() => { if (finished) void cleanup() }, () => undefined)
  const installed = await diagnostic(() => installation)
  try {
    return await action()
  } catch (error) {
    if (installed) {
      const events = await diagnostic(() => page.evaluate(key => (window as unknown as Record<string, { events: object[] }>)[key]?.events ?? [], key))
      if (events) await diagnostic(async () => {
        const path = info.outputPath(`${name}.json`)
        await writeFile(path, JSON.stringify(events))
        await info.attach(name, { path, contentType: 'application/json' })
      })
    }
    throw error
  } finally {
    finished = true
    await cleanup()
  }
}
