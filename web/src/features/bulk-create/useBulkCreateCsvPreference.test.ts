import { cleanup, fireEvent, render, waitFor, within } from '@testing-library/vue'
import { QueryClient, VueQueryPlugin } from '@tanstack/vue-query'
import { createI18n } from 'vue-i18n'
import { defineComponent, h, nextTick } from 'vue'
import { setImmediate } from 'node:timers/promises'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { messages } from '@/app/i18n'
import { componentStubs } from '@/test/component-stubs'
import { createDeferred } from '@/test/deferred'
import { revokeAccountIdentity } from '@/shared/preferences/useAccountPreferences'
import type { CsvMappingConfig } from '@/entities/user/csv-mapping-preference'
import BulkCreateCsvPreference from './BulkCreateCsvPreference.vue'
import { useBulkCreate } from './useBulkCreate'

vi.mock('vue-sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))
const clients: QueryClient[] = []
const actor = { id: '00000000-0000-0000-0000-000000009944', username: 'ui-guards', nickname: '', group: 'user', permissions: ['short_link:create', 'domain:use_default', 'short_link:set_metadata', 'short_link:custom_slug'] }
const config: CsvMappingConfig = { schemaVersion: 1, columnCount: 3, columns: { target: 1, title: null, tags: null, customSlug: null, redirectMode: null, expiresAt: null, maxVisits: null, intermediateDelaySeconds: null } }
const version = '2026-12-31T01:02:03.123456Z'
const response = (data: unknown, code = 0) => new Response(JSON.stringify({ code, message: '', data, meta: {} }))
function mount(client?: QueryClient) {
  if (!client) { client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } }); clients.push(client); client.setQueryData(['auth', 'me'], { user: actor }) }
  let state!: ReturnType<typeof useBulkCreate>
  const view = render(defineComponent({ setup() { state = useBulkCreate(); return () => h(BulkCreateCsvPreference, { state }) } }), { global: { plugins: [createI18n({ legacy: false, locale: 'en', messages }), [VueQueryPlugin, { queryClient: client }]], stubs: componentStubs } })
  return { state, client, view, ui: within(view.container as HTMLElement) }
}
async function stage(state: ReturnType<typeof useBulkCreate>, text = 'Private,Address,title\nSECRET99,https://example.com/guard,Title99') {
  state.begin()
  const file = new File([text], 'local.csv')
  Object.defineProperty(file, 'arrayBuffer', { value: async () => new TextEncoder().encode(text).buffer })
  await state.importFile(file, 'mapped'); await nextTick()
}
async function confirmable(ui: ReturnType<typeof within>, action = 'load') {
  await fireEvent.click(ui.getByTestId('csv-preset-' + action))
  await waitFor(() => expect(ui.queryByTestId('csv-preset-confirmation')).toBeTruthy())
}
afterEach(() => { cleanup(); clients.splice(0).forEach(client => client.clear()); vi.unstubAllGlobals(); vi.restoreAllMocks(); vi.clearAllMocks() })

describe('live file and preference UI authority', () => {
  it('refuses complete control replacement without a current staged file', () => {
    const { state } = mount()
    expect(state.mappingOperationStatus.value).toBeNull()
    expect(state.currentMappingConfig()).toBeNull()
    expect(state.replaceMapping(config, state.getMappingRevision())).toBe(false)
  })
  it.each(['revision', 'closed', 'snapshot', 'pending', 'unknown', 'reading', 'width', 'permission', 'identity'] as const)('refuses synchronous replacement after %s changes', async change => {
    const { state, client } = mount(); await stage(state)
    const approved = state.getMappingRevision()
    let candidate = config
    if (change === 'revision') state.mappingIntent()
    if (change === 'closed') state.opened.value = false
    if (change === 'snapshot') state.snapshot.value = { requestId: crypto.randomUUID(), targetUrls: ['https://example.com/original'] }
    if (change === 'pending') state.pending.value = true
    if (change === 'unknown') state.unknown.value = true
    if (change === 'reading') state.reading.value = true
    if (change === 'width') candidate = { ...config, columnCount: 2 }
    if (change === 'permission') candidate = { ...config, columns: { ...config.columns, title: 2 } }
    if (change === 'permission') client.setQueryData(['auth', 'me'], { user: { ...actor, permissions: ['short_link:create', 'domain:use_default'] } })
    if (change === 'identity') revokeAccountIdentity(client)
    expect(state.replaceMapping(candidate, change === 'permission' || change === 'identity' ? state.getMappingRevision() : approved)).toBe(false)
    expect(state.mappingTarget.value).toBeNull()
    expect(state.draft.value).toBe('')
  })
  it('rejects structure permissions again at the save action even with programmatic controls', async () => {
    const { state, client, ui } = mount(); await stage(state)
    client.setQueryData(['auth', 'me'], { user: { ...actor, permissions: ['short_link:create', 'domain:use_default'] } })
    state.mappingTarget.value = 1; state.mappingTitle.value = 2
    const fetcher = vi.fn(); vi.stubGlobal('fetch', fetcher)
    await fireEvent.click(ui.getByTestId('csv-preset-save'))
    expect(ui.getByTestId('csv-preset-feedback').textContent).toContain('permissions')
    expect(fetcher).not.toHaveBeenCalled()
  })
  it.each(['load', 'save', 'clear'])('rejects duplicate %s reads while the first request is pending', async action => {
    const { state, ui } = mount(), reading = createDeferred<Response>(), fetcher = vi.fn(() => reading.promise)
    vi.stubGlobal('fetch', fetcher); await stage(state); state.mappingTarget.value = 1
    await fireEvent.click(ui.getByTestId('csv-preset-' + action))
    await fireEvent.click(ui.getByTestId('csv-preset-' + action))
    expect(fetcher).toHaveBeenCalledTimes(1)
    reading.resolve(response({ preference: { config, updatedAt: version } }))
    await confirmableWait(ui)
  })
  it('does not infer an empty preset from a stale cached snapshot when the current read is still in flight', async () => {
    const first = mount(), second = mount(first.client), reading = createDeferred<Response>()
    first.client.setQueryData(first.state.mappingPreference.queryKey.value, { config: null, updatedAt: null })
    const fetcher = vi.fn(() => reading.promise); vi.stubGlobal('fetch', fetcher); await stage(first.state); await stage(second.state)
    const firstRead = first.state.mappingPreference.read()
    await waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1))
    second.state.mappingTarget.value = 1
    await fireEvent.click(second.ui.getByTestId('csv-preset-load'))
    await waitFor(() => expect(second.ui.getByTestId('csv-preset-feedback').textContent).toContain('could not be read'))
    expect(second.ui.getByTestId('csv-preset-feedback').textContent).not.toContain('no saved mapping')
    reading.resolve(response({ preference: { config: null, updatedAt: null } }))
    await firstRead; await nextTick()
  })
  it('retires a previous empty load error before a concurrent current read is refused', async () => {
    const first = mount(), second = mount(first.client), reading = createDeferred<Response>()
    vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(response({ preference: { config: null, updatedAt: null } })).mockImplementationOnce(() => reading.promise))
    await stage(first.state); await stage(second.state)
    await fireEvent.click(first.ui.getByTestId('csv-preset-load'))
    await waitFor(() => expect(first.state.mappingPreference.error.value).toBe('empty'))
    const concurrentRead = second.state.mappingPreference.read()
    await fireEvent.click(first.ui.getByTestId('csv-preset-load'))
    await waitFor(() => expect(first.ui.getByTestId('csv-preset-feedback').textContent).toBe(messages.en.csvMappingPreference.read))
    expect(first.state.mappingPreference.error.value).toBe('read')
    reading.resolve(response({ preference: { config, updatedAt: version } })); await concurrentRead
  })
  it.each(['empty', 'columnMismatch', 'forbidden'] as const)('reports %s only from the successful current load snapshot', async expected => {
    const { state, client, ui } = mount(); await stage(state)
    if (expected === 'forbidden') client.setQueryData(['auth', 'me'], { user: { ...actor, permissions: ['short_link:create', 'domain:use_default'] } })
    const currentConfig = expected === 'empty' ? null : expected === 'columnMismatch' ? { ...config, columnCount: 2 } : { ...config, columns: { ...config.columns, title: 2 } }
    vi.stubGlobal('fetch', vi.fn(async () => response({ preference: { config: currentConfig, updatedAt: currentConfig ? version : null } })))
    await fireEvent.click(ui.getByTestId('csv-preset-load'))
    await waitFor(() => expect(state.mappingPreference.error.value).toBe(expected))
    expect(ui.getByTestId('csv-preset-feedback').textContent).toBe(messages.en.csvMappingPreference[expected])
    expect(ui.queryByTestId('csv-preset-confirmation')).toBeNull()
  })
  it('uses the defensive read message when a current load returns null without an error state', async () => {
    const { state, ui } = mount(); await stage(state)
    vi.spyOn(state.mappingPreference, 'load').mockResolvedValue(null)
    await fireEvent.click(ui.getByTestId('csv-preset-load'))
    await waitFor(() => expect(ui.getByTestId('csv-preset-feedback').textContent).toBe(messages.en.csvMappingPreference.read))
    expect(state.mappingPreference.error.value).toBeNull()
    expect(ui.queryByTestId('csv-preset-confirmation')).toBeNull()
  })
  it.each(['save', 'clear'])('reports %s read failure with the original exact draft', async action => {
    const { state, ui } = mount(); vi.stubGlobal('fetch', vi.fn(async () => { throw new Error('PRIVATE_FAILURE') })); await stage(state)
    state.mappingTarget.value = 1; state.draft.value = 'https://example.com/original'
    // Editing a manual draft clears staging, so stage the next file while preserving it.
    const text = 'Private,Address,title\nSECRET99,https://example.com/guard,Title99', file = new File([text], 'local.csv')
    Object.defineProperty(file, 'arrayBuffer', { value: async () => new TextEncoder().encode(text).buffer }); await state.importFile(file, 'mapped'); state.mappingTarget.value = 1; await nextTick()
    await fireEvent.click(ui.getByTestId('csv-preset-' + action))
    await waitFor(() => expect(ui.getByTestId('csv-preset-feedback').textContent).toContain('could not be read'))
    expect(state.draft.value).toBe('https://example.com/original')
    expect(ui.queryByTestId('csv-preset-confirmation')).toBeNull()
  })
  it('fails a concurrent same-account read safely when another instance owns the active GET', async () => {
    const first = mount(), second = mount(first.client), deferred = createDeferred<Response>()
    vi.stubGlobal('fetch', vi.fn(() => deferred.promise)); await stage(first.state); await stage(second.state)
    const reading = first.state.mappingPreference.read()
    await fireEvent.click(second.ui.getByTestId('csv-preset-clear'))
    await waitFor(() => expect(second.ui.getByTestId('csv-preset-feedback').textContent).toContain('could not be read'))
    deferred.resolve(response({ preference: { config, updatedAt: version } })); await reading
  })
  it.each(['same-value', 'mapping-aba', 'file', 'authority-aba', 'identity', 'unmount'] as const)('isolates a delayed read after %s', async change => {
    const { state, ui, client, view } = mount(), deferred = createDeferred<Response>()
    vi.stubGlobal('fetch', vi.fn(() => deferred.promise)); await stage(state)
    await fireEvent.click(ui.getByTestId('csv-preset-load'))
    if (change === 'same-value') state.mappingIntent()
    if (change === 'mapping-aba') { state.mappingTarget.value = 1; state.mappingTarget.value = null }
    if (change === 'file') await stage(state)
    if (change === 'authority-aba') { client.setQueryData(['auth', 'me'], { user: { ...actor, supplementalGroups: ['temp'] } }); client.setQueryData(['auth', 'me'], { user: actor }) }
    if (change === 'identity') revokeAccountIdentity(client)
    if (change === 'unmount') view.unmount()
    deferred.resolve(response({ preference: { config, updatedAt: version } })); await deferred.promise; await setImmediate(); await nextTick()
    expect(ui.queryByTestId('csv-preset-confirmation')).toBeNull()
    expect(ui.queryByTestId('csv-preset-feedback')).toBeNull()
    expect(state.mappingTarget.value).toBeNull()
  })
  it('checks live revision again after confirmLoad and before assignments', async () => {
    const { state, ui } = mount(); vi.stubGlobal('fetch', vi.fn(async () => response({ preference: { config, updatedAt: version } }))); await stage(state); await confirmable(ui)
    vi.spyOn(state.mappingPreference, 'confirmLoad').mockImplementation(() => { state.mappingIntent(); return config })
    await fireEvent.click(ui.getByTestId('csv-preset-confirm'))
    expect(state.mappingTarget.value).toBeNull(); expect(ui.queryByTestId('csv-preset-feedback')).toBeNull()
  })
  it('does not apply when the approval has already been consumed', async () => {
    const { state, ui } = mount(); vi.stubGlobal('fetch', vi.fn(async () => response({ preference: { config, updatedAt: version } }))); await stage(state); await confirmable(ui)
    state.mappingPreference.retire(); await fireEvent.click(ui.getByTestId('csv-preset-confirm'))
    expect(state.mappingTarget.value).toBeNull()
  })
  it('rechecks current file state after consuming an otherwise valid approval', async () => {
    const { state, ui } = mount(); vi.stubGlobal('fetch', vi.fn(async () => response({ preference: { config, updatedAt: version } }))); await stage(state); await confirmable(ui)
    state.reading.value = true; await fireEvent.click(ui.getByTestId('csv-preset-confirm'))
    expect(state.mappingTarget.value).toBeNull()
  })
  it.each([
    ['save', 'success'], ['save', 'failure'], ['clear', 'success'], ['clear', 'failure'],
  ] as const)('isolates a late %s %s completion after replacing the local file', async (action, outcome) => {
    const { state, ui } = mount(), deferred = createDeferred<Response>()
    vi.stubGlobal('fetch', vi.fn(async (url) => String(url).endsWith('/update') ? deferred.promise : response({ preference: { config, updatedAt: version } })))
    await stage(state); state.mappingTarget.value = 1; await confirmable(ui, action)
    await fireEvent.click(ui.getByTestId('csv-preset-confirm')); await stage(state)
    if (outcome === 'success') deferred.resolve(response({ preference: { config, updatedAt: version } }))
    else deferred.reject(new Error('LOST_SECRET'))
    await deferred.promise.catch(() => undefined); await setImmediate(); await nextTick()
    expect(ui.queryByTestId('csv-preset-feedback')).toBeNull()
    expect(state.mappingTarget.value).toBeNull()
    expect(state.mappingPreference.operation.value?.status).toBe('unknown')
  })
  it('keeps a pending creation visible and rejects preset writes across two instances', async () => {
    const first = mount(), second = mount(first.client), deferred = createDeferred<Response>(), fetcher = vi.fn(() => deferred.promise)
    vi.stubGlobal('fetch', fetcher)
    first.state.begin(); first.state.draft.value = 'https://example.com/create'; first.state.preview(); const creating = first.state.submit()
    await stage(second.state); await waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1))
    expect(second.ui.getByTestId('csv-preset-blocked').textContent).toContain('creation request')
    await fireEvent.click(second.ui.getByTestId('csv-preset-clear'))
    expect(fetcher).toHaveBeenCalledTimes(1)
    deferred.reject(new Error('lost')); await creating
  })
  it('uses the reviewed version and refuses a write if another instance started a preset operation', async () => {
    const first = mount(), second = mount(first.client), deferred = createDeferred<Response>()
    vi.stubGlobal('fetch', vi.fn(async url => String(url).endsWith('/update') ? deferred.promise : response({ preference: { config, updatedAt: version } })))
    await stage(first.state); await stage(second.state); second.state.mappingTarget.value = 1; await confirmable(second.ui, 'save')
    const saving = first.state.mappingPreference.save(config, version)
    await fireEvent.click(second.ui.getByTestId('csv-preset-confirm'))
    expect(second.ui.getByTestId('csv-preset-confirmation')).toBeTruthy()
    deferred.resolve(response({ preference: { config, updatedAt: version } })); await saving
  })
  it('reports a save blocked synchronously at the action boundary without another POST', async () => {
    const { state, ui } = mount(), fetcher = vi.fn(async () => response({ preference: { config, updatedAt: version } }))
    vi.stubGlobal('fetch', fetcher); await stage(state); state.mappingTarget.value = 1; await confirmable(ui, 'save')
    vi.spyOn(state.mappingPreference, 'save').mockResolvedValue(null)
    await fireEvent.click(ui.getByTestId('csv-preset-confirm'))
    await waitFor(() => expect(ui.getByTestId('csv-preset-feedback').textContent).toContain('currently unavailable'))
    expect(fetcher).toHaveBeenCalledTimes(1)
  })
  it('reports a clear failure while keeping all controls', async () => {
    const { state, ui } = mount()
    vi.stubGlobal('fetch', vi.fn(async url => String(url).endsWith('/update') ? response(null, 300104) : response({ preference: { config, updatedAt: version } })))
    await stage(state); state.mappingTarget.value = 1; await confirmable(ui, 'clear')
    await fireEvent.click(ui.getByTestId('csv-preset-confirm'))
    await waitFor(() => expect(ui.getByTestId('csv-preset-feedback').textContent).toContain('Another operation'))
    expect(state.mappingTarget.value).toBe(1)
  })
  it('does not let a queued old confirmation act on a newer confirmation', async () => {
    const { state, ui } = mount(); vi.stubGlobal('fetch', vi.fn(async () => response({ preference: { config, updatedAt: version } })))
    await stage(state); await confirmable(ui)
    const old = ui.getByTestId('csv-preset-confirm')
    state.mappingIntent(); await nextTick()
    await confirmable(ui)
    await fireEvent.click(old)
    expect(state.mappingTarget.value).toBeNull()
    expect(ui.getByTestId('csv-preset-confirmation')).toBeTruthy()
    await fireEvent.click(ui.getByTestId('csv-preset-confirm'))
    expect(state.mappingTarget.value).toBe(1)
  })
  it('sanitizes bounded header labels and distinguishes empty and duplicate names by column number', async () => {
    const { state, ui } = mount()
    const all: CsvMappingConfig = { ...config, columns: { ...config.columns, target: 0, title: 1, tags: 2 } }
    vi.stubGlobal('fetch', vi.fn(async () => response({ preference: { config: all, updatedAt: version } })))
    await stage(state, ',same,same\nhttps://example.com/,Title,"[]"'); await confirmable(ui)
    expect(ui.getByTestId('csv-preset-confirmation').textContent).toContain('Column 1')
    expect(ui.getByTestId('csv-preset-confirmation').textContent).toContain('Column 2')
    expect(ui.getByTestId('csv-preset-confirmation').textContent).toContain('Column 3')
    await fireEvent.click(ui.getByTestId('csv-preset-cancel'))
    const header = 'x'.repeat(61) + '\u0001'
    await stage(state, '"' + header + '",Name,Tags\nhttps://example.com/,Title,"[]"'); await confirmable(ui)
    expect(ui.getByTestId('csv-preset-confirmation').textContent).toContain('x'.repeat(60) + '…')
    expect(ui.getByTestId('csv-preset-confirmation').textContent).not.toContain(header)
  })
  it('keeps a closed component from focusing feedback during a late event', async () => {
    const { state, ui } = mount(); await stage(state)
    state.opened.value = false
    await fireEvent.click(ui.getByTestId('csv-preset-save'))
    expect(ui.getByTestId('csv-preset-feedback')).toBeTruthy()
    expect(document.activeElement).not.toBe(ui.getByTestId('csv-preset-feedback'))
  })
  it('allows recovery guard checks without duplicating an active barrier or old write', async () => {
    const { state, ui } = mount(), deferred = createDeferred<Response>(), fetcher = vi.fn(async url => {
      if (String(url).endsWith('/update')) throw new Error('lost')
      if (String(url).endsWith('/recover')) return deferred.promise
      return response({ preference: { config, updatedAt: version } })
    })
    vi.stubGlobal('fetch', fetcher); await stage(state)
    await state.mappingPreference.save(config, version); await nextTick()
    await fireEvent.click(ui.getByTestId('csv-preset-recover'))
    await fireEvent.click(ui.getByTestId('csv-preset-recover'))
    await fireEvent.click(ui.getByTestId('csv-preset-load'))
    expect(fetcher).toHaveBeenCalledTimes(2)
    deferred.resolve(response({ preference: { config, updatedAt: version } })); await deferred.promise; await setImmediate(); await nextTick()
    expect(ui.queryByTestId('csv-preset-recover')).toBeNull()
  })
  it('reports recovery still unknown when a barrier cannot start at the boundary', async () => {
    const { state, ui } = mount(); vi.stubGlobal('fetch', vi.fn(async () => { throw new Error('lost') })); await stage(state)
    await state.mappingPreference.save(config, version); await nextTick()
    vi.spyOn(state.mappingPreference, 'recover').mockImplementation(async () => { state.mappingPreference.error.value = null; return null })
    await fireEvent.click(ui.getByTestId('csv-preset-recover'))
    await waitFor(() => expect(ui.getByTestId('csv-preset-feedback').textContent).toContain('unknown'))
    expect(state.mappingPreference.operation.value?.status).toBe('unknown')
  })
})

async function confirmableWait(ui: ReturnType<typeof within>) { await waitFor(() => expect(ui.queryByTestId('csv-preset-confirmation')).toBeTruthy()) }
