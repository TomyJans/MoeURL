import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { spawn } from 'node:child_process'
import console from 'node:console'
import { createServer } from 'node:http'
import { createRequire } from 'node:module'
import { mkdtemp, rm, writeFile } from 'node:fs/promises'
import { dirname, join } from 'node:path'
import process from 'node:process'
import { clearTimeout, setTimeout } from 'node:timers'
import { fileURLToPath } from 'node:url'
import test from 'node:test'

const webRoot = dirname(dirname(fileURLToPath(import.meta.url)))
const require = createRequire(import.meta.url)

/** Exercises the real controller/worker config reload and browser/request fixtures. */
test('routes all four workers and a replacement worker to their own environment', { timeout: 60_000 }, async () => {
  const servers = []
  const barriers = []
  const reached = new Set()
  const values = new Map()
  const directory = await mkdtemp(join(webRoot, '.e2e-routing-'))
  let child
  try {
    let appPort = 0
    for (const slot of [0, 1, 2, 3]) {
      const server = createServer(async (request, response) => {
        response.setHeader('content-type', 'application/json')
        if (request.url === '/barrier') {
          reached.add(slot)
          barriers.push(response)
          if (reached.size === 4) {
            for (const pending of barriers.splice(0)) pending.end('{}')
          }
          return
        }
        if (request.url === '/value' && request.method === 'POST') {
          const chunks = []
          for await (const chunk of request) chunks.push(Buffer.from(chunk))
          values.set(slot, JSON.parse(Buffer.concat(chunks).toString()))
        }
        response.end(JSON.stringify({ slot, value: values.get(slot) }))
      })
      servers.push(server)
      await new Promise((resolve, reject) => {
        server.once('error', reject)
        server.listen(slot === 0 ? 0 : appPort + slot, '127.0.0.1', () => resolve())
      })
      if (slot === 0) {
        const address = server.address()
        if (!address || typeof address === 'string') throw new Error('No routing probe port')
        appPort = address.port
      }
    }
    const configFile = join(directory, 'playwright.config.ts')
    await writeFile(configFile, `
import config from '../playwright.config'
export default {
  ...config,
  testDir: '.',
  globalTeardown: undefined,
  webServer: undefined,
  retries: 1,
  timeout: 15000,
  outputDir: './results',
  projects: [{ name: 'routing', use: config.projects[1].use }],
}
`)
    const spec = `
import { test, expect } from '@playwright/test'
import { e2eHost, e2eOIDCPort } from '../e2e/support'
test('isolated controller routing', async ({ browser, page, request, baseURL }, info) => {
  const slot = info.parallelIndex
  const expectedURL = 'http://127.0.0.1:' + (${appPort} + slot)
  expect(baseURL).toBe(expectedURL)
  expect(info.project.use.baseURL).toBe(expectedURL)
  expect(e2eHost).toBe('127.0.0.1:' + (${appPort} + slot))
  expect(e2eOIDCPort).toBe(String(19000 + slot))
  const value = { slot, worker: info.workerIndex, retry: info.retry, baseURL }
  expect(await (await request.post('/value', { data: value })).json()).toEqual({ slot, value })
  await request.get('/barrier')
  const response = await page.goto('/value')
  expect(page.url()).toBe(expectedURL + '/value')
  expect(await response.json()).toEqual({ slot, value })
  expect(await (await page.request.get('/value')).json()).toEqual({ slot, value })
  const context = await browser.newContext({ baseURL: info.project.use.baseURL })
  try {
    expect(await (await context.request.get('/value')).json()).toEqual({ slot, value })
  } finally {
    await context.close()
  }
  console.log('ROUTING_RECEIPT ' + JSON.stringify(value))
  if (slot === 0 && info.retry === 0) throw new Error('Controlled worker replacement')
})
`
    for (const slot of [0, 1, 2, 3]) await writeFile(join(directory, `routing-${slot}.spec.ts`), spec)
    const env = { ...process.env, MOEURL_E2E_WORKERS: '4', MOEURL_E2E_PORT: String(appPort), MOEURL_E2E_OIDC_PORT: '19000', MOEURL_E2E_SKIP_DOCKER: '1' }
    delete env.TEST_PARALLEL_INDEX
    delete env.TEST_WORKER_INDEX
    const output = await new Promise((resolve, reject) => {
      child = spawn(process.execPath, [require.resolve('@playwright/test/cli'), 'test', '--config', configFile, '--workers=4', '--reporter=json'], { cwd: webRoot, env, windowsHide: true })
      let stdout = '', stderr = ''
      child.stdout.on('data', (chunk) => { stdout += chunk.toString() })
      child.stderr.on('data', (chunk) => { stderr += chunk.toString() })
      const timeout = setTimeout(() => { child?.kill(); reject(new Error('Worker routing probe timed out')) }, 45_000)
      child.once('error', (error) => { clearTimeout(timeout); reject(error) })
      child.once('close', (code) => { clearTimeout(timeout); resolve({ code, stdout, stderr }) })
    })
    assert.equal(output.code, 0, output.stdout + output.stderr)
    const report = JSON.parse(output.stdout)
    assert.equal(report.stats.expected, 3)
    assert.equal(report.stats.flaky, 1)
    assert.equal(report.stats.unexpected, 0)
    assert.deepEqual([...reached].sort(), [0, 1, 2, 3])
    const receipts = report.suites.flatMap((suite) =>
      suite.specs.flatMap((spec) => spec.tests.flatMap((test) => test.results.flatMap((result) =>
        result.stdout.filter(({ text }) => text.startsWith('ROUTING_RECEIPT ')).map(({ text }) => JSON.parse(text.slice('ROUTING_RECEIPT '.length))),
      ))),
    )
    assert.equal(receipts.length, 5)
    assert.deepEqual(receipts.filter(({ retry }) => retry === 0).map(({ slot }) => slot).sort(), [0, 1, 2, 3])
    const replacement = receipts.find(({ retry }) => retry === 1)
    assert.equal(replacement.slot, 0)
    assert.ok(replacement.worker >= 4)
    console.info(JSON.stringify({ e2eWorkerRouting: { appPort, receipts } }))
  } finally {
    child?.kill()
    for (const response of barriers) response.destroy()
    await Promise.all(servers.map((server) => new Promise((resolve) => { server.closeAllConnections(); server.close(() => resolve()) })))
    await rm(directory, { recursive: true, force: true })
  }
})
