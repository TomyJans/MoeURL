import { spawn } from 'node:child_process'
import { Buffer } from 'node:buffer'
import { mkdtemp, rm, writeFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { createRequire } from 'node:module'
import { join } from 'node:path'
import process from 'node:process'
import { clearTimeout, setTimeout } from 'node:timers'
import { fileURLToPath } from 'node:url'
import assert from 'node:assert/strict'
import test from 'node:test'

const webRoot = fileURLToPath(new URL('..', import.meta.url))
const require = createRequire(import.meta.url)

for (const failure of ['timeout', 'provider-delete-failure']) {
  test(`restores shared permissions and disposable resources after ${failure}`, { timeout: 30_000 }, async () => {
    const originalPermissions = ['short_link:create', 'short_link:read_own']
    let permissions = [...originalPermissions]
    let provider = true, link = true, group = true
    const events = []
    const pending = new Set()
    const timers = new Set()
    const directory = await mkdtemp(join(webRoot, '.e2e-oidc-cleanup-'))
    const server = createServer(async (request, response) => {
      response.setHeader('content-type', 'application/json')
      const reply = (data = {}, code = 0) => response.end(JSON.stringify({ code, data }))
      const chunks = []
      for await (const chunk of request) chunks.push(Buffer.from(chunk))
      const body = chunks.length ? JSON.parse(Buffer.concat(chunks).toString()) : {}
      switch (request.url) {
        case '/api/v1/auth/login':
        case '/api/v1/auth/logout': return reply()
        case '/api/v1/admin/user-group/list': return reply({ groups: [
          { key: 'user', permissions, updatedAt: 'current' },
          ...(group ? [{ key: 'custom', permissions: [], updatedAt: 'current' }] : []),
        ] })
        case '/api/v1/admin/user-group/update-permissions': {
          const next = body.permissions
          if (!next.includes('short_link:create')) { permissions = next; return reply() }
          // Longer than the test's entire deadline, so teardown must own a fresh budget.
          pending.add(response)
          const timer = setTimeout(() => {
            timers.delete(timer)
            pending.delete(response)
            permissions = next
            events.push('permissions restored')
            reply()
          }, 700)
          timers.add(timer)
          response.once('close', () => { if (!response.writableEnded) clearTimeout(timer) })
          return
        }
        case '/api/v1/admin/oidc/provider/list': return reply({ providers: provider ? [{ id: 'provider-id', key: 'mapped', updatedAt: 'current' }] : [] })
        case '/api/v1/admin/oidc/provider/delete':
          events.push('provider cleanup')
          if (failure === 'provider-delete-failure') return reply({}, 340100)
          provider = false
          return reply()
        case '/api/v1/admin/short-link/delete': link = false; events.push('link cleanup'); return reply()
        case '/api/v1/admin/user-group/delete': group = false; events.push('group cleanup'); return reply()
        case '/state': events.push('next scenario'); return reply({ permissions, provider, link, group })
        default: response.statusCode = 404; return reply()
      }
    })
    let child
    try {
      await new Promise((resolve, reject) => { server.once('error', reject); server.listen(0, '127.0.0.1', resolve) })
      const address = server.address()
      if (!address || typeof address === 'string') throw new Error('No cleanup probe port')
      const configPath = join(directory, 'playwright.config.ts')
      await writeFile(configPath, `export default { testDir: '.', timeout: 500, retries: 0, workers: 1, outputDir: './results', use: { baseURL: 'http://127.0.0.1:${address.port}' } }`)
      await writeFile(join(directory, 'cleanup.spec.ts'), `
  import { expect } from '@playwright/test'
  import { test } from '../e2e/oidc-group-mapping-fixture'
  test('interrupted mapping scenario', async ({ request, mappingResources }) => {
    mappingResources.providerKeys.push('mapped')
    mappingResources.linkIDs.push('link-id')
    mappingResources.groupKeys.push('custom')
    expect((await (await request.post('/api/v1/admin/user-group/update-permissions', { data: { permissions: ['short_link:read_own'] } })).json()).code).toBe(0)
    ${failure === 'timeout' ? 'await new Promise(() => {})' : "throw new Error('Controlled mapping scenario failure')"}
  })
  test('following scenario reads restored state', async ({ request }) => {
    expect((await (await request.get('/state')).json()).data).toEqual({
      permissions: ${JSON.stringify(originalPermissions)}, provider: ${failure === 'provider-delete-failure'}, link: false, group: false,
    })
  })
  `)
      const output = await new Promise((resolve, reject) => {
        child = spawn(process.execPath, [require.resolve('@playwright/test/cli'), 'test', '--config', configPath, '--reporter=json'], {
          cwd: webRoot, env: process.env, windowsHide: true,
        })
        let stdout = '', stderr = ''
        child.stdout?.on('data', chunk => { stdout += String(chunk) })
        child.stderr?.on('data', chunk => { stderr += String(chunk) })
        child.once('error', reject)
        child.once('close', code => resolve({ code, stdout, stderr }))
      })
      // The first child intentionally fails. Its replacement must still see a clean environment.
      assert.equal(output.code, 1, output.stdout + output.stderr)
      assert.deepEqual(events, ['permissions restored', 'provider cleanup', 'link cleanup', 'group cleanup', 'next scenario'])
      const report = JSON.parse(output.stdout)
      const results = report.suites.flatMap(suite => suite.specs.flatMap(spec => spec.tests.flatMap(test => test.results)))
      assert.equal(results.length, 2)
      assert.equal(results[0].status, failure === 'timeout' ? 'timedOut' : 'failed')
      assert.equal(results[1].status, 'passed')
      assert.deepEqual(results[1].errors, [])
      const errors = results[0].errors.map(error => error.message).join('\n')
      assert.ok(errors.includes(failure === 'timeout' ? 'Test timeout of 500ms exceeded' : 'Controlled mapping scenario failure'), errors)
      if (failure === 'timeout') assert.equal(results[0].errors.length, 1)
      else assert.ok(errors.includes('OIDC group mapping cleanup failed'), errors)
    } finally {
      if (child?.exitCode === null) child.kill()
      for (const timer of timers) clearTimeout(timer)
      for (const response of pending) response.destroy()
      server.closeAllConnections()
      await new Promise(resolve => server.close(() => resolve()))
      await rm(directory, { recursive: true, force: true })
    }
  })
}
