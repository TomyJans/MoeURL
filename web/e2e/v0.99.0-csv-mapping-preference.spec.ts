import { randomBytes } from 'node:crypto'
import { writeFile } from 'node:fs/promises'
import { expect, test as base } from '@playwright/test'
import type { APIRequestContext, BrowserContext, Locator, Page, TestInfo } from '@playwright/test'
import { withStageDiagnostics } from './support/stage-diagnostics'
import type { StageDiagnostics } from './support/stage-diagnostics'
import { e2eAdminPassword, e2eAdminUsername, expectNoHorizontalOverflow } from './support'

interface User { id: string; username: string }
interface Config { schemaVersion: 1; columnCount: number; columns: { target: number; title: number | null; tags: number | null; customSlug: number | null; redirectMode: number | null; expiresAt: number | null; maxVisits: number | null; intermediateDelaySeconds: number | null } }
interface Preference { config: Config | null; updatedAt: string | null }
interface Link { id: string; slug: string; targetUrl: string; title: string; tags: string[]; redirectMode: string; expiresAt: string | null; maxVisits: number | null; intermediateDelaySeconds: number }
interface Scenario { page: Page; other: Page; peer: Page; context: BrowserContext; manager: APIRequestContext; owner: User; second: User }
const resource = '/api/v1/user/csv-mapping-preference'
const password = 'csv-preset-disposable-account-99'
const touch = new WeakSet<Page>()
const pageDiagnostics = new WeakMap<Page, StageDiagnostics>()
const test = base.extend<{ scenario: Scenario }>({
  scenario: [async ({ browser, page: managerPage }, use, info) => {
    const manager = managerPage.request, contexts: BrowserContext[] = [], users: User[] = [], failures: unknown[] = []
    try {
      const baseURL = info.project.use.baseURL
      if (typeof baseURL !== 'string') throw new Error('Disposable Compose baseURL required')
      await post(manager, '/auth/login', { username: e2eAdminUsername, password: e2eAdminPassword })
      const language = info.title.includes(' en ') ? 'en' : 'zh-CN', width = info.title.includes('390px') ? 390 : 1280
      for (let index = 0; index < 2; index++) {
        // Dedicated admin-group fixtures avoid changing shared group permissions.
        users.push((await post<{ user: User }>(manager, '/admin/user/create', { username: 'csvpreset99-' + randomBytes(7).toString('hex'), password, nickname: 'CSV mapping preset fixture', groupKey: 'admin', status: 'active' })).user)
        const context = await browser.newContext({ baseURL, viewport: { width, height: 900 }, locale: language, hasTouch: width === 390, serviceWorkers: 'block', reducedMotion: 'reduce', colorScheme: language === 'en' ? 'dark' : 'light' })
        contexts.push(context)
        await context.addInitScript(language => { localStorage.setItem('moeurl.language', language); localStorage.setItem('moeurl.theme', language === 'en' ? 'dark' : 'light') }, language)
        await post(context.request, '/auth/login', { username: users[index]!.username, password })
      }
      const page = await contexts[0]!.newPage(), peer = await contexts[0]!.newPage(), other = await contexts[1]!.newPage()
      if (width === 390) for (const item of [page, peer, other]) touch.add(item)
      await attach(info, 'runtime', { browser: browser.version(), driverNode: process.version, language, width, owners: users.map(user => user.id), disposableDatabase: true })
      await use({ page, peer, other, context: contexts[0]!, manager, owner: users[0]!, second: users[1]! })
    } catch (error) { failures.push(error) } finally {
      for (const context of contexts) for (const page of context.pages()) {
        try { await page.unrouteAll({ behavior: 'wait' }) } catch (error) { failures.push(error) }
      }
      for (let index = 0; index < users.length; index++) {
        try {
          const context = contexts[index]
          if (context) {
            await post(context.request, '/auth/login', { username: users[index]!.username, password })
            for (const link of await links(context.request)) await post(manager, '/admin/short-link/delete', { id: link.id })
            expect(await links(context.request)).toEqual([])
          }
        } catch (error) { failures.push(error) }
        try { await post(manager, '/admin/user/update', { id: users[index]!.id, nickname: 'CSV mapping preset fixture', status: 'disabled' }) } catch (error) { failures.push(error) }
      }
      for (const context of contexts) { try { await context.close() } catch (error) { failures.push(error) } }
    }
    if (failures.length) throw new AggregateError(failures, 'CSV mapping preset scenario or owned cleanup failed')
  }, { timeout: 120_000 }],
})
test.use({ serviceWorkers: 'block', actionTimeout: 15_000 })

for (const language of ['zh-CN', 'en'] as const) for (const width of [1280, 390] as const) {
  test('v0.99.0 ' + language + ' ' + width + 'px persists explicit mapping, isolates owners, detects tab conflicts and creates all fields', async ({ scenario }, info) => {
    // Mobile Vuetify menus require real touch interactions. Under the full four-worker suite,
    // the eight-column review flow can consume most of the desktop budget before creation.
    test.setTimeout(width === 390 ? 300_000 : 180_000)
    const { page, peer, other, context, owner } = scenario, english = language === 'en'
    const nonce = randomBytes(5).toString('hex'), slug = 'preset99' + nonce, targetUrl = 'https://example.com/preset99/' + nonce
    const headers = ['Tags', 'Mode', 'URL', 'Code', 'Deadline', 'Cap', 'Title', 'Countdown']
    const text = csv(headers, [['["docs99","工程"]', 'intermediate', targetUrl, slug, '2099-01-01T00:00:00Z', '12', 'Preset title ' + nonce, '7']])
    const config: Config = { schemaVersion: 1, columnCount: 8, columns: { target: 2, title: 6, tags: 0, customSlug: 3, redirectMode: 1, expiresAt: 4, maxVisits: 5, intermediateDelaySeconds: 7 } }
    const writes: { path: string; body: unknown; owner?: string }[] = []
    page.on('request', request => {
      const path = new URL(request.url()).pathname
      if (request.method() === 'POST' && (path.startsWith(resource) || path.includes('/short-link/batch-create'))) writes.push({ path, body: request.postDataJSON(), owner: request.headers()['x-moeurl-expected-user-id'] })
    })
    await withStageDiagnostics([page, peer], info, 'csv-mapping', async diagnostics => {
      for (const item of [page, peer]) pageDiagnostics.set(item, diagnostics)
      try {
        let saved: Preference, cleared: Preference, resaved: Preference
        await diagnostics.step('open-upload', async () => { await open(page); await upload(page, text) })
        await diagnostics.step('configure-columns', async () => { await configure(page, headers, Object.values(config.columns), english) })
        await diagnostics.step('save-review', async () => {
          await prepare(page, 'save')
          await expect(page.getByTestId('csv-preset-confirmation')).toBeFocused()
          await capture(info, 'save-review-' + language + '-' + width, page)
        })
        await diagnostics.step('save-and-owner-isolation', async () => {
          saved = await confirmWrite(page, { config, expectedUpdatedAt: null })
          expect(await read(context.request, owner.id)).toEqual(saved)
          expect(await read(other.request, scenario.second.id)).toEqual({ config: null, updatedAt: null })
        })
        await diagnostics.step('peer-load', async () => {
          await open(peer); await upload(peer, text)
          await prepare(peer, 'load'); await activate(peer.getByTestId('csv-preset-confirm'))
          await expect(peer.getByTestId('bulk-create-preview')).toBeDisabled()
          await expect(peer.getByTestId('csv-preset-feedback')).toBeFocused()
        })
        await diagnostics.step('tab-conflict', async () => {
          await prepare(peer, 'save')
          // Both tabs reviewed the same exact version. The second mutation must conflict.
          await prepare(page, 'clear')
          cleared = await confirmWrite(page, { config: null, expectedUpdatedAt: saved.updatedAt })
          const conflicting = peer.waitForResponse(response => new URL(response.url()).pathname === resource + '/update')
          await activate(peer.getByTestId('csv-preset-confirm'))
          expect(await (await conflicting).json()).toMatchObject({ code: 300104 })
          await expect(peer.getByTestId('csv-preset-feedback')).toContainText(english ? 'Another operation' : '其他操作更新')
          await expect(peer.getByTestId('bulk-create-csv-mapping').getByRole('combobox').first()).toHaveValue(column(3, 'URL', english))
        })
        await diagnostics.step('resave', async () => {
          await prepare(page, 'save'); resaved = await confirmWrite(page, { config, expectedUpdatedAt: cleared.updatedAt })
        })
        await diagnostics.step('relogin-reopen', async () => {
          await activate(page.getByTestId('bulk-create-close'))
          await post(context.request, '/auth/logout', {})
          await post(context.request, '/auth/login', { username: owner.username, password })
          await page.reload(); await activate(page.getByTestId('bulk-create-open')); await upload(page, text)
          await expect(page.getByTestId('bulk-create-csv-mapping').getByRole('combobox').first()).toHaveValue('')
          expect(await read(context.request, owner.id)).toEqual(resaved)
        })
        const mapping = page.getByTestId('bulk-create-csv-mapping')
        await diagnostics.step('load-cancel-review', async () => { await prepare(page, 'load') })
        await diagnostics.step('load-cancel-action', async () => { await activate(page.getByTestId('csv-preset-cancel')) })
        await diagnostics.step('load-cancel-assertion', async () => { await expect(mapping.getByRole('combobox').first()).toHaveValue('') })
        await diagnostics.step('load-confirm-review', async () => { await prepare(page, 'load'); await capture(info, 'load-review-' + language + '-' + width, page) })
        await diagnostics.step('load-confirm-action', async () => {
          await activate(page.getByTestId('csv-preset-confirm'))
          await expect(page.getByTestId('bulk-create-preview')).toBeDisabled()
        })
        await diagnostics.step('apply-preview', async () => { await activate(page.getByTestId('bulk-create-mapping-apply')); await activate(page.getByTestId('bulk-create-preview')) })
        await diagnostics.step('create', async () => {
          const requestId = await page.getByTestId('bulk-create-request-id').innerText()
          const created = page.waitForResponse(response => new URL(response.url()).pathname === '/api/v1/short-link/batch-create-with-countdowns')
          await activate(page.getByTestId('bulk-create-submit'))
          expect(await (await created).json()).toMatchObject({ code: 0, data: { requestId, createdCount: 1 } })
        })
        await diagnostics.step('creation-proof', async () => {
          const persisted = await links(context.request)
          expect(persisted).toHaveLength(1)
          expect(persisted[0]).toMatchObject({ slug, targetUrl, title: 'Preset title ' + nonce, tags: ['docs99', '工程'], redirectMode: 'intermediate', maxVisits: 12, intermediateDelaySeconds: 7 })
          expect(Date.parse(persisted[0]!.expiresAt!)).toBe(Date.parse('2099-01-01T00:00:00Z'))
          expect(writes.filter(write => write.path === resource + '/update').map(write => write.body)).toEqual([{ config, expectedUpdatedAt: null }, { config: null, expectedUpdatedAt: saved.updatedAt }, { config, expectedUpdatedAt: cleared.updatedAt }])
          expect(writes.every(write => write.owner === owner.id)).toBe(true)
          expect(JSON.stringify(writes.filter(write => write.path.startsWith(resource)))).not.toContain(targetUrl)
          await attach(info, 'persistence-cas-creation-proof', { writes, saved, cleared, resaved, persisted, separateOwnerEmpty: true, tabConflict: 300104 })
        })
      } finally { for (const item of [page, peer]) pageDiagnostics.delete(item) }
    })
  })
}

test('v0.99.0 en 1280px retains unknown across reopen, keeps GET read-only and recovers through a server barrier', async ({ scenario }, info) => {
  const { page, context, owner } = scenario, secret = 'UNSELECTED_PRIVATE_99_' + randomBytes(5).toString('hex')
  const text = csv(['Private', 'URL', 'Title'], [[secret, 'https://example.com/explicit99', secret]])
  const config: Config = { schemaVersion: 1, columnCount: 3, columns: { target: 1, title: null, tags: null, customSlug: null, redirectMode: null, expiresAt: null, maxVisits: null, intermediateDelaySeconds: null } }
  const requests: { path: string; body: unknown }[] = []
  page.on('request', request => { if (request.method() === 'POST') requests.push({ path: new URL(request.url()).pathname, body: request.postDataJSON() }) })
  await open(page); await upload(page, text)
  await choose(page, page.getByTestId('bulk-create-csv-mapping').getByRole('combobox').first(), 'Column 2: URL')
  let committed: Preference | undefined
  await page.route('**' + resource + '/update', async route => {
    const actual = await route.fetch(); committed = ((await actual.json()) as { data: { preference: Preference } }).data.preference
    await route.abort('failed')
  }, { times: 1 })
  await prepare(page, 'save'); await activate(page.getByTestId('csv-preset-confirm'))
  await expect(page.getByTestId('csv-preset-recover')).toBeVisible()
  expect(committed?.config).toEqual(config)
  await activate(page.getByTestId('bulk-create-close')); await activate(page.getByTestId('bulk-create-open'))
  await expect(page.getByTestId('csv-preset-clear')).toBeDisabled()
  await upload(page, text); await prepare(page, 'load'); await activate(page.getByTestId('csv-preset-cancel'))
  await expect(page.getByTestId('csv-preset-clear')).toBeDisabled()
  const recovering = page.waitForResponse(response => new URL(response.url()).pathname === resource + '/recover')
  await activate(page.getByTestId('csv-preset-recover'))
  const recoveredResponse = await recovering, recovered = ((await recoveredResponse.json()) as { data: { preference: Preference } }).data.preference
  expect(recoveredResponse.request().method()).toBe('POST'); expect(recoveredResponse.request().postDataJSON()).toEqual({})
  expect(recovered.config).toEqual(config); expect(recovered.updatedAt).not.toBe(committed!.updatedAt)
  await expect(page.getByTestId('csv-preset-recover')).toHaveCount(0)
  await expect(page.getByTestId('bulk-create-csv-mapping').getByRole('combobox').first()).toHaveValue('')
  await prepare(page, 'load'); await activate(page.getByTestId('csv-preset-confirm'))
  await activate(page.getByTestId('bulk-create-mapping-apply')); await activate(page.getByTestId('bulk-create-preview'))
  const created = page.waitForResponse(response => new URL(response.url()).pathname === '/api/v1/short-link/batch-create')
  await activate(page.getByTestId('bulk-create-submit')); expect(await (await created).json()).toMatchObject({ code: 0 })
  expect(requests.filter(request => request.path === resource + '/update')).toHaveLength(1)
  expect(JSON.stringify(requests)).not.toContain(secret)
  expect(await read(context.request, owner.id)).toEqual(recovered)
  expect(await links(context.request)).toMatchObject([{ targetUrl: 'https://example.com/explicit99', title: '', tags: [] }])
  await attach(info, 'unknown-barrier-proof', { requests, committed, recovered, noAutomaticApply: true, noWriteRetry: true, ignoredSecretSent: false })
})

async function open(page: Page) { await page.goto('/link'); await activate(page.getByTestId('bulk-create-open')) }
async function upload(page: Page, text: string) { await page.getByTestId('bulk-create-mapping-file').setInputFiles({ name: 'LOCAL_ONLY_MAPPING_99.csv', mimeType: 'text/csv', buffer: Buffer.from(text) }); await expect(page.getByTestId('bulk-create-csv-mapping')).toBeVisible() }
function csv(headers: string[], rows: string[][]) { return [headers, ...rows].map(row => row.map(value => '"' + value.replaceAll('"', '""') + '"').join(',')).join('\r\n') + '\r\n' }
function column(index: number, header: string, english: boolean) { return english ? 'Column ' + index + ': ' + header : '第 ' + index + ' 列：' + header }
async function activate(control: Locator) {
  const diagnostics = pageDiagnostics.get(control.page())
  const selector = control.toString()
  const target = (['csv-preset-cancel', 'csv-preset-confirm', 'bulk-create-submit'] as const).find(testId => selector.includes("getByTestId('" + testId + "')")) ?? 'csv-control'
  const operation = <T>(name: 'scroll' | 'tap' | 'focus' | 'enter', action: () => Promise<T>) => diagnostics ? diagnostics.operation(target, name, action) : action()
  await operation('scroll', () => control.scrollIntoViewIfNeeded())
  if (touch.has(control.page())) {
    if (await control.getAttribute('role') === 'combobox') await operation('tap', () => control.locator('xpath=ancestor::*[contains(concat(" ", normalize-space(@class), " "), " v-field ")][1]').locator('.v-field__append-inner').tap())
    else await operation('tap', () => control.tap())
  } else { await operation('focus', () => control.focus()); await operation('enter', () => control.press('Enter')) }
}
async function choose(page: Page, control: Locator, name: string) { await activate(control); const option = page.getByRole('option', { name, exact: true }); if (touch.has(page)) await option.tap(); else await option.click(); await expect(control).toHaveValue(name) }
async function configure(page: Page, headers: string[], indices: Array<number | null>, english: boolean) {
  const mapping = page.getByTestId('bulk-create-csv-mapping')
  await mapping.locator('details > summary').click()
  for (let index = 0; index < indices.length; index++) { const position = indices[index]!; if (position !== null) await choose(page, mapping.getByRole('combobox').nth(index), column(position + 1, headers[position]!, english)) }
}
async function prepare(page: Page, action: 'save' | 'load' | 'clear') { await activate(page.getByTestId('csv-preset-' + action)); await expect(page.getByTestId('csv-preset-confirmation')).toBeVisible() }
async function confirmWrite(page: Page, input: { config: Config | null; expectedUpdatedAt: string | null }) {
  const waiting = page.waitForResponse(response => new URL(response.url()).pathname === resource + '/update')
  await activate(page.getByTestId('csv-preset-confirm')); const response = await waiting
  expect(response.request().postDataJSON()).toEqual(input); expect(response.headers()['cache-control']).toBe('no-store')
  const payload = await response.json() as { code: number; data: { preference: Preference } }; expect(payload.code).toBe(0)
  await expect(page.getByTestId('csv-preset-feedback')).toBeFocused(); return payload.data.preference
}
async function read(request: APIRequestContext, id: string) { const response = await request.get(resource, { headers: { 'X-MoeURL-Expected-User-ID': id } }); expect(response.status()).toBe(200); const value = await response.json() as { code: number; data: { preference: Preference } }; expect(value.code).toBe(0); return value.data.preference }
async function links(request: APIRequestContext) { const response = await request.get('/api/v1/short-link/list?page=1&pageSize=100'); expect(response.status()).toBe(200); const value = await response.json() as { code: number; data: { items: Link[] } }; expect(value.code).toBe(0); return value.data.items }
async function post<T = unknown>(request: APIRequestContext, path: string, data: unknown): Promise<T> { const response = await request.post('/api/v1' + path, { data }); expect(response.status()).toBe(200); const value = await response.json() as { code: number; data: T }; expect(value.code).toBe(0); return value.data }
async function capture(info: TestInfo, name: string, page: Page) {
  await expectNoHorizontalOverflow(page); await expect.poll(() => page.getByRole('dialog').evaluate(element => element.scrollWidth - element.clientWidth)).toBe(0)
  for (const action of await page.getByTestId('csv-preset-confirmation').getByRole('button').all()) { const box = await action.boundingBox(); expect(box).not.toBeNull(); expect(box!.height).toBeGreaterThanOrEqual(44); expect(box!.width).toBeLessThanOrEqual(page.viewportSize()!.width) }
  const path = info.outputPath(name + '.png'); await page.screenshot({ path, animations: 'disabled' }); await info.attach(name, { path, contentType: 'image/png' })
}
async function attach(info: TestInfo, name: string, value: unknown) { const path = info.outputPath(name + '.json'); await writeFile(path, JSON.stringify(value, null, 2)); await info.attach(name, { path, contentType: 'application/json' }) }
