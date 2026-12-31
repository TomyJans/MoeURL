import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { mkdtemp, readFile, readdir, rm, writeFile } from 'node:fs/promises'
import { createRequire } from 'node:module'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import process from 'node:process'
import { setTimeout, clearTimeout } from 'node:timers'
import test from 'node:test'
const webRoot = dirname(dirname(fileURLToPath(import.meta.url)))
const require = createRequire(import.meta.url)
/** Exercises diagnostic lifecycle, event capture and privacy through four real browser workers. */
test('preserves original select results and bounded private diagnostics', { timeout: 60000 }, async () => {
 const directory = await mkdtemp(join(webRoot, '.e2e-select-diagnostics-'))
 let child
 try {
  await writeFile(join(directory, 'playwright.config.ts'), `
import config from '../playwright.config'
export default { ...config, testDir: '.', globalTeardown: undefined, webServer: undefined, retries: 0, fullyParallel: true, outputDir: './results', projects: [{ name: 'diagnostics', use: config.projects[1].use }] }
`)
  await writeFile(join(directory, 'diagnostics.spec.ts'), `
import { test, expect } from '@playwright/test'
import { withRedirectSelectDiagnostics } from '../e2e/support/select-action-diagnostics'
for (const width of [390, 1280]) for (const outcome of ['success', 'failure']) test(width + ' ' + outcome, async ({ page }, info) => {
 await page.setViewportSize({ width, height: 800 })
 await page.setContent('<section data-testid="profile-page"><section data-testid="redirect-preference-panel"><form data-testid="redirect-preference-form" onsubmit="event.preventDefault()"><input role="combobox" value="private-account-password"><span class="v-select__selection-text">跟随域名默认</span><button type="button" data-testid="redirect-preference-save">Save</button></form></section></section><div class="v-overlay__content"><div role="listbox"><button role="option" aria-selected="false">确认页跳转</button></div></div><p>private-account-password</p>')
 const failure = new Error('Controlled original select failure')
 const action = async () => {
  await page.getByRole('combobox').press('Enter')
  await page.getByRole('option').click()
  await page.evaluate(() => {
   const key = Object.keys(window).find(key => key.startsWith('__moeurlRedirectSelectDiagnostics_'))
   window.__retainedSelectEvents = window[key].events
   for (let i = 0; i < 80; i++) document.dispatchEvent(new Event('click'))
  })
  if (outcome === 'failure') throw failure
  return 'original result'
 }
 if (outcome === 'failure') await expect(withRedirectSelectDiagnostics(page, info, action)).rejects.toBe(failure)
 else expect(await withRedirectSelectDiagnostics(page, info, action)).toBe('original result')
 expect(info.attachments.some(item => item.name === 'redirect-select-diagnostics')).toBe(outcome === 'failure')
 expect(await page.evaluate(() => Object.keys(window).filter(key => key.startsWith('__moeurlRedirectSelectDiagnostics_')))).toEqual([])
 const counts = await page.evaluate(() => {
  const events = window.__retainedSelectEvents, before = events.length
  events.length = 0
  for (const type of ['pointerdown', 'pointerup', 'mousedown', 'mouseup', 'click', 'keydown', 'focusin']) document.dispatchEvent(new Event(type))
  return { before, after: events.length }
 })
 expect(counts).toEqual({ before: 32, after: 0 })
})
`)
  const output = await new Promise((resolve, reject) => {
   child = spawn(process.execPath, [require.resolve('@playwright/test/cli'), 'test', '--config', join(directory, 'playwright.config.ts'), '--workers=4', '--reporter=line'], { cwd: webRoot, env: { ...process.env, MOEURL_E2E_WORKERS: '4' }, windowsHide: true })
   let stdout = '', stderr = ''
   child.stdout.on('data', chunk => { stdout += chunk.toString() })
   child.stderr.on('data', chunk => { stderr += chunk.toString() })
   const timer = setTimeout(() => { child?.kill(); reject(new Error('Select diagnostics probe timed out' + stdout + stderr)) }, 45000)
   child.once('error', error => { clearTimeout(timer); reject(error) })
   child.once('close', code => { clearTimeout(timer); resolve({ code, stdout, stderr }) })
  })
  assert.equal(output.code, 0, output.stdout + output.stderr)
  assert.match(output.stdout, /Running 4 tests using 4 workers/)
  assert.match(output.stdout, /4 passed/)
  const files = await readdir(join(directory, 'results'), { recursive: true })
  const diagnostics = files.filter(file => file.endsWith('redirect-select-diagnostics.json'))
  assert.equal(diagnostics.length, 2)
  for (const file of diagnostics) {
   const body = await readFile(join(directory, 'results', file), 'utf8')
   assert.ok(body.length < 65536)
   assert.equal(body.includes('private-account-password'), false)
   const value = JSON.parse(body)
   assert.equal(value.events.length, 32)
   assert.equal(value.initial.selection, '跟随域名默认')
   assert.equal(value.final.profilePresent, true)
  }
  process.stdout.write('Running 4 tests using 4 workers; 4 passed; two bounded failure JSON files verified.\n')
 } finally {
  child?.kill()
  await rm(directory, { recursive: true, force: true })
 }
})

