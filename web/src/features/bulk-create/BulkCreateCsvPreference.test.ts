import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/vue'
import { QueryClient, VueQueryPlugin } from '@tanstack/vue-query'
import { createI18n } from 'vue-i18n'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { messages } from '@/app/i18n'
import { createDeferred } from '@/test/deferred'
import type { CsvMappingConfig } from '@/entities/user/csv-mapping-preference'
import { toast } from 'vue-sonner'
import { componentStubs } from '@/test/component-stubs'
import BulkCreateDialog from './BulkCreateDialog.vue'

const clients: QueryClient[] = []
vi.mock('vue-sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))
const user = { id: '00000000-0000-0000-0000-000000009904', username: 'preset-ui', nickname: '', group: 'user', permissions: ['short_link:create', 'domain:use_default', 'short_link:set_metadata', 'short_link:custom_slug', 'short_link:use_intermediate', 'short_link:use_confirmation', 'short_link:set_expiration', 'short_link:set_max_visits'] }
const version = '2026-12-31T01:02:03.123456Z'
const baseConfig = { schemaVersion: 1, columnCount: 3, columns: { target: 1, title: null, tags: null, customSlug: null, redirectMode: null, expiresAt: null, maxVisits: null, intermediateDelaySeconds: null } }
const envelope = (data: unknown, code = 0) => new Response(JSON.stringify({ code, message: '', data, meta: {} }))
function mount(locale = 'en') {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } }); clients.push(client)
  client.setQueryData(['auth', 'me'], { user })
  const requests: { path: string; input: unknown }[] = []
  let intercept: ((path: string, input: unknown) => Promise<Response> | Response | undefined) | undefined
  const server: { config: CsvMappingConfig | null; updatedAt: string | null } = { config: structuredClone(baseConfig) as CsvMappingConfig, updatedAt: version }
  const fetcher = vi.fn<typeof fetch>(async (url, init) => {
    const path = String(url), input = init?.body ? JSON.parse(String(init.body)) : undefined
    requests.push({ path, input })
    const custom = intercept?.(path, input)
    if (custom) return custom
    if (path.endsWith('/auth/me')) return envelope({ user: client.getQueryData<{ user: typeof user }>(['auth', 'me'])!.user })
    if (path.endsWith('/csv-mapping-preference')) return envelope({ preference: server })
    if (path.endsWith('/csv-mapping-preference/update')) return envelope({ preference: { config: input.config, updatedAt: version } })
    return envelope({ requestId: input.requestId, createdCount: 1 })
  })
  vi.stubGlobal('fetch', fetcher)
  const view = render(BulkCreateDialog, { global: { plugins: [createI18n({ legacy: false, locale, fallbackLocale: 'en', messages }), [VueQueryPlugin, { queryClient: client }]], stubs: componentStubs } })
  return { client, requests, fetcher, view, server, intercept: (handler: NonNullable<typeof intercept>) => { intercept = handler } }
}
async function select(text = 'Private,address,title\nUNSELECTED_SECRET_99,https://example.com/chosen,Chosen') {
  const file = new File([text], 'NEVER_UPLOAD_FILENAME.csv', { type: 'text/csv' })
  Object.defineProperty(file, 'arrayBuffer', { value: async () => new TextEncoder().encode(text).buffer })
  const input = screen.getByTestId('bulk-create-mapping-file') as HTMLInputElement
  Object.defineProperty(input, 'files', { value: [file], configurable: true }); await fireEvent.change(input)
  await waitFor(() => expect(screen.queryByTestId('bulk-create-csv-mapping')).toBeTruthy())
}
afterEach(() => { cleanup(); clients.splice(0).forEach(client => client.clear()); vi.unstubAllGlobals(); vi.restoreAllMocks(); vi.clearAllMocks() })

async function prepare(kind: string) {
  await fireEvent.click(screen.getByTestId('csv-preset-' + kind))
  await waitFor(() => expect(screen.queryByTestId('csv-preset-confirmation')).toBeTruthy())
}
async function stage() { await fireEvent.click(screen.getByTestId('bulk-create-open')); await select() }

describe('explicit CSV mapping preference controls', () => {
  it('rejects invalid selections locally and focuses repeated feedback', async () => {
    const { requests } = mount(); await stage()
    await fireEvent.click(screen.getByTestId('csv-preset-save'))
    expect(requests).toEqual([])
    expect(document.activeElement).toBe(screen.getByTestId('csv-preset-feedback'))
    ;(screen.getByTestId('csv-preset-save') as HTMLElement).focus()
    await fireEvent.click(screen.getByTestId('csv-preset-save'))
    expect(document.activeElement).toBe(screen.getByTestId('csv-preset-feedback'))
  })
  it.each([true, false])('reviews every position and the exact CAS version before saving, existing=%s', async existing => {
    const { requests, server } = mount(); if (!existing) { server.config = null; server.updatedAt = null }
    await stage(); await fireEvent.update(screen.getAllByRole('combobox')[0]!, '1')
    await prepare('save')
    expect(requests).toHaveLength(1)
    expect(document.activeElement).toBe(screen.getByTestId('csv-preset-confirmation'))
    await fireEvent.click(screen.getByTestId('csv-preset-confirm'))
    await waitFor(() => expect(requests).toHaveLength(2))
    expect(requests[1]).toEqual({ path: '/api/v1/user/csv-mapping-preference/update', input: { config: baseConfig, expectedUpdatedAt: existing ? version : null } })
    await waitFor(() => expect(screen.getByTestId('csv-preset-feedback').textContent).toContain('saved'))
    expect(JSON.stringify(requests)).not.toMatch(/UNSELECTED_SECRET_99|NEVER_UPLOAD_FILENAME|Private|Chosen/)
  })
  it('clears only after confirmation and keeps every current control and the manual draft', async () => {
    const { requests, view } = mount(); await fireEvent.click(screen.getByTestId('bulk-create-open'))
    await fireEvent.update(view.container.querySelector('textarea')!, 'https://example.com/manual')
    await select(); await fireEvent.update(screen.getAllByRole('combobox')[0]!, '1')
    await prepare('clear'); await fireEvent.click(screen.getByTestId('csv-preset-cancel'))
    expect(requests).toHaveLength(1)
    await prepare('clear'); await fireEvent.click(screen.getByTestId('csv-preset-confirm'))
    await waitFor(() => expect(requests).toHaveLength(3))
    expect(requests[2]!.input).toEqual({ config: null, expectedUpdatedAt: version })
    await waitFor(() => expect(screen.getByTestId('csv-preset-feedback').textContent).toContain('cleared'))
    expect((screen.getAllByRole('combobox')[0] as HTMLSelectElement).value).toBe('1')
    await fireEvent.click(screen.getByTestId('bulk-create-mapping-cancel'))
    expect(view.container.querySelector('textarea')!.value).toBe('https://example.com/manual')
  })
  it.each(['load', 'clear'])('reports an empty preset for %s without replacing choices', async action => {
    const { server } = mount(); server.config = null; server.updatedAt = null; await stage()
    await fireEvent.update(screen.getAllByRole('combobox')[0]!, '1')
    await fireEvent.click(screen.getByTestId('csv-preset-' + action))
    await waitFor(() => expect(screen.getByTestId('csv-preset-feedback').textContent).toContain('No preset'))
    expect(screen.queryByTestId('csv-preset-confirmation')).toBeNull()
    expect((screen.getAllByRole('combobox')[0] as HTMLSelectElement).value).toBe('1')
  })
  it('rejects a different column count while preserving controls', async () => {
    const { server } = mount(); server.config!.columnCount = 2; await stage()
    await fireEvent.click(screen.getByTestId('csv-preset-load'))
    await waitFor(() => expect(screen.getByTestId('csv-preset-feedback').textContent).toContain('different column count'))
    expect(screen.queryByTestId('csv-preset-confirmation')).toBeNull()
  })
  it('rejects saved optional fields after structural permission is absent and keeps manual mapping usable', async () => {
    const { server, client, requests } = mount(); server.config!.columns.title = 2
    client.setQueryData(['auth', 'me'], { user: { ...user, permissions: ['short_link:create', 'domain:use_default'] } })
    await stage(); await fireEvent.click(screen.getByTestId('csv-preset-load'))
    await waitFor(() => expect(screen.getByTestId('csv-preset-feedback').textContent).toContain('permissions'))
    await fireEvent.update(screen.getAllByRole('combobox')[0]!, '1')
    await fireEvent.click(screen.getByTestId('bulk-create-mapping-apply'))
    expect(requests).toHaveLength(1)
  })
  it.each([100001, 300104, 120001, 900000])('keeps choices and provides a safe response for save code %i', async code => {
    const { intercept, requests } = mount(); await stage()
    await fireEvent.update(screen.getAllByRole('combobox')[0]!, '1')
    await prepare('save')
    intercept(path => path.endsWith('/update') ? envelope(null, code) : undefined)
    await fireEvent.click(screen.getByTestId('csv-preset-confirm'))
    await waitFor(() => expect(requests.some(request => request.path.endsWith('/update'))).toBe(true))
    if (code !== 120001) await waitFor(() => expect(screen.queryByTestId('csv-preset-feedback')).toBeTruthy())
    expect((screen.getAllByRole('combobox')[0] as HTMLSelectElement).value).toBe('1')
    expect(requests.filter(request => request.path.endsWith('/update'))).toHaveLength(1)
  })
  it('allows manual editing after a read failure and never displays upstream text', async () => {
    const { intercept, requests } = mount(); await stage()
    intercept(() => { throw new Error('UNSELECTED_SECRET_99') })
    await fireEvent.click(screen.getByTestId('csv-preset-load'))
    await waitFor(() => expect(screen.getByTestId('csv-preset-feedback').textContent).toContain('could not be read'))
    expect(document.body.textContent).not.toContain('UNSELECTED_SECRET_99')
    await fireEvent.update(screen.getAllByRole('combobox')[0]!, '1')
    await fireEvent.click(screen.getByTestId('bulk-create-mapping-apply'))
    expect(requests).toHaveLength(1)
  })
  it.each(['file', 'picker', 'same-value', 'match', 'cancel', 'close'])('retires a load approval for %s intent', async intent => {
    const { requests } = mount(); await stage(); await prepare('load')
    if (intent === 'file') await select()
    else if (intent === 'picker') await fireEvent.click(screen.getByTestId('bulk-create-mapping-file'))
    else if (intent === 'same-value') await fireEvent.update(screen.getAllByRole('combobox')[0]!, '')
    else if (intent === 'match') await fireEvent.click(screen.getByRole('button', { name: 'Match empty choices by header' }))
    else if (intent === 'cancel') await fireEvent.click(screen.getByTestId('bulk-create-mapping-cancel'))
    else { await fireEvent.click(screen.getByTestId('bulk-create-close')); await fireEvent.click(screen.getByTestId('bulk-create-open')); await select() }
    expect(screen.queryByTestId('csv-preset-confirmation')).toBeNull()
    expect(requests).toHaveLength(1)
  })
  it('isolates a delayed old read after same-content new File selection', async () => {
    const { intercept, requests } = mount(), old = createDeferred<Response>(); await stage()
    intercept(() => old.promise)
    await fireEvent.click(screen.getByTestId('csv-preset-load'))
    await select(); await fireEvent.update(screen.getAllByRole('combobox')[0]!, '2')
    old.resolve(envelope({ preference: { config: baseConfig, updatedAt: version } }))
    await waitFor(() => expect(requests).toHaveLength(1))
    await fireEvent.click(screen.getByRole('button', { name: 'Match empty choices by header' }))
    expect(screen.queryByTestId('csv-preset-confirmation')).toBeNull()
    expect((screen.getAllByRole('combobox')[0] as HTMLSelectElement).value).toBe('2')
    expect(vi.mocked(toast.success)).not.toHaveBeenCalled()
  })
  it('retains unknown across GET and permits explicit Recover retries without resending the old write', async () => {
    const { intercept, requests } = mount(); await stage()
    await fireEvent.update(screen.getAllByRole('combobox')[0]!, '1'); await prepare('save')
    let recovery = 0
    intercept(path => {
      if (path.endsWith('/update')) throw new Error('lost')
      if (path.endsWith('/recover')) {
        recovery++
        if (recovery === 1) throw new Error('lost recovery')
        return envelope({ preference: { config: baseConfig, updatedAt: '2026-12-31T01:02:04.123456Z' } })
      }
      return undefined
    })
    await fireEvent.click(screen.getByTestId('csv-preset-confirm'))
    await waitFor(() => expect(screen.getByTestId('csv-preset-recover')).toBeTruthy())
    expect((screen.getByTestId('csv-preset-save') as HTMLButtonElement).disabled).toBe(true)
    await prepare('load'); await fireEvent.click(screen.getByTestId('csv-preset-cancel'))
    expect((screen.getByTestId('csv-preset-save') as HTMLButtonElement).disabled).toBe(true)
    await fireEvent.click(screen.getByTestId('csv-preset-recover'))
    await waitFor(() => expect(requests.filter(request => request.path.endsWith('/recover'))).toHaveLength(1))
    await waitFor(() => expect((screen.getByTestId('csv-preset-recover') as HTMLButtonElement).disabled).toBe(false))
    await fireEvent.click(screen.getByTestId('csv-preset-recover'))
    await waitFor(() => expect(screen.queryByTestId('csv-preset-recover')).toBeNull())
    expect(requests.filter(request => request.path.endsWith('/recover')).map(request => request.input)).toEqual([{}, {}])
    expect(requests.filter(request => request.path.endsWith('/update'))).toHaveLength(1)
    expect(screen.getByTestId('csv-preset-feedback').textContent).toContain('old write result remains unconfirmed')
    expect((screen.getAllByRole('combobox')[0] as HTMLSelectElement).value).toBe('1')
  })
  it('keeps Recover reachable after applying and previewing a mapping and blocks creation', async () => {
    const { intercept, requests } = mount(); await stage()
    await fireEvent.update(screen.getAllByRole('combobox')[0]!, '1'); await prepare('save')
    intercept(path => { if (path.endsWith('/update')) throw new Error('lost'); return undefined })
    await fireEvent.click(screen.getByTestId('csv-preset-confirm'))
    await waitFor(() => expect(screen.queryByTestId('csv-preset-recover')).toBeTruthy())
    await fireEvent.click(screen.getByTestId('bulk-create-mapping-apply')); await fireEvent.click(screen.getByTestId('bulk-create-preview'))
    expect(screen.getByTestId('csv-preset-recover')).toBeTruthy()
    expect((screen.getByTestId('bulk-create-submit') as HTMLButtonElement).disabled).toBe(true)
    await fireEvent.click(screen.getByTestId('bulk-create-submit'))
    expect(requests.filter(request => request.path.includes('/short-link/'))).toHaveLength(0)
  })
  it('blocks duplicate actions and creation while recovery is in flight, then keeps newer manual choices', async () => {
    const { intercept, requests } = mount(), barrier = createDeferred<Response>(); await stage()
    await fireEvent.update(screen.getAllByRole('combobox')[0]!, '1'); await prepare('save')
    intercept(path => {
      if (path.endsWith('/update')) throw new Error('lost')
      if (path.endsWith('/recover')) return barrier.promise
      return undefined
    })
    await fireEvent.click(screen.getByTestId('csv-preset-confirm'))
    await waitFor(() => expect(screen.queryByTestId('csv-preset-recover')).toBeTruthy())
    await fireEvent.click(screen.getByTestId('csv-preset-recover'))
    expect(screen.getByRole('status').textContent).toContain('Recovering')
    expect((screen.getByTestId('csv-preset-load') as HTMLButtonElement).disabled).toBe(true)
    await fireEvent.update(screen.getAllByRole('combobox')[0]!, '2')
    barrier.resolve(envelope({ preference: { config: baseConfig, updatedAt: '2026-12-31T01:02:04.123456Z' } }))
    await waitFor(() => expect((screen.getByTestId('csv-preset-recover') as HTMLButtonElement).disabled).toBe(false))
    expect((screen.getAllByRole('combobox')[0] as HTMLSelectElement).value).toBe('2')
    expect(screen.queryByTestId('csv-preset-feedback')).toBeNull()
    expect(requests.filter(request => request.path.endsWith('/recover'))).toHaveLength(1)
  })
  it.each(Array.from({ length: 8 }, (_, index) => index))('uses File, selected projection, original parser, preview and exact creation protocol %i', async highest => {
    const { server, requests } = mount()
    const logs = [vi.spyOn(console, 'log'), vi.spyOn(console, 'warn'), vi.spyOn(console, 'error')]
    const fields = ['target', 'title', 'tags', 'customSlug', 'redirectMode', 'expiresAt', 'maxVisits', 'intermediateDelaySeconds'] as const
    const headers = ['Address', 'Name', 'Categories', 'Code', 'Mode', 'Deadline', 'Cap', 'Delay']
    const values = ['https://example.com/protocol99', 'Title99', '["docs99"]', 'code99', 'intermediate', '2030-12-31T12:00:00Z', '12', '3']
    server.config = { schemaVersion: 1, columnCount: 8, columns: Object.fromEntries(fields.map((field, index) => [field, index <= highest ? index : null])) } as CsvMappingConfig
    const cells = values.map((value, index) => index <= highest ? value : 'UNSELECTED_SECRET_99')
    await fireEvent.click(screen.getByTestId('bulk-create-open'))
    await select(headers.join(',') + '\n' + cells.map(value => '"' + value.replaceAll('"', '""') + '"').join(','))
    await prepare('load'); await fireEvent.click(screen.getByTestId('csv-preset-confirm'))
    await fireEvent.click(screen.getByTestId('bulk-create-mapping-apply'))
    expect(screen.queryByTestId('bulk-create-csv-mapping')).toBeNull()
    await fireEvent.click(screen.getByTestId('bulk-create-preview'))
    expect(screen.getByTestId('bulk-create-preview-list').textContent).toContain(values[0])
    expect(requests).toHaveLength(1)
    await fireEvent.click(screen.getByTestId('bulk-create-submit'))
    await waitFor(() => expect(requests).toHaveLength(2))
    const suffixes = ['', '-with-titles', '-with-metadata', '-with-custom-slugs', '-with-redirect-modes', '-with-expirations', '-with-visit-limits', '-with-countdowns']
    const itemKeys = ['targetUrl', 'title', 'tags', 'customSlug', 'redirectMode', 'expiresAt', 'maxVisits', 'intermediateDelaySeconds']
    const item = Object.fromEntries(itemKeys.slice(0, highest + 1).map((key, index) => [key, index === 2 ? ['docs99'] : values[index]]))
    expect(requests[1]).toEqual({ path: '/api/v1/short-link/batch-create' + suffixes[highest], input: highest === 0 ? { requestId: expect.any(String), targetUrls: [values[0]] } : { requestId: expect.any(String), items: [item] } })
    expect(JSON.stringify(requests)).not.toMatch(/UNSELECTED_SECRET_99|NEVER_UPLOAD_FILENAME|Address|Categories/)
    expect(JSON.stringify(logs.flatMap(log => log.mock.calls))).not.toMatch(/UNSELECTED_SECRET_99|NEVER_UPLOAD_FILENAME/)
  })
  it.each(['en', 'zh-CN'])('requires explicit load confirmation and keeps the original draft in %s', async locale => {
    const { requests, view } = mount(locale)
    await fireEvent.click(screen.getByTestId('bulk-create-open'))
    await fireEvent.update(view.container.querySelector('textarea')!, 'https://example.com/manual')
    await select()
    await fireEvent.click(screen.getByTestId('csv-preset-load'))
    await waitFor(() => expect(screen.getByTestId('csv-preset-confirmation')).toBeTruthy())
    expect(requests).toHaveLength(1)
    expect((screen.getAllByRole('combobox')[0] as HTMLSelectElement).value).toBe('')
    await fireEvent.click(screen.getByTestId('csv-preset-cancel'))
    expect(requests).toHaveLength(1)
    await fireEvent.click(screen.getByTestId('csv-preset-load'))
    await waitFor(() => expect(screen.getByTestId('csv-preset-confirmation')).toBeTruthy())
    await fireEvent.click(screen.getByTestId('csv-preset-confirm'))
    expect((screen.getAllByRole('combobox')[0] as HTMLSelectElement).value).toBe('1')
    expect(requests).toHaveLength(2)
    await fireEvent.click(screen.getByTestId('bulk-create-mapping-cancel'))
    expect(view.container.querySelector('textarea')!.value).toBe('https://example.com/manual')
    expect(JSON.stringify(requests)).not.toMatch(/UNSELECTED_SECRET_99|NEVER_UPLOAD_FILENAME|Private|Chosen/)
  })
  it('loads nulls as explicit exclusions, retires matching feedback and creates through the original API', async () => {
    const { requests } = mount()
    await fireEvent.click(screen.getByTestId('bulk-create-open')); await select()
    await fireEvent.click(screen.getByRole('button', { name: 'Match empty choices by header' }))
    await fireEvent.click(screen.getByTestId('csv-preset-load'))
    await waitFor(() => expect(screen.getByTestId('csv-preset-confirmation')).toBeTruthy())
    await fireEvent.click(screen.getByTestId('csv-preset-confirm'))
    expect(screen.queryByText(/Filled 1 choices/)).toBeNull()
    await fireEvent.click(screen.getByRole('button', { name: 'Match empty choices by header' }))
    expect((screen.getByRole('combobox', { name: 'Title column (optional)' }) as HTMLSelectElement).value).toBe('')
    await fireEvent.click(screen.getByTestId('bulk-create-mapping-apply'))
    await fireEvent.click(screen.getByTestId('bulk-create-preview')); await fireEvent.click(screen.getByTestId('bulk-create-submit'))
    await waitFor(() => expect(requests).toHaveLength(2))
    expect(requests[1]).toEqual({ path: '/api/v1/short-link/batch-create', input: { requestId: expect.any(String), targetUrls: ['https://example.com/chosen'] } })
    expect(JSON.stringify(requests)).not.toMatch(/UNSELECTED_SECRET_99|NEVER_UPLOAD_FILENAME|Chosen/)
  })
})
