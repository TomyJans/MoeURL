import { cleanup, render, waitFor } from '@testing-library/vue'
import { QueryClient, VueQueryPlugin } from '@tanstack/vue-query'
import { defineComponent } from 'vue'
import { setImmediate } from 'node:timers/promises'
import { afterEach, expect, it, vi } from 'vitest'
import { createDeferred } from '@/test/deferred'
import { revokeAccountIdentity } from './useAccountPreferences'
import { useCsvMappingPreference } from './useCsvMappingPreference'

const actor = { id: '00000000-0000-0000-0000-000000000099', username: 'owner', nickname: '', group: 'user', supplementalGroups: ['g1'], permissions: ['short_link:create', 'domain:use_default', 'short_link:set_metadata', 'short_link:custom_slug'] }
const config = { schemaVersion: 1 as const, columnCount: 2, columns: { target: 0, title: 1, tags: null, customSlug: null, redirectMode: null, expiresAt: null, maxVisits: null, intermediateDelaySeconds: null } }
const preference = { config, updatedAt: '2026-12-30T12:00:00.123456Z' }
const clients: QueryClient[] = []
const response = (data: unknown, code = 0) => new Response(JSON.stringify({ code, message: '', data }))
function mount(client?: QueryClient) {
  if (!client) { client = new QueryClient({ defaultOptions: { queries: { retry: false } } }); clients.push(client); client.setQueryData(['auth', 'me'], { user: actor }) }
  let state!: ReturnType<typeof useCsvMappingPreference>
  const view = render(defineComponent({ setup() { state = useCsvMappingPreference(); return () => null } }), { global: { plugins: [[VueQueryPlugin, { queryClient: client }]] } })
  return { ...view, state, client }
}
afterEach(() => { cleanup(); clients.splice(0).forEach(client => client.clear()); vi.unstubAllGlobals() })

it('keeps queries explicit, caches only the owner snapshot, and never applies a mapping', async () => {
  const fetcher = vi.fn(async () => response({ preference })); vi.stubGlobal('fetch', fetcher)
  const { state, client } = mount()
  expect(fetcher).not.toHaveBeenCalled()
  expect(await state.read()).toEqual(preference)
  expect(client.getQueryData(state.queryKey.value)).toEqual(preference)
  expect(state.proposal.value).toBeNull()
  expect(state.queryKey.value.slice(0, 3)).toEqual(['user', 'csv-mapping-preference', actor.id])
})
it('publishes a successful same-identity auth refresh after the requesting component unmounts', async () => {
  const refreshing = createDeferred<Response>(), entered = createDeferred<void>()
  vi.stubGlobal('fetch', vi.fn(async (url: string) => {
    if (url.endsWith('/auth/me')) { entered.resolve(); return refreshing.promise }
    return response(null, 120001)
  }))
  const { state, client, unmount } = mount(), loginRedirect = vi.fn()
  const unsubscribe = client.getQueryCache().subscribe(event => { if (event.query.queryKey[0] === 'auth' && event.query.state.status === 'error') loginRedirect('/login') })
  await state.read(); await entered.promise; unmount()
  refreshing.resolve(response({ user: { ...actor, nickname: 'refreshed after unmount' } }))
  await waitFor(() => expect(client.getQueryData<{ user: typeof actor }>(['auth', 'me'])?.user.nickname).toBe('refreshed after unmount'))
  expect(client.getQueryState(['auth', 'me'])?.status).toBe('success')
  expect(loginRedirect).not.toHaveBeenCalled(); unsubscribe()
})
it('keeps a failed local auth refresh out of the shared auth query state', async () => {
  const refreshing = createDeferred<Response>(), entered = createDeferred<void>()
  vi.stubGlobal('fetch', vi.fn(async (url: string) => {
    if (url.endsWith('/auth/me')) { entered.resolve(); return refreshing.promise }
    return response(null, 120001)
  }))
  const { state, client } = mount()
  await state.read(); await entered.promise
  refreshing.reject(new Error('auth refresh offline')); await setImmediate()
  expect(client.getQueryState(['auth', 'me'])?.status).toBe('success')
  expect(client.getQueryData(['auth', 'me'])).toEqual({ user: actor })
})
it.each([false, true])('does not overwrite a newer same-account nickname after unmount=%s', async disposed => {
  const refreshing = createDeferred<Response>(), entered = createDeferred<void>()
  vi.stubGlobal('fetch', vi.fn(async (url: string) => {
    if (url.endsWith('/auth/me')) { entered.resolve(); return refreshing.promise }
    return response(null, 120001)
  }))
  const { state, client, unmount } = mount()
  await state.read(); await entered.promise
  if (disposed) unmount()
  client.setQueryData(['auth', 'me'], { user: { ...actor, nickname: 'newer nickname' } })
  refreshing.resolve(response({ user: { ...actor, nickname: 'stale nickname' } })); await setImmediate()
  expect(client.getQueryData<{ user: typeof actor }>(['auth', 'me'])?.user.nickname).toBe('newer nickname')
  expect(client.getQueryState(['auth', 'me'])?.status).toBe('success')
})
it.each(['inFlight', 'unknown'] as const)('preserves %s across local retirement, disposal and reconstruction with no extra writes', async phase => {
  const deferred = createDeferred<Response>()
  const fetcher = vi.fn(() => deferred.promise); vi.stubGlobal('fetch', fetcher)
  const first = mount(), second = mount(first.client)
  const saving = first.state.save(config, null)
  await waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1))
  if (phase === 'unknown') { deferred.reject(new Error('lost')); await saving }
  const operation = first.state.operation.value!
  first.state.retire(); first.unmount()
  const third = mount(first.client)
  await second.state.save(config, null); await third.state.clear(null)
  expect(third.state.operation.value).toBe(operation)
  expect(operation.input).toEqual({ config, expectedUpdatedAt: null })
  expect(fetcher).toHaveBeenCalledTimes(1)
  if (phase === 'inFlight') { deferred.reject(new Error('lost')); await saving }
  expect(third.state.operation.value?.status).toBe('unknown')
})
it('requires a post-transport barrier and preserves unknown history without retrying the write', async () => {
  const write = createDeferred<Response>(), early = createDeferred<Response>()
  const fetcher = vi.fn().mockImplementationOnce(() => write.promise).mockImplementationOnce(() => early.promise).mockResolvedValue(response({ preference }))
  vi.stubGlobal('fetch', fetcher)
  const { state } = mount()
  const saving = state.save(config, null), reading = state.read()
  write.reject(new Error('lost')); await saving
  early.resolve(response({ preference })); await reading
  expect(state.operation.value?.status).toBe('unknown')
  await state.recover()
  expect(state.operation.value).toBeNull()
  expect(state.history()).toEqual([expect.objectContaining({ outcome: 'unknown', superseded: true })])
  expect(fetcher.mock.calls.filter(([url]) => url.endsWith('/update'))).toHaveLength(1)
})
it('keeps the original account blocked across account switching and same-account relogin', async () => {
  const fetcher = vi.fn().mockRejectedValueOnce(new Error('lost')).mockImplementation(async () => response({ preference }))
  vi.stubGlobal('fetch', fetcher)
  const { state, client } = mount()
  await state.save(config, null)
  const original = state.operation.value
  client.setQueryData(['auth', 'me'], { user: { ...actor, id: 'B' } })
  expect(state.operation.value).toBeNull()
  await state.read()
  client.setQueryData(['auth', 'me'], { user: actor })
  expect(state.operation.value).toBe(original)
  revokeAccountIdentity(client); client.setQueryData(['auth', 'me'], { user: actor })
  expect(state.operation.value).toBe(original)
  await state.recover()
  expect(state.operation.value).toBeNull()
})
it('retires load approval on every local intent including ABA while preserving caller mapping', async () => {
  vi.stubGlobal('fetch', vi.fn(async () => response({ preference })))
  const { state } = mount()
  await state.load(2)
  expect(state.proposal.value?.config).toEqual(config)
  state.retire(); state.retire()
  expect(state.confirmLoad()).toBeNull()
  await state.load(2)
  expect(state.confirmLoad()).toEqual(config)
  expect(state.confirmLoad()).toBeNull()
  await state.load(1)
  expect(state.proposal.value).toBeNull()
})
it('does not let permission ABA or a late former-identity read approve or repopulate stale cache', async () => {
  const delayed = createDeferred<Response>()
  vi.stubGlobal('fetch', vi.fn(() => delayed.promise))
  const { state, client } = mount()
  const key = state.queryKey.value, reading = state.load(2)
  client.setQueryData(['auth', 'me'], { user: { ...actor, permissions: [] } })
  client.setQueryData(['auth', 'me'], { user: actor })
  delayed.resolve(response({ preference })); await reading
  expect(state.proposal.value).toBeNull()
  client.setQueryData(['auth', 'me'], { user: { ...actor, id: 'B' } })
  expect(client.getQueryData(key)).toBeUndefined()
})
it('rejects a read begun before an intervening write instead of replacing its newer cache', async () => {
  const delayed = createDeferred<Response>()
  const fetcher = vi.fn().mockImplementationOnce(() => delayed.promise).mockImplementation(async () => response({ preference }))
  vi.stubGlobal('fetch', fetcher)
  const { state, client } = mount()
  const reading = state.read()
  await state.save(config, null)
  delayed.resolve(response({ preference: { config: null, updatedAt: null } }))
  expect(await reading).toBeNull()
  expect(client.getQueryData(state.queryKey.value)).toEqual(preference)
  expect(state.error.value).toBeNull()
})
it.each(['save', 'clear', 'recover'] as const)('retires a loaded proposal when another same-account instance performs %s', async action => {
  const fetcher = vi.fn(async () => response({ preference }))
  vi.stubGlobal('fetch', fetcher)
  const first = mount(), second = mount(first.client)
  if (action === 'recover') { fetcher.mockRejectedValueOnce(new Error('lost')); await second.state.save(config, null) }
  await first.state.load(2)
  expect(first.state.proposal.value?.config).toEqual(config)
  if (action === 'save') await second.state.save(config, preference.updatedAt)
  if (action === 'clear') await second.state.clear(preference.updatedAt)
  if (action === 'recover') await second.state.recover()
  expect(first.state.confirmLoad()).toBeNull()
})
it('keeps GET read-only after unknown and requires a newly successful recovery POST barrier', async () => {
  const fetcher = vi.fn().mockRejectedValueOnce(new Error('lost')).mockImplementation(async () => response({ preference }))
  vi.stubGlobal('fetch', fetcher)
  const { state } = mount()
  await state.save(config, null)
  const original = state.operation.value
  await state.read()
  expect(state.operation.value).toBe(original)
  await state.recover()
  expect(state.operation.value).toBeNull()
  expect(fetcher.mock.calls.map(([url]) => url)).toEqual(['/api/v1/user/csv-mapping-preference/update', '/api/v1/user/csv-mapping-preference', '/api/v1/user/csv-mapping-preference/recover'])
})
it('retains the original block after a recovery barrier itself becomes unknown and retries only explicitly', async () => {
  const fetcher = vi.fn().mockRejectedValueOnce(new Error('lost write')).mockRejectedValueOnce(new Error('lost barrier')).mockImplementation(async () => response({ preference }))
  vi.stubGlobal('fetch', fetcher)
  const { state } = mount()
  await state.save(config, null)
  const original = state.operation.value
  await state.recover()
  expect(state.operation.value).toBe(original)
  expect(state.recovery.value?.status).toBe('unknown')
  await state.clear(null)
  expect(fetcher).toHaveBeenCalledTimes(2)
  await state.recover()
  expect(state.operation.value).toBeNull()
  expect(fetcher).toHaveBeenCalledTimes(3)
})
it.each(['permissions', 'group', 'supplemental', 'relogin', 'other', 'file', 'unmount'] as const)('rejects a recovery completion after %s retires its context', async transition => {
  const delayed = createDeferred<Response>()
  const fetcher = vi.fn().mockRejectedValueOnce(new Error('lost')).mockImplementationOnce(() => delayed.promise)
  vi.stubGlobal('fetch', fetcher)
  const mounted = mount(), { state, client } = mounted
  await state.save(config, null)
  const blocked = state.operation.value, key = state.queryKey.value
  const recovering = state.recover()
  await state.recover()
  expect(fetcher).toHaveBeenCalledTimes(2)
  if (transition === 'permissions') { client.setQueryData(['auth', 'me'], { user: { ...actor, permissions: [] } }); client.setQueryData(['auth', 'me'], { user: actor }) }
  if (transition === 'group') { client.setQueryData(['auth', 'me'], { user: { ...actor, group: 'admin' } }); client.setQueryData(['auth', 'me'], { user: actor }) }
  if (transition === 'supplemental') { client.setQueryData(['auth', 'me'], { user: { ...actor, supplementalGroups: ['g2'] } }); client.setQueryData(['auth', 'me'], { user: actor }) }
  if (transition === 'relogin') { revokeAccountIdentity(client); client.setQueryData(['auth', 'me'], { user: actor }) }
  if (transition === 'other') client.setQueryData(['auth', 'me'], { user: { ...actor, id: 'B' } })
  if (transition === 'file') state.retire()
  if (transition === 'unmount') mounted.unmount()
  delayed.resolve(response({ preference })); await recovering
  expect(client.getQueryData(key)).toBeUndefined()
  if (transition === 'other') client.setQueryData(['auth', 'me'], { user: actor })
  const replacement = mount(client)
  expect(replacement.state.operation.value).toBe(blocked)
  expect(replacement.state.recovery.value?.status).toBe('unknown')
})
it('does not allow an older GET to overwrite the fenced recovery snapshot', async () => {
  const delayed = createDeferred<Response>()
  const fetcher = vi.fn().mockRejectedValueOnce(new Error('lost')).mockImplementationOnce(() => delayed.promise).mockImplementation(async () => response({ preference }))
  vi.stubGlobal('fetch', fetcher)
  const { state, client } = mount()
  await state.save(config, null)
  const reading = state.read()
  await state.recover()
  delayed.resolve(response({ preference: { config: null, updatedAt: null } })); await reading
  expect(client.getQueryData(state.queryKey.value)).toEqual(preference)
  expect(state.operation.value).toBeNull()
})
it('ignores a former identity permission refusal without starting auth recovery for the new account', async () => {
  const delayed = createDeferred<Response>(), fetcher = vi.fn(() => delayed.promise)
  vi.stubGlobal('fetch', fetcher)
  const { state, client } = mount()
  const reading = state.read()
  const key = state.queryKey.value
  client.setQueryData(['auth', 'me'], { user: { ...actor, id: 'B' } })
  delayed.resolve(response(null, 120001)); await reading
  expect(fetcher).toHaveBeenCalledTimes(1)
  expect(client.getQueryData(key)).toBeUndefined()
  expect(state.error.value).toBeNull()
})
it('allows base-authorized clearing and recovery while rejecting unauthorized optional fields without transport', async () => {
  const fetcher = vi.fn(async () => response({ preference: { config: null, updatedAt: preference.updatedAt } }))
  vi.stubGlobal('fetch', fetcher)
  const { state, client } = mount()
  client.setQueryData(['auth', 'me'], { user: { ...actor, permissions: ['short_link:create', 'domain:use_default'] } })
  expect(await state.save(config, null)).toBeNull()
  expect(await state.save({ ...config, columns: { ...config.columns, target: 3 } }, null)).toBeNull()
  expect(fetcher).not.toHaveBeenCalled()
  await state.clear(null)
  expect(fetcher).toHaveBeenCalledTimes(1)
  expect(await state.recover()).toBeNull()
  expect(fetcher).toHaveBeenCalledTimes(1)
  client.setQueryData(['auth', 'me'], { user: { ...actor, permissions: [] } })
  await state.read(); await state.clear(null); await state.recover()
  expect(fetcher).toHaveBeenCalledTimes(1)
})
it.each([100001, 300104, 120001, 401, 403])('preserves definite write refusal %i without an automatic retry', async code => {
  const fetcher = vi.fn(async (url: string) => url.endsWith('/auth/me') ? response({ user: actor }) : new Response(JSON.stringify({ code: code === 401 || code === 403 ? 0 : code, message: '', data: null }), { status: code === 401 || code === 403 ? code : 200 }))
  vi.stubGlobal('fetch', fetcher)
  const { state } = mount()
  await state.save(config, null)
  expect(state.operation.value).toBeNull()
  expect(state.error.value).toBe(code === 100001 ? 'invalid' : code === 300104 ? 'conflict' : 'forbidden')
  expect(fetcher.mock.calls.filter(([url]) => url.endsWith('/update'))).toHaveLength(1)
})
it('retains a late known write result for an explicit barrier without changing the new local cache', async () => {
  const delayed = createDeferred<Response>()
  vi.stubGlobal('fetch', vi.fn(() => delayed.promise))
  const { state, client } = mount()
  const saving = state.save(config, null)
  state.retire()
  delayed.resolve(response({ preference })); await saving
  expect(state.operation.value?.status).toBe('unknown')
  expect(client.getQueryData(state.queryKey.value)).toBeUndefined()
})
it('isolates an auth recovery response after another account has become current', async () => {
  const delayed = createDeferred<Response>(), entered = createDeferred<void>()
  const fetcher = vi.fn(async (url: string) => {
    if (url.endsWith('/auth/me')) { entered.resolve(); return delayed.promise }
    return response(null, 120001)
  })
  vi.stubGlobal('fetch', fetcher)
  const { state, client } = mount()
  await state.read(); await entered.promise
  client.setQueryData(['auth', 'me'], { user: { ...actor, id: 'B' } })
  delayed.resolve(response({ user: actor }))
  await setImmediate()
  expect(client.getQueryState(['auth', 'me'])?.fetchStatus).toBe('idle')
  expect(client.getQueryState(['auth', 'me'])?.status).toBe('success')
  expect(client.getQueryData<{ user: typeof actor }>(['auth', 'me'])?.user.id).toBe('B')
})
it('checks advanced structural grants, including a direct consumer call after base revocation', () => {
  const { state, client } = mount()
  const advanced = { ...config, columns: { ...config.columns, title: null, customSlug: 1 } }
  expect(state.canUseConfig(advanced)).toBe(true)
  client.setQueryData(['auth', 'me'], { user: { ...actor, permissions: actor.permissions.filter(value => value !== 'short_link:custom_slug') } })
  expect(state.canUseConfig(advanced)).toBe(false)
  client.setQueryData(['auth', 'me'], { user: { ...actor, permissions: [] } })
  expect(state.canUseConfig(config)).toBe(false)
})
it.each([100001, 120001])('retains unknown after a definite recovery failure %i', async code => {
  const fetcher = vi.fn().mockRejectedValueOnce(new Error('lost')).mockImplementation(async (url: string) => url.endsWith('/auth/me') ? response({ user: actor }) : response(null, code))
  vi.stubGlobal('fetch', fetcher)
  const { state } = mount()
  await state.save(config, null)
  const original = state.operation.value
  await state.recover()
  expect(state.operation.value).toBe(original)
  expect(state.recovery.value?.status).toBe('failed')
})
it('rejects a completed read if synchronous account reconciliation retires it before application', async () => {
  vi.stubGlobal('fetch', vi.fn(async () => response({ preference })))
  const { state, client } = mount()
  const unsubscribe = client.getQueryCache().subscribe(event => {
    if (event.query.queryKey[1] === 'csv-mapping-preference' && event.type === 'updated' && event.action.type === 'success') client.setQueryData(['auth', 'me'], { user: { ...actor, id: 'B' } })
  })
  expect(await state.read()).toBeNull()
  unsubscribe()
})
it('reports a current read transport failure while leaving local intent and writes available', async () => {
  vi.stubGlobal('fetch', vi.fn(async () => { throw new Error('private upstream') }))
  const { state } = mount()
  expect(await state.read()).toBeNull()
  expect(state.error.value).toBe('read')
  expect(state.operation.value).toBeNull()
  expect(state.proposal.value).toBeNull()
})
it.each(['guest', 'same'] as const)('refreshes current auth/me after a business 120001 and keeps caller drafts untouched (%s)', async identity => {
  const fetcher = vi.fn(async (url: string) => url.endsWith('/auth/me') ? response({ user: identity === 'guest' ? { ...actor, id: '', username: 'guest', group: 'guest' } : actor }) : response(null, 120001))
  vi.stubGlobal('fetch', fetcher)
  const { state, client } = mount()
  await state.read()
  await waitFor(() => expect(fetcher.mock.calls.filter(([url]) => url.endsWith('/auth/me'))).toHaveLength(1))
  expect(state.proposal.value).toBeNull()
  expect(state.error.value).toBe('forbidden')
  await waitFor(() => expect(client.getQueryData<{ user: typeof actor }>(['auth', 'me'])?.user.username).toBe(identity === 'guest' ? 'guest' : 'owner'))
})
