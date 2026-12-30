import assert from 'node:assert/strict'
import { spawn, spawnSync } from 'node:child_process'
import { once } from 'node:events'
import { createServer } from 'node:net'
import { request } from 'node:https'
import { fileURLToPath } from 'node:url'
import test from 'node:test'
import process from 'node:process'
import console from 'node:console'
import { URLSearchParams } from 'node:url'
import { setTimeout as delay } from 'node:timers/promises'

/** Reserves an unused port long enough to detect collisions in the selected test range. */
async function reserve(port, host = '127.0.0.1') {
  const server = createServer()
  server.listen(port, host)
  await once(server, 'listening')
  return server
}
/** Stops a fixture process and waits for its exit before releasing the test. */
async function stopChild(child) {
  if (child.exitCode !== null || child.signalCode !== null) return
  const exited = once(child, 'exit')
  child.kill('SIGTERM')
  await exited
}
/** Requests only the disposable TLS fixture with its deliberately self-signed certificate. */
function httpsGet(url) {
  return new Promise((resolve, reject) => {
    const call = request(url, { rejectUnauthorized: false }, response => { response.resume(); response.once('end', () => resolve({ status: response.statusCode, location: response.headers.location })) })
    call.once('error', reject)
    call.end()
  })
}
test('four IdPs publish isolated HTTPS authorization endpoints and release both listeners', { timeout: 30_000 }, async () => {
  let firstPort = 23000
  let reservations = []
  for (let attempt = 0; attempt < 30; attempt += 1) {
    try {
      for (const offset of [0, 1, 2, 3, 1000, 1001, 1002, 1003]) reservations.push(await reserve(firstPort + offset))
      break
    } catch {
      await Promise.all(reservations.map(server => new Promise(resolve => server.close(resolve))))
      reservations = []
      firstPort += 8
    }
  }
  assert.equal(reservations.length, 8)
  await Promise.all(reservations.map(server => new Promise(resolve => server.close(resolve))))
  const children = []
  try {
    for (let index = 0; index < 4; index += 1) {
      const port = firstPort + index
      const child = spawn(process.execPath, [fileURLToPath(new URL('../e2e/oidc-provider.mjs', import.meta.url))], { env: { ...process.env, OIDC_PORT: String(port), OIDC_HTTPS_PORT: String(port + 1000) }, stdio: 'ignore', windowsHide: true })
      children.push(child)
      let discovery
      for (let attempt = 0; attempt < 100; attempt += 1) {
        try { const response = await fetch(`http://127.0.0.1:${port}/.well-known/openid-configuration`); discovery = await response.json(); break } catch { await delay(30) }
      }
      assert.equal(discovery.issuer, `http://127.0.0.1:${port}`)
      assert.equal(discovery.authorization_endpoint, `https://127.0.0.1:${port + 1000}/authorize`)
      assert.equal(discovery.token_endpoint, `http://127.0.0.1:${port}/token`)
      const params = new URLSearchParams({ client_id: 'moeurl-allowed', redirect_uri: 'http://127.0.0.1/callback', response_type: 'code', state: 'probe', nonce: 'probe', code_challenge: 'probe', code_challenge_method: 'S256', scope: 'openid' })
      const response = await httpsGet(`${discovery.authorization_endpoint}?${params}`)
      assert.equal(response.status, 302)
      assert.equal(new URL(response.location).searchParams.get('state'), 'probe')
      console.info(JSON.stringify({ worker: index, httpPort: port, httpsPort: port + 1000, discovery: true, httpsAuthorization: true }))
    }
  } finally {
    await Promise.all(children.map(stopChild))
  }
  const released = []
  try { for (const offset of [0, 1, 2, 3, 1000, 1001, 1002, 1003]) released.push(await reserve(firstPort + offset)) }
  finally { await Promise.all(released.map(server => new Promise(resolve => server.close(resolve)))) }
  assert.equal(released.length, 8)
})

test('fixture cleanup completes when a child already exited before cleanup registration', { timeout: 1_000 }, async () => {
  const child = spawn(process.execPath, ['-e', 'process.exit(1)'], { stdio: 'ignore', windowsHide: true })
  await once(child, 'exit')
  await stopChild(child)
  assert.equal(child.exitCode, 1)
})

test('an occupied HTTPS listener makes the fixture exit and releases its HTTP listener', { timeout: 15_000 }, async () => {
  const blocker = await reserve(0, '0.0.0.0')
  const port = blocker.address().port
  const child = spawn(process.execPath, [fileURLToPath(new URL('../e2e/oidc-provider.mjs', import.meta.url))], { env: { ...process.env, OIDC_PORT: String(port + 1), OIDC_HTTPS_PORT: String(port) }, stdio: 'ignore', windowsHide: true })
  try { assert.equal((await once(child, 'exit'))[0], 1) }
  finally { child.kill(); await new Promise(resolve => blocker.close(resolve)) }
  const released = await reserve(port + 1)
  await new Promise(resolve => released.close(resolve))
})

for (const [app, oidc, workers, expected] of [
  [20000, 19000, 4, false], [19001, 19000, 4, false], [8080, 64536, 1, false], [8080, 64532, 4, true],
  [18080, 7080, 1, false], [18080, 7077, 4, false], [18080, 8080, 1, false], [18080, 8077, 4, false],
  [18080, 7076, 4, true], [18080, 7081, 4, true], [18080, 8076, 4, true], [18080, 8081, 4, true],
  [8080, 19000, 4, true],
]) test(`checks complete app/HTTP/HTTPS ranges ${app}/${oidc}/${workers}`, () => {
  const result = spawnSync(process.execPath, ['--input-type=module', '-e', `await import(${JSON.stringify(new URL('../e2e/support.ts', import.meta.url).href)})`], { env: { ...process.env, MOEURL_E2E_PORT: String(app), MOEURL_E2E_OIDC_PORT: String(oidc), MOEURL_E2E_WORKERS: String(workers) }, encoding: 'utf8', windowsHide: true })
  assert.equal(result.status === 0, expected, result.stderr)
})
