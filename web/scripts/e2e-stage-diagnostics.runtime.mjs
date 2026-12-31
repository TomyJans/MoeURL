import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { mkdtemp, rm, writeFile } from 'node:fs/promises'
import { createRequire } from 'node:module'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import process from 'node:process'
import { setTimeout, clearTimeout } from 'node:timers'
import test from 'node:test'
const webRoot = dirname(dirname(fileURLToPath(import.meta.url)))
const require = createRequire(import.meta.url)
/** Exercises diagnostic lifecycle, stage timing and privacy through four real browser workers. */
test('preserves original stage results and bounded private diagnostics', { timeout: 60000 }, async () => {
 const directory = await mkdtemp(join(webRoot, '.e2e-stage-diagnostics-'))
 let child
 try {
  await writeFile(join(directory, 'playwright.config.ts'), `
import config from '../playwright.config'
export default { ...config, testDir: '.', globalTeardown: undefined, webServer: undefined, retries: 0, fullyParallel: true, outputDir: './results', projects: [{ name: 'diagnostics', use: config.projects[1].use }] }
`)
  await writeFile(join(directory, 'diagnostics.spec.ts'), `
import { test, expect } from '@playwright/test'
import { withStageDiagnostics } from '../e2e/support/stage-diagnostics'
for (const scope of ['csv-mapping', 'analytics-range']) for (const outcome of ['success', 'failure']) test(scope + ' ' + outcome, async ({ page }, info) => {
 await page.route('https://diagnostics.test/**', route => route.fulfill({ contentType: 'text/html', body: '<div class="insight-range"><input role="combobox" value="PRIVATE_SECRET"><span class="v-select__selection-text">Custom dates</span><form class="insight-range__custom"><label for="PRIVATE_SECRET">Start date (UTC)</label><input id="PRIVATE_SECRET" type="date"><button data-testid="bulk-create-submit">PRIVATE_SECRET</button></form></div><p>PRIVATE_SECRET</p>' }))
 await page.goto('https://diagnostics.test/admin/link/PRIVATE_SECRET/analytics?PRIVATE_SECRET=PRIVATE_SECRET#PRIVATE_SECRET')
 const failure = new Error('Controlled original failure')
 const action = async diagnostics => {
  for (let i = 0; i < 80; i++) await diagnostics.step('open-range', async () => undefined)
  return diagnostics.step('fill-start', () => diagnostics.operation('start-date', 'fill', async () => {
   if (outcome === 'failure') throw failure
   return 'original result'
  }))
 }
 if (outcome === 'failure') await expect(withStageDiagnostics([page], info, scope, action)).rejects.toBe(failure)
 else expect(await withStageDiagnostics([page], info, scope, action)).toBe('original result')
 const attachment = info.attachments.find(item => item.name === scope + '-stage-diagnostics')
 expect(!!attachment).toBe(outcome === 'failure')
 if (attachment) {
  const body = attachment.body.toString()
  expect(body).not.toContain('PRIVATE_SECRET')
  expect(body.length).toBeLessThan(65536)
  const value = JSON.parse(body)
  expect(value.stages).toHaveLength(64)
  expect(value.stages.at(-1)).toMatchObject({ stage: 'fill-start', outcome: 'failure' })
  expect(value.current).toMatchObject({ target: 'start-date', operation: 'fill' })
  expect(value.elapsedMs).toBeGreaterThanOrEqual(value.stages.at(-1).endMs)
  expect(value.states).toHaveLength(1)
  expect(value.states[0].route).toBe('/admin/link/:id/analytics')
  if (scope === 'analytics-range') {
   expect(value.states[0].controls.customSelected).toBe(true)
   expect(value.states[0].controls.dateLabelAssociations).toEqual([{ hasLabel: true, startLabel: true, endLabel: false }])
  }
  const hangingPage = { evaluate: () => new Promise(() => {}), isClosed: () => false }
  const started = performance.now()
  await expect(withStageDiagnostics([hangingPage], { attach: async () => {} }, scope, async () => { throw failure })).rejects.toBe(failure)
  expect(performance.now() - started).toBeLessThan(1500)
  await page.close()
  await expect(withStageDiagnostics([page], { attach: async () => {} }, scope, async () => { throw failure })).rejects.toBe(failure)
 }
})
`)
  const output = await new Promise((resolve, reject) => {
   child = spawn(process.execPath, [require.resolve('@playwright/test/cli'), 'test', '--config', join(directory, 'playwright.config.ts'), '--workers=4', '--reporter=line'], { cwd: webRoot, env: { ...process.env, MOEURL_E2E_WORKERS: '4' }, windowsHide: true })
   let stdout = '', stderr = ''
   child.stdout.on('data', chunk => { stdout += chunk.toString() })
   child.stderr.on('data', chunk => { stderr += chunk.toString() })
   const timer = setTimeout(() => { child?.kill(); reject(new Error('Stage diagnostics probe timed out' + stdout + stderr)) }, 45000)
   child.once('error', error => { clearTimeout(timer); reject(error) })
   child.once('close', code => { clearTimeout(timer); resolve({ code, stdout, stderr }) })
  })
  assert.equal(output.code, 0, output.stdout + output.stderr)
  assert.match(output.stdout, /Running 4 tests using 4 workers/)
  assert.match(output.stdout, /4 passed/)
  process.stdout.write('Running 4 tests using 4 workers; 4 passed; bounded stage JSON and privacy verified.\n')
 } finally {
  child?.kill()
  await rm(directory, { recursive: true, force: true })
 }
})

