import { cleanup, render } from '@testing-library/vue'
import { QueryClient, VueQueryPlugin } from '@tanstack/vue-query'
import { computed, defineComponent, h, nextTick, type ComputedRef } from 'vue'
import { afterEach, expect, it, vi } from 'vitest'
import { createDeferred } from '@/test/deferred'
import { getBulkWriteCoordinator } from './csvMappingCoordinator'
import { useCsvMappingPreference } from './useCsvMappingPreference'

const actor = { id: '00000000-0000-0000-0000-000000000099', username: 'owner', nickname: '', group: 'user', permissions: ['short_link:create', 'domain:use_default'] }
const config = { schemaVersion: 1 as const, columnCount: 1, columns: { target: 0, title: null, tags: null, customSlug: null, redirectMode: null, expiresAt: null, maxVisits: null, intermediateDelaySeconds: null } }
const preference = { config, updatedAt: '2026-12-30T12:00:00.123456Z' }
const response = () => new Response(JSON.stringify({ code: 0, message: '', data: { preference } }))
const clients: QueryClient[] = []

function mount(client?: QueryClient) {
  if (!client) {
    client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    clients.push(client)
    client.setQueryData(['auth', 'me'], { user: actor })
  }
  let state!: ReturnType<typeof useCsvMappingPreference>
  let operationStatus!: ComputedRef<string>, recoveryStatus!: ComputedRef<string>
  const view = render(defineComponent({ setup() {
    state = useCsvMappingPreference()
    operationStatus = computed(() => state.operation.value?.status ?? 'idle')
    recoveryStatus = computed(() => state.recovery.value?.status ?? 'idle')
    return () => h('div', [h('output', { 'data-status': 'operation' }, operationStatus.value), h('output', { 'data-status': 'recovery' }, recoveryStatus.value)])
  } }), { global: { plugins: [[VueQueryPlugin, { queryClient: client }]] } })
  return { ...view, state, client, operationStatus, recoveryStatus }
}
async function expectStatus(consumers: ReturnType<typeof mount>[], kind: 'operation' | 'recovery', expected: string) {
  await nextTick()
  for (const consumer of consumers) {
    const cached = (kind === 'operation' ? consumer.operationStatus : consumer.recoveryStatus).value
    const rendered = consumer.container.querySelector(`[data-status="${kind}"]`)?.textContent
    expect({ cached, rendered }).toEqual({ cached: expected, rendered: expected })
  }
}

afterEach(() => { cleanup(); clients.splice(0).forEach(client => client.clear()); vi.unstubAllGlobals() })

it('updates both cached and rendered preset states without replacing the shared unknown operation', async () => {
  const transport = createDeferred<Response>(), fetcher = vi.fn(() => transport.promise)
  vi.stubGlobal('fetch', fetcher)
  const first = mount(), second = mount(first.client), consumers = [first, second]
  const saving = first.state.save(config, null)
  const operation = first.state.operation.value!
  expect(second.state.operation.value).toBe(operation)
  await expectStatus(consumers, 'operation', 'inFlight')
  transport.reject(new Error('lost response'))
  await saving
  expect(first.state.operation.value).toBe(operation)
  expect(second.state.operation.value).toBe(operation)
  expect(operation.status).toBe('unknown')
  await expectStatus(consumers, 'operation', 'unknown')
  await second.state.clear(null)
  expect(fetcher).toHaveBeenCalledTimes(1)
})

it.each(['unknown', 'failed'] as const)('updates recovery after %s and explicit retry while isolating older GET and ticket callbacks', async outcome => {
  const oldRecovery = createDeferred<Response>(), oldRead = createDeferred<Response>(), newRecovery = createDeferred<Response>()
  const fetcher = vi.fn().mockRejectedValueOnce(new Error('lost write')).mockImplementationOnce(() => oldRecovery.promise)
    .mockImplementationOnce(() => oldRead.promise).mockImplementationOnce(() => newRecovery.promise)
  vi.stubGlobal('fetch', fetcher)
  const first = mount(), second = mount(first.client), consumers = [first, second]
  await first.state.save(config, null)
  const operation = first.state.operation.value
  const recovering = first.state.recover(), oldTicket = first.state.recovery.value!
  expect(second.state.recovery.value).toBe(oldTicket)
  await expectStatus(consumers, 'recovery', 'inFlight')
  if (outcome === 'unknown') oldRecovery.reject(new Error('lost recovery'))
  else oldRecovery.resolve(new Response(JSON.stringify({ code: 100001, message: '', data: null })))
  await recovering
  expect(first.state.operation.value).toBe(operation)
  expect(first.state.recovery.value).toBe(oldTicket)
  expect(second.state.recovery.value).toBe(oldTicket)
  await expectStatus(consumers, 'recovery', outcome)
  const reading = first.state.read(), retrying = second.state.recover(), currentTicket = second.state.recovery.value!
  expect(currentTicket).not.toBe(oldTicket)
  expect(first.state.recovery.value).toBe(currentTicket)
  await expectStatus(consumers, 'recovery', 'inFlight')
  const coordinator = getBulkWriteCoordinator(first.client)
  expect(coordinator.finishRecovery(oldTicket, 'success', coordinator.context(oldTicket.context.scope), true)).toBe(false)
  oldRead.resolve(response())
  await reading
  expect(first.client.getQueryData(first.state.queryKey.value)).toBeUndefined()
  expect(first.state.recovery.value).toBe(currentTicket)
  expect(first.state.operation.value).toBe(operation)
  await expectStatus(consumers, 'recovery', 'inFlight')
  newRecovery.resolve(response())
  expect(await retrying).toEqual(preference)
  await expectStatus(consumers, 'recovery', 'idle')
  await expectStatus(consumers, 'operation', 'idle')
  expect(first.client.getQueryData(first.state.queryKey.value)).toEqual(preference)
  expect(fetcher.mock.calls.map(([url]) => url)).toEqual(['/api/v1/user/csv-mapping-preference/update', '/api/v1/user/csv-mapping-preference/recover', '/api/v1/user/csv-mapping-preference', '/api/v1/user/csv-mapping-preference/recover'])
})

it('keeps shared creation identity while both consumers observe unknown, retry and explicit discard', async () => {
  const first = mount(), second = mount(first.client), consumers = [first, second]
  const coordinator = getBulkWriteCoordinator(first.client), context = coordinator.context({ userId: actor.id, epoch: 1 })
  const operation = coordinator.begin('create', context, { requestId: 'frozen-id', targetUrls: ['https://example.com'] })!
  await expectStatus(consumers, 'operation', 'inFlight')
  coordinator.finish(operation, 'unknown', true)
  expect(first.state.operation.value).toBe(operation)
  expect(second.state.operation.value).toBe(operation)
  await expectStatus(consumers, 'operation', 'unknown')
  expect(coordinator.begin('create', context, operation.input, operation)).toBe(operation)
  expect(first.state.operation.value).toBe(operation)
  expect(second.state.operation.value).toBe(operation)
  await expectStatus(consumers, 'operation', 'inFlight')
  coordinator.finish(operation, 'failure', true)
  await expectStatus(consumers, 'operation', 'unknown')
  expect(operation.input).toEqual({ requestId: 'frozen-id', targetUrls: ['https://example.com'] })
  coordinator.discardCreate(operation)
  await expectStatus(consumers, 'operation', 'idle')
})
