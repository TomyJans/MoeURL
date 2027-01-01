import { cleanup, render, waitFor } from '@testing-library/vue'
import { QueryClient, VueQueryPlugin } from '@tanstack/vue-query'
import { defineComponent } from 'vue'
import { afterEach, expect, it, vi } from 'vitest'
import { createDeferred } from '@/test/deferred'
import { useCsvMappingPreference } from '@/shared/preferences/useCsvMappingPreference'
import { getBulkWriteCoordinator } from '@/shared/preferences/csvMappingCoordinator'
import { useBulkCreate } from './useBulkCreate'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('vue-sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))
const actor = { id: '00000000-0000-0000-0000-000000000099', username: 'owner', nickname: '', group: 'user', permissions: ['short_link:create', 'domain:use_default'] }
const config = { schemaVersion: 1 as const, columnCount: 1, columns: { target: 0, title: null, tags: null, customSlug: null, redirectMode: null, expiresAt: null, maxVisits: null, intermediateDelaySeconds: null } }
const response = (data: unknown, code = 0) => new Response(JSON.stringify({ code, message: '', data }))
const clients: QueryClient[] = []
function mount(client?: QueryClient) {
  if (!client) { client = new QueryClient({ defaultOptions: { queries: { retry: false } } }); clients.push(client); client.setQueryData(['auth', 'me'], { user: actor }) }
  let bulk!: ReturnType<typeof useBulkCreate>, preset!: ReturnType<typeof useCsvMappingPreference>
  const view = render(defineComponent({ setup() { bulk = useBulkCreate(); preset = useCsvMappingPreference(); return () => null } }), { global: { plugins: [[VueQueryPlugin, { queryClient: client }]] } })
  return { ...view, bulk, preset, client }
}
function preview(bulk: ReturnType<typeof useBulkCreate>) { bulk.begin(); bulk.draft.value = 'https://example.com/coordination'; bulk.preview(); return bulk.snapshot.value! }
afterEach(() => { cleanup(); clients.splice(0).forEach(client => client.clear()); vi.unstubAllGlobals(); vi.clearAllMocks() })

it.each(['inFlight', 'unknown'] as const)('blocks a second instance create during preset %s, including its queued phase', async phase => {
  const transport = createDeferred<Response>(), fetcher = vi.fn(() => transport.promise)
  vi.stubGlobal('fetch', fetcher)
  const first = mount(), second = mount(first.client)
  const saving = first.preset.save(config, null)
  if (phase === 'unknown') { transport.reject(new Error('lost')); await saving }
  preview(second.bulk); await second.bulk.submit()
  expect(fetcher.mock.calls).toHaveLength(1)
  expect(second.preset.operation.value?.kind).toBe('preset')
  if (phase === 'inFlight') { transport.resolve(response({ preference: { config, updatedAt: '2026-12-30T12:00:00Z' } })); await saving }
})
it.each(['inFlight', 'unknown'] as const)('keeps create %s blocking presets after unmount and a same-account new instance', async phase => {
  const transport = createDeferred<Response>(), fetcher = vi.fn(() => transport.promise)
  vi.stubGlobal('fetch', fetcher)
  const first = mount(), second = mount(first.client)
  const captured = preview(first.bulk), creating = first.bulk.submit()
  if (phase === 'unknown') { transport.reject(new Error('lost')); await creating }
  else await waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1))
  const operation = first.preset.operation.value
  first.unmount()
  const third = mount(first.client)
  await second.preset.save(config, null); await third.preset.clear(null)
  expect(fetcher).toHaveBeenCalledTimes(1)
  expect(third.preset.operation.value).toBe(operation)
  expect(operation?.input).toEqual({ input: captured, mode: 'targets' })
  if (phase === 'inFlight') { transport.reject(new Error('lost')); await creating }
})
it('preserves the creation UUID and payload through unknown retries and requires explicit discard after a later refusal', async () => {
  const fetcher = vi.fn().mockRejectedValueOnce(new Error('lost')).mockResolvedValueOnce(response(null, 200120))
  vi.stubGlobal('fetch', fetcher)
  const first = mount()
  const captured = preview(first.bulk)
  await first.bulk.submit()
  await first.bulk.submit()
  expect(fetcher.mock.calls.map(([, init]) => JSON.parse(init.body))).toEqual([captured, captured])
  expect(first.preset.operation.value?.status).toBe('unknown')
  await first.preset.clear(null)
  expect(fetcher).toHaveBeenCalledTimes(2)
  first.bulk.close(); first.bulk.discard()
  expect(first.preset.operation.value).toBeNull()
})
it('retires a definite failed creation locally while another instance still owns an in-flight creation', async () => {
  const firstRequest = createDeferred<Response>(), fetcher = vi.fn()
    .mockImplementationOnce(() => firstRequest.promise)
    .mockResolvedValueOnce(response(null, 200120))
    .mockImplementationOnce(async (_url: string, init: RequestInit) => {
      const input = JSON.parse(String(init.body))
      return response({ requestId: input.requestId, createdCount: input.targetUrls.length })
    })
  vi.stubGlobal('fetch', fetcher)
  const first = mount(), second = mount(first.client)
  preview(first.bulk); const firstCreating = first.bulk.submit()
  await waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1))
  preview(second.bulk); await second.bulk.submit()
  expect(second.bulk.errorKey.value).toBe('bulkCreate.conflict')
  expect(second.preset.operation.value?.id).not.toBeUndefined()
  second.bulk.edit(); second.bulk.draft.value = 'https://example.com/retry-after-definite-failure'
  second.bulk.preview(); await second.bulk.submit()
  expect(fetcher).toHaveBeenCalledTimes(3)
  firstRequest.reject(new Error('retired first request'))
  await firstCreating
})
it('restores a detached unknown creation for the original explicit retry or discard protocol', async () => {
  vi.stubGlobal('fetch', vi.fn(async () => { throw new Error('lost') }))
  const first = mount(), captured = preview(first.bulk)
  await first.bulk.submit(); first.unmount()
  const second = mount(first.client)
  second.bulk.begin()
  expect(second.bulk.unknown.value).toBe(true)
  expect(second.bulk.snapshot.value).toEqual(captured)
  second.bulk.close(); second.bulk.discard()
  expect(getBulkWriteCoordinator(first.client).entry(actor.id).value).toBeNull()
})
it.each(['account', 'permissions', 'relogin'] as const)('restores the same instance unknown creation after %s for explicit retry', async transition => {
  const fetcher = vi.fn(async (_url: string, init: RequestInit) => { const input = JSON.parse(String(init.body)); return response({ requestId: input.requestId, createdCount: input.targetUrls.length }) }).mockRejectedValueOnce(new Error('lost'))
  vi.stubGlobal('fetch', fetcher)
  const first = mount(), captured = preview(first.bulk)
  await first.bulk.submit()
  const original = first.preset.operation.value
  if (transition === 'account') first.client.setQueryData(['auth', 'me'], { user: { ...actor, id: '00000000-0000-0000-0000-000000000100' } })
  if (transition === 'permissions') first.client.setQueryData(['auth', 'me'], { user: { ...actor, permissions: [] } })
  if (transition === 'relogin') {
    first.client.setQueryData(['auth', 'me'], { user: { ...actor, id: '', username: 'guest', group: 'guest', permissions: [] } })
  }
  first.client.setQueryData(['auth', 'me'], { user: actor })
  first.bulk.begin()
  expect(first.bulk.unknown.value).toBe(true)
  expect(first.bulk.snapshot.value).toEqual(captured)
  expect(first.preset.operation.value).toBe(original)
  await first.bulk.submit()
  expect(fetcher.mock.calls.map(([, init]) => JSON.parse(String(init.body)))).toEqual([captured, captured])
  expect(first.preset.operation.value).toBeNull()
})
it.each(['account', 'permissions', 'relogin'] as const)('allows same-instance explicit discard after an unknown creation and %s restoration', async transition => {
  const fetcher = vi.fn().mockRejectedValueOnce(new Error('lost')).mockResolvedValue(response({ preference: { config: null, updatedAt: '2026-12-30T12:00:00Z' } }))
  vi.stubGlobal('fetch', fetcher)
  const first = mount(), captured = preview(first.bulk)
  await first.bulk.submit()
  if (transition === 'account') first.client.setQueryData(['auth', 'me'], { user: { ...actor, id: '00000000-0000-0000-0000-000000000100' } })
  if (transition === 'permissions') first.client.setQueryData(['auth', 'me'], { user: { ...actor, permissions: [] } })
  if (transition === 'relogin') first.client.setQueryData(['auth', 'me'], { user: { ...actor, id: '', username: 'guest', group: 'guest', permissions: [] } })
  first.client.setQueryData(['auth', 'me'], { user: actor })
  first.bulk.begin()
  expect(first.bulk.snapshot.value).toEqual(captured)
  first.bulk.close()
  expect(first.bulk.closing.value).toBe(true)
  first.bulk.discard()
  expect(first.preset.operation.value).toBeNull()
  await first.preset.clear(null)
  expect(fetcher.mock.calls.map(([url]) => url)).toEqual(['/api/v1/short-link/batch-create', '/api/v1/user/csv-mapping-preference/update'])
})
