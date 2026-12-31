import { randomUUID } from 'node:crypto'
import { writeFile } from 'node:fs/promises'
import type { Page, TestInfo } from '@playwright/test'

/** Records only fixed redirect labels and DOM interaction state when the original selection fails. */
export async function withRedirectSelectDiagnostics<T>(page: Page, info: Pick<TestInfo, 'attach' | 'outputPath'>, action: () => Promise<T>): Promise<T> {
  const key = '__moeurlRedirectSelectDiagnostics_' + randomUUID()
  let remaining = 500
  let finished = false
  /** Bounds diagnostics independently of the original interaction and assertion deadlines. */
  async function diagnostic<Value>(operation: () => Promise<Value>): Promise<Value | undefined> {
    if (remaining <= 0) return
    const started = performance.now()
    let timer: ReturnType<typeof setTimeout> | number | undefined
    try { return await Promise.race([Promise.resolve().then(operation), new Promise<undefined>(resolve => { timer = setTimeout(resolve, remaining) })]) }
    catch { return undefined } finally { clearTimeout(timer); remaining = Math.max(0, remaining - (performance.now() - started)) }
  }
  /** Removes even a late installation after its bounded waiting period expired. */
  function cleanup() {
    const pending = Promise.resolve().then(() => page.evaluate(key => {
      const value = (window as unknown as Record<string, { remove: () => void }>)[key]
      value?.remove()
      delete (window as unknown as Record<string, unknown>)[key]
    }, key))
    void pending.catch(() => undefined)
    return diagnostic(() => pending)
  }
  const installation = Promise.resolve().then(() => page.evaluate(key => {
    const labels = ['跟随域名默认', 'Follow domain default', '直接跳转', 'Direct redirect', '中间页跳转', 'Intermediate page', '确认页跳转', 'Confirmation page']
    /** Allows only static product labels, excluding account content and input values. */
    function label(element: Element | null) {
      const value = element?.textContent?.trim()
      return labels.includes(value ?? '') ? value : null
    }
    /** Limits target descriptions to the select's public accessibility semantics. */
    function target(element: Element | null) {
      const semantic = element?.closest('[role=option], [role=listbox], [role=combobox]') ?? element
      const role = semantic?.getAttribute('role') ?? null
      return { tag: semantic?.tagName ?? null, role: role && ['option', 'listbox', 'combobox'].includes(role) ? role : null, label: label(semantic), selected: semantic?.getAttribute('aria-selected') ?? null, disabled: semantic?.getAttribute('aria-disabled') ?? null }
    }
    /** Captures geometry, selection and editor readiness without reading account or protocol data. */
    function snapshot() {
      const form = document.querySelector('[data-testid=redirect-preference-form]')
      const control = form?.querySelector('[role=combobox]')
      const box = control?.getBoundingClientRect()
      return {
        scrollY: window.scrollY,
        viewport: { width: innerWidth, height: innerHeight },
        profilePresent: !!document.querySelector('[data-testid=profile-page]'),
        profileLoading: !!document.querySelector('[data-testid=profile-page-loading]'),
        panelPresent: !!document.querySelector('[data-testid=redirect-preference-panel]'),
        saveDisabled: document.querySelector('[data-testid=redirect-preference-save]')?.hasAttribute('disabled') ?? null,
        selection: label(form?.querySelector('.v-select__selection-text') ?? null),
        expanded: control?.getAttribute('aria-expanded') ?? null,
        control: box ? { x: box.x, y: box.y, width: box.width, height: box.height } : null,
        options: [...document.querySelectorAll('[role=option]')].slice(0, 4).map(element => {
          const rect = element.getBoundingClientRect(), style = getComputedStyle(element)
          const center = document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2)
          const overlay = element.closest('.v-overlay__content')
          return { ...target(element), x: rect.x, y: rect.y, width: rect.width, height: rect.height, visibility: style.visibility, display: style.display, centerHit: element.contains(center), animating: overlay?.getAnimations({ subtree: true }).some(animation => animation.pending || animation.playState === 'running') ?? null }
        }),
      }
    }
    const events: object[] = []
    const types = ['pointerdown', 'pointerup', 'mousedown', 'mouseup', 'click', 'keydown', 'focusin']
    const capture = (event: Event) => {
      const element = event.target instanceof Element ? event.target : null
      const pointer = event instanceof MouseEvent ? { x: event.clientX, y: event.clientY } : null
      if (events.length === 32) events.shift()
      events.push({ type: event.type, time: performance.now(), target: target(element), pointer, state: snapshot() })
    }
    for (const type of types) document.addEventListener(type, capture, true)
    Object.assign(window, { [key]: { events, initial: snapshot(), snapshot, remove: () => { for (const type of types) document.removeEventListener(type, capture, true) } } })
    return true
  }, key))
  void installation.then(() => { if (finished) void cleanup() }, () => undefined)
  const installed = await diagnostic(() => installation)
  try {
    return await action()
  } catch (error) {
    if (installed) {
      try {
        const observation = await diagnostic(() => page.evaluate(key => {
          const value = (window as unknown as Record<string, { initial: object; events: object[]; snapshot: () => object }>)[key]
          return value ? { initial: value.initial, events: value.events, final: value.snapshot() } : null
        }, key))
        if (observation) await diagnostic(async () => {
          const body = JSON.stringify(observation)
          const path = info.outputPath('redirect-select-diagnostics.json')
          await writeFile(path, body)
          await info.attach('redirect-select-diagnostics', { path, contentType: 'application/json' })
          console.log('MOEURL_REDIRECT_SELECT_DIAGNOSTICS ' + body)
        })
      } catch { /* Diagnostic failures preserve the original assertion and cleanup. */ }
    }
    throw error
  } finally {
    finished = true
    await cleanup()
  }
}
