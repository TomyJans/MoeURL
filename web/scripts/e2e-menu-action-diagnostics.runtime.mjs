import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { mkdtemp, readFile, readdir, rm, writeFile } from 'node:fs/promises'
import { createRequire } from 'node:module'
import { dirname, join } from 'node:path'
import process from 'node:process'
import { clearTimeout, setTimeout } from 'node:timers'
import { fileURLToPath } from 'node:url'
import test from 'node:test'

const webRoot = dirname(dirname(fileURLToPath(import.meta.url)))
const require = createRequire(import.meta.url)

/** Verifies diagnostics survive the text reporter and directory-only CI artifact upload. */
test('persists failed menu events while preserving the original failure', { timeout: 60_000 }, async () => {
  const directory = await mkdtemp(join(webRoot, '.e2e-diagnostics-'))
  let child
  try {
    const configFile = join(directory, 'playwright.config.ts')
    await writeFile(configFile, `
import config from '../playwright.config'
export default {
  ...config,
  testDir: '.',
  globalTeardown: undefined,
  webServer: undefined,
  retries: 0,
  outputDir: './results',
  projects: [{ name: 'diagnostics', use: config.projects[1].use }],
}
`)
    await writeFile(join(directory, 'diagnostics.spec.ts'), `
import { test, expect } from '@playwright/test'
import { withMenuActionDiagnostics } from '../e2e/support/menu-action-diagnostics'

/** Keeps a test-only event-array reference so deleting the diagnostic key cannot hide listeners. */
async function rememberEvents(page) {
  await page.evaluate(() => {
    const key = Object.keys(window).find(key => key.startsWith('__moeurlMenuActionDiagnostics_'))
    if (!key) throw new Error('Missing installed diagnostics')
    window.__moeurlRetainedEvents = window[key].events
  })
}
/** Dispatches every captured event type after cleanup and observes the retained array directly. */
async function expectListenersRemoved(page) {
  const counts = await page.evaluate(() => {
    const events = window.__moeurlRetainedEvents
    const before = events.length
    for (const type of ['pointerdown', 'pointerup', 'mousedown', 'mouseup', 'click', 'focusin']) {
      document.dispatchEvent(new Event(type))
    }
    const after = events.length
    delete window.__moeurlRetainedEvents
    return { before, after }
  })
  expect(counts.before).toBeLessThan(58)
  expect(counts.after).toBe(counts.before)
  expect(await page.evaluate(() => Object.keys(window).filter(key => key.startsWith('__moeurlMenuActionDiagnostics_')))).toEqual([])
}

test('preserves original results, exception identity and listener cleanup', async ({ page }, info) => {
  await page.setContent('<button role="menuitem" aria-disabled="false">Configure</button>')
  const result = await withMenuActionDiagnostics(page, info, 'successful-menu-action', async () => {
    await page.getByRole('menuitem').click()
    await rememberEvents(page)
    return 'original result'
  })
  expect(result).toBe('original result')
  await expectListenersRemoved(page)
  const failure = new Error('Controlled original menu action failure')
  await expect(withMenuActionDiagnostics(page, info, 'failed-menu-action', async () => {
    await page.getByRole('menuitem').click()
    await rememberEvents(page)
    throw failure
  })).rejects.toBe(failure)
  await expectListenersRemoved(page)
})

test('controlled menu action failure', async ({ page }, info) => {
  test.fail()
  await page.setContent('<button role="menuitem" aria-disabled="false">Configure</button>')
  await withMenuActionDiagnostics(page, info, 'controlled-failed-menu-action', async () => {
    await page.getByRole('menuitem').click()
    throw new Error('Controlled original menu action failure')
  })
})
`)
    const output = await new Promise((resolve, reject) => {
      child = spawn(process.execPath, [require.resolve('@playwright/test/cli'), 'test', '--config', configFile, '--workers=4', '--reporter=line'], {
        cwd: webRoot,
        env: { ...process.env, MOEURL_E2E_WORKERS: '4' },
        windowsHide: true,
      })
      let stdout = '', stderr = ''
      child.stdout.on('data', chunk => { stdout += chunk.toString() })
      child.stderr.on('data', chunk => { stderr += chunk.toString() })
      const timeout = setTimeout(() => { child?.kill(); reject(new Error('Menu diagnostics probe timed out')) }, 45_000)
      child.once('error', error => { clearTimeout(timeout); reject(error) })
      child.once('close', code => { clearTimeout(timeout); resolve({ code, stdout, stderr }) })
    })
    assert.equal(output.code, 0, output.stdout + output.stderr)
    const resultsRoot = join(directory, 'results')
    const files = await readdir(resultsRoot, { recursive: true })
    const diagnostics = files.filter(file => file.endsWith('controlled-failed-menu-action.json'))
    assert.ok(diagnostics.length > 0, 'Failed menu events must exist inside the uploaded results directory')
    assert.equal(files.some(file => file.endsWith('successful-menu-action.json')), false)
    const events = JSON.parse(await readFile(join(resultsRoot, diagnostics[0]), 'utf8'))
    assert.ok(events.some(event => event.type === 'pointerdown' && event.role === 'menuitem' && event.ariaDisabled === 'false'))
    assert.ok(events.some(event => event.type === 'click' && event.role === 'menuitem'))
    assert.ok(events.length <= 64)
  } finally {
    child?.kill()
    await rm(directory, { recursive: true, force: true })
  }
})
