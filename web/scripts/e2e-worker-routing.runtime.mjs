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

/** Waits until one HTTP server owns the requested loopback port. */
async function listenServer(server, port) {
  await new Promise((resolve, reject) => {
    const onError = (error) => { server.off('listening', onListening); reject(error) }
    const onListening = () => { server.off('error', onError); resolve() }
    server.once('error', onError)
    server.once('listening', onListening)
    server.listen(port, '127.0.0.1')
  })
}

/** Releases listening and partially started servers before another allocation attempt. */
async function closeServers(servers) {
  await Promise.all(servers.map((server) => new Promise((resolve) => {
    server.closeAllConnections()
    server.close(() => resolve())
  })))
}

/** Keeps all four consecutive ports reserved until the routing probe finishes. */
async function listenRoutingServers(createSlotServer, listen = listenServer) {
  const portRangeError = new RangeError('Four consecutive routing ports must fit within 1..65535')
  for (let attempt = 0; attempt < 20; attempt += 1) {
    const servers = []
    let appPort = 0
    try {
      for (const slot of [0, 1, 2, 3]) {
        const server = createSlotServer(slot)
        servers.push(server)
        await listen(server, slot === 0 ? 0 : appPort + slot)
        if (slot === 0) {
          const address = server.address()
          if (!address || typeof address === 'string') throw new Error('No routing probe port')
          appPort = address.port
          if (appPort > 65532) throw portRangeError
        }
      }
      return { appPort, servers }
    } catch (error) {
      await closeServers(servers)
      if ((error.code !== 'EADDRINUSE' && error !== portRangeError) || attempt === 19) throw error
    }
  }
}

test('releases the whole port group and retries after a port collision', async () => {
  const created = []
  let calls = 0
  const allocation = await listenRoutingServers(() => {
    const server = createServer()
    created.push(server)
    return server
  }, async (server, port) => {
    calls += 1
    if (calls === 2) throw Object.assign(new Error('Controlled occupied port'), { code: 'EADDRINUSE' })
    await listenServer(server, port)
  })
  try {
    assert.ok(created.length >= 6)
    assert.ok(created.slice(0, -4).every((server) => !server.listening && server.address() === null))
    assert.deepEqual(allocation.servers.map((server) => server.address().port), [0, 1, 2, 3].map((slot) => allocation.appPort + slot))
  } finally {
    await closeServers(allocation.servers)
  }
})

test('releases candidates beyond the upper port boundary before retrying all four ports', async () => {
  const created = []
  const ports = []
  const allocation = await listenRoutingServers(() => {
    const server = createServer()
    if (created.length === 0) {
      const actualAddress = server.address.bind(server)
      server.address = () => {
        const address = actualAddress()
        return address && typeof address !== 'string' ? { ...address, port: 65533 } : address
      }
    }
    created.push(server)
    return server
  }, async (server, port) => {
    ports.push(port)
    if (created[0].listening && server !== created[0]) throw new RangeError('The upper candidate must be released before another listen')
    await listenServer(server, port)
  })
  try {
    assert.ok(created.length >= 5)
    assert.ok(created.slice(0, -4).every((server) => !server.listening && server.address() === null))
    assert.ok(ports.filter((port) => port === 0).length >= 2)
    assert.ok(allocation.appPort <= 65532)
    assert.deepEqual(allocation.servers.map((server) => server.address().port), [0, 1, 2, 3].map((slot) => allocation.appPort + slot))
  } finally {
    await closeServers(allocation.servers)
  }
})

test('propagates non-collision allocation failures after releasing every server', async () => {
  const created = []
  const failure = Object.assign(new Error('Controlled permission failure'), { code: 'EACCES' })
  await assert.rejects(listenRoutingServers(() => {
    const server = createServer()
    created.push(server)
    return server
  }, async (server, port) => {
    if (created.length === 2) throw failure
    await listenServer(server, port)
  }), (error) => error === failure)
  assert.equal(created.length, 2)
  assert.ok(created.every((server) => !server.listening && server.address() === null))
})

test('stops after twenty occupied port groups and leaves no listeners', async () => {
  const created = []
  const failure = Object.assign(new Error('Controlled persistent port collision'), { code: 'EADDRINUSE' })
  await assert.rejects(listenRoutingServers(() => {
    const server = createServer()
    created.push(server)
    return server
  }, async () => { throw failure }), (error) => error === failure)
  assert.equal(created.length, 20)
  assert.ok(created.every((server) => !server.listening && server.address() === null))
})

/** Exercises the real controller/worker config reload and browser/request fixtures. */
test('routes all four workers and a replacement worker to their own environment', { timeout: 60_000 }, async () => {
  let servers = []
  const barriers = []
  const reached = new Set()
  const values = new Map()
  const directory = await mkdtemp(join(webRoot, '.e2e-routing-'))
  let child
  try {
    const allocation = await listenRoutingServers((slot) => createServer(async (request, response) => {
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
    }))
    servers = allocation.servers
    const appPort = allocation.appPort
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
    await closeServers(servers)
    await rm(directory, { recursive: true, force: true })
  }
})
