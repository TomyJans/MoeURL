import { test } from '@playwright/test'
import type { Page, TestInfo } from '@playwright/test'

type Stage = 'open-upload' | 'configure-columns' | 'save-review' | 'save-and-owner-isolation' | 'peer-load' | 'tab-conflict' | 'resave' | 'relogin-reopen' | 'load-cancel-review' | 'load-cancel-action' | 'load-cancel-assertion' | 'load-confirm-review' | 'load-confirm-action' | 'apply-preview' | 'create' | 'creation-proof' | 'unknown-recovery' | 'open-range' | 'select-custom' | 'fill-start' | 'fill-end'
type Target = 'csv-control' | 'range-control' | 'custom-option' | 'start-date' | 'end-date' | 'csv-preset-cancel' | 'csv-preset-confirm' | 'bulk-create-submit'
type Operation = 'scroll' | 'tap' | 'focus' | 'enter' | 'click' | 'fill'
interface Timing { stage: Stage; startMs: number; endMs?: number; outcome?: 'success' | 'failure' }
export interface StageDiagnostics {
  step<Value>(stage: Stage, action: () => Promise<Value>): Promise<Value>
  operation<Value>(target: Target, operation: Operation, action: () => Promise<Value>): Promise<Value>
}

/** Adds fixed-name timings and a bounded failure-only state read without retrying the action. */
export async function withStageDiagnostics<T>(pages: Page[], info: Pick<TestInfo, 'attach'>, scope: 'csv-mapping' | 'analytics-range', action: (diagnostics: StageDiagnostics) => Promise<T>): Promise<T> {
  const started = performance.now(), stages: Timing[] = []
  let current: { target: Target; operation: Operation; startMs: number; endMs?: number } | undefined
  const elapsed = () => Math.round(performance.now() - started)
  const diagnostics: StageDiagnostics = {
    async step<Value>(stage: Stage, action: () => Promise<Value>) {
      const timing: Timing = { stage, startMs: elapsed() }
      if (stages.length === 64) stages.shift()
      stages.push(timing)
      return test.step(stage, async () => {
        try { const value = await action(); timing.outcome = 'success'; return value }
        catch (error) { timing.outcome = 'failure'; throw error }
        finally { timing.endMs = elapsed() }
      })
    },
    async operation<Value>(target: Target, operation: Operation, action: () => Promise<Value>) {
      const operationTiming = { target, operation, startMs: elapsed(), endMs: undefined as number | undefined }
      current = operationTiming
      try { return await action() } finally { operationTiming.endMs = elapsed() }
    },
  }
  try { return await action(diagnostics) }
  catch (error) {
    // Timings survive page closure and are printed before the optional browser read.
    const timing = { scope, elapsedMs: elapsed(), stages, current }
    console.log('MOEURL_STAGE_TIMINGS ' + JSON.stringify(timing))
    let remaining = 500
    async function bounded<Value>(operation: () => Promise<Value>): Promise<Value | undefined> {
      if (remaining <= 0) return
      const start = performance.now()
      let timer: ReturnType<typeof setTimeout> | number | undefined
      try { return await Promise.race([Promise.resolve().then(operation), new Promise<undefined>(resolve => { timer = setTimeout(resolve, remaining) })]) }
      catch { return undefined }
      finally { clearTimeout(timer); remaining = Math.max(0, remaining - (performance.now() - start)) }
    }
    const states = []
    for (const page of pages.slice(0, 3)) {
      const state = await bounded(() => page.evaluate(scope => {
        /** Reads only layout and fixed selectors, excluding text, values, IDs and raw URLs. */
        function observe(selector: string) {
          return [...document.querySelectorAll(selector)].slice(0, 8).map(element => {
            const box = element.getBoundingClientRect(), style = getComputedStyle(element)
            return { visible: box.width > 0 && box.height > 0 && style.visibility !== 'hidden' && style.display !== 'none', disabled: element.hasAttribute('disabled'), x: box.x, y: box.y, width: box.width, height: box.height, animating: element.getAnimations({ subtree: true }).some(animation => animation.pending || animation.playState === 'running') }
          })
        }
        const path = location.pathname
        const route = path === '/link' ? '/link' : /^\/admin\/link\/[^/]+\/analytics$/.test(path) ? '/admin/link/:id/analytics' : /^\/link\/[^/]+\/analytics$/.test(path) ? '/link/:id/analytics' : 'other'
        return { route, readyState: document.readyState, visibility: document.visibilityState, scrollY, viewport: { width: innerWidth, height: innerHeight }, dialogs: observe('[role=dialog]'), controls: scope === 'csv-mapping' ? {
          confirmation: observe('[data-testid=csv-preset-confirmation]'), cancel: observe('[data-testid=csv-preset-cancel]'), confirm: observe('[data-testid=csv-preset-confirm]'), submit: observe('[data-testid=bulk-create-submit]'),
        } : {
          range: observe('.insight-range [role=combobox]'), customForm: observe('.insight-range__custom'), dates: observe('.insight-range input[type=date]'), labels: observe('.insight-range__custom label'), options: observe('[role=option]'),
          customSelected: ['自定义日期', 'Custom dates'].includes(document.querySelector('.insight-range .v-select__selection-text')?.textContent?.trim() ?? ''),
          dateLabelAssociations: [...document.querySelectorAll('.insight-range input[type=date]')].slice(0, 2).map(element => {
            const input = element as HTMLInputElement
            return { hasLabel: !!input.labels?.length, startLabel: [...input.labels ?? []].some(label => ['开始日期（UTC）', 'Start date (UTC)'].includes(label.textContent?.trim() ?? '')), endLabel: [...input.labels ?? []].some(label => ['结束日期（UTC）', 'End date (UTC)'].includes(label.textContent?.trim() ?? '')) }
          }),
        } }
      }, scope))
      states.push(state ?? { unavailable: true, closed: page.isClosed() })
    }
    const body = JSON.stringify({ ...timing, states })
    console.log('MOEURL_STAGE_DIAGNOSTICS ' + body)
    await bounded(() => info.attach(scope + '-stage-diagnostics', { body: Buffer.from(body), contentType: 'application/json' }))
    throw error
  }
}
