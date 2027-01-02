import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/vue'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { QueryClient, VueQueryPlugin } from '@tanstack/vue-query'
import { nextTick } from 'vue'
import { createI18n } from 'vue-i18n'
import { toast } from 'vue-sonner'
import { componentStubs } from '@/test/component-stubs'
import { ApiClientError, ApiResponseDecodeError } from '@/shared/api/client'
import { getOIDCIdentities, startOIDCIdentityLink, navigateOIDCIdentityLink, unlinkOIDCIdentity, prepareOIDCIdentityUnlinkRecovery, executeOIDCIdentityUnlinkRecovery, hasOIDCIdentityUnknown, getCredentialOperationClaim, getOIDCIdentityRecoveryOperation, clearOIDCIdentityUnknown, claimCredentialOperation, markCredentialOperationUnknown, releaseCredentialOperation, type OIDCIdentityDirectory } from '@/entities/oidc/identity-link'
import OIDCIdentityLinkPanel from './OIDCIdentityLinkPanel.vue'

const state = vi.hoisted(() => ({ replace: vi.fn(), query: {} as Record<string, unknown> }))
const requests = vi.hoisted(() => ({ start: vi.fn(), unlink: vi.fn(), prepare: vi.fn(), execute: vi.fn() }))
vi.mock('vue-router', () => ({ useRoute: () => ({ path: '/profile', query: state.query }), useRouter: () => ({ replace: state.replace }) }))
vi.mock('vue-sonner', () => ({ toast: { error: vi.fn() } }))
vi.mock('@/entities/oidc/identity-link', async original => {
  const api = await original<typeof import('@/entities/oidc/identity-link')>()
  const client = await import('@/shared/api/client')
  const uncertain = (error: unknown) => !(error instanceof client.ApiClientError) || error instanceof client.ApiResponseDecodeError || error.code === 900000 || error.code === 500
  return { ...api, getOIDCIdentities: vi.fn(), navigateOIDCIdentityLink: vi.fn(),
    startOIDCIdentityLink: vi.fn(async (userId: string, key: string, input: unknown, epoch: number) => {
      const claim = api.claimCredentialOperation({ userId, epoch }, 'link')
      if (!claim) throw new client.ApiClientError(100001, 'Busy')
      try { return Object.assign(await requests.start(userId, key, input, epoch), { operationClaim: claim }) }
      catch (error) { if (uncertain(error)) api.markCredentialOperationUnknown(claim); else api.releaseCredentialOperation(claim); throw error }
    }),
    unlinkOIDCIdentity: vi.fn(async (userId: string, key: string, input: unknown, epoch: number) => {
      const claim = api.claimCredentialOperation({ userId, epoch }, 'unlink')
      if (!claim) throw new client.ApiClientError(100001, 'Busy')
      try { const result = await requests.unlink(userId, key, input, epoch); api.releaseCredentialOperation(claim); return result }
      catch (error) { if (uncertain(error)) api.markCredentialOperationUnknown(claim); else api.releaseCredentialOperation(claim); throw error }
    }),
    prepareOIDCIdentityUnlinkRecovery: vi.fn(async (...args: unknown[]) => {
      const prepared = await requests.prepare(...args)
      api.setOIDCIdentityRecoveryOperation(args[0] as string, prepared.operationId, (args[1] as { epoch: number }).epoch)
      return prepared
    }),
    executeOIDCIdentityUnlinkRecovery: vi.fn(async (...args: unknown[]) => {
      try { return await requests.execute(...args) }
      catch (error) { if (uncertain(error)) api.setOIDCIdentityRecoveryExecuteUnknown(args[0] as string, true, args[2] as never); else if (error instanceof client.ApiClientError && error.code === 340106) { api.setOIDCIdentityRecoveryExecuteUnknown(args[0] as string, false, args[2] as never); api.setOIDCIdentityRecoveryStatus(args[0] as string, args[2] as never, true, true) }; throw error }
    }),
  }
})

let alice = ''
let bob = ''
let ownerSequence = 500
beforeEach(() => {
  alice = `00000000-0000-4000-8000-${String(ownerSequence++).padStart(12, '0')}`
  bob = `00000000-0000-4000-8000-${String(ownerSequence++).padStart(12, '0')}`
})
const directory: OIDCIdentityDirectory = { canLink: true, canUnlink: true, requiresPassword: true, reauthenticationRequired: false, providers: [{ key: 'company', displayName: 'Company', linked: false, available: true }] }
const clients: QueryClient[] = []
function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (error: unknown) => void
  const promise = new Promise<T>((yes, no) => { resolve = yes; reject = no })
  return { promise, resolve, reject }
}
function identity(client: QueryClient, id: string) {
  client.setQueryData(['auth', 'me'], { user: { id, username: id ? 'person' : 'guest', group: id ? 'user' : 'guest', nickname: '', permissions: [] } })
}
function mount() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: Infinity } } })
  clients.push(client)
  identity(client, alice)
  const view = render(OIDCIdentityLinkPanel, { props: { userId: alice, active: true }, global: { plugins: [[VueQueryPlugin, { queryClient: client }], createI18n({ legacy: false, locale: 'test', missingWarn: false, fallbackWarn: false, messages: {} })], stubs: componentStubs } })
  return { ...view, client }
}
async function open() { await fireEvent.click(await screen.findByText('oidcIdentityLink.link')) }
async function fill(value = ' old 密码 ') { await fireEvent.update(screen.getByLabelText('oidcIdentityLink.currentPassword'), value) }
async function submit() { await fireEvent.submit(screen.getByTestId('oidc-identity-link-form')) }

afterEach(() => {
  for (const userId of [alice, bob]) {
    const claim = getCredentialOperationClaim(userId)
    if (claim && !claim.unknown) releaseCredentialOperation(claim)
  }
  cleanup()
})

beforeEach(() => {
  vi.clearAllMocks(); requests.start.mockReset(); requests.unlink.mockReset(); requests.prepare.mockReset(); requests.execute.mockReset()
  state.query = {}
  vi.mocked(getOIDCIdentities).mockResolvedValue(directory)
  requests.start.mockResolvedValue({ authorizationUrl: 'https://id.example/authorize?state=once', expiresAt: '2026-12-30T00:05:00Z' })
  requests.unlink.mockResolvedValue({ unlinked: true })
  requests.prepare.mockResolvedValue({ operationId: 'd9428888-122b-4d2b-9000-1a2b3c4d5e6f', expiresAt: '2026-12-30T00:05:00Z' })
  requests.execute.mockResolvedValue({ recovered: true })
})
it('shows self unlink only for a linked row and removes it once after explicit password confirmation', async () => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, providers: [{ ...directory.providers[0]!, linked: true }] })
  const view = mount()
  await screen.findByText('Company')
  expect(screen.getByText('oidcIdentityLink.unlink')).toBeTruthy()
  await fireEvent.click(screen.getByText('oidcIdentityLink.unlink'))
  await fireEvent.update(screen.getByLabelText('oidcIdentityLink.currentPassword'), ' old 密码 ')
  await fireEvent.submit(screen.getByTestId('oidc-identity-unlink-form'))
  await waitFor(() => expect(unlinkOIDCIdentity).toHaveBeenCalledTimes(1))
  expect(vi.mocked(unlinkOIDCIdentity).mock.calls[0]![2].currentPassword).toBe('')
  await waitFor(() => expect(hasOIDCIdentityUnknown(alice)).toBe(false))
  await waitFor(() => expect(state.replace).toHaveBeenCalledWith('/login?redirect=/profile'))
  expect(view.client.getQueryData(['auth', 'me'])).toMatchObject({ user: { group: 'guest' } })
  expect(view.emitted().sessionRevoked).toHaveLength(1)
})
it.each([[110101, 'oidcIdentityLink.wrongPassword'], [110103, 'oidcIdentityLink.rateLimited'], [120001, 'oidcIdentityLink.failed']] as const)('reports a definitive unlink rejection %s and releases the claim', async (code, message) => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, providers: [{ ...directory.providers[0]!, linked: true }] })
  requests.unlink.mockRejectedValue(new ApiClientError(code, 'private detail'))
  mount(); await screen.findByText('Company')
  await fireEvent.click(screen.getByText('oidcIdentityLink.unlink')); await fill('pw')
  await fireEvent.submit(screen.getByTestId('oidc-identity-unlink-form'))
  await waitFor(() => expect(toast.error).toHaveBeenCalledWith(message))
  expect(screen.queryByTestId('oidc-identity-unlink-form')).toBeNull()
  expect(hasOIDCIdentityUnknown(alice)).toBe(false)
  expect(getCredentialOperationClaim(alice)).toBeUndefined()
})
it('expires only the current session when unlink returns unauthorized', async () => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, providers: [{ ...directory.providers[0]!, linked: true }] })
  requests.unlink.mockRejectedValue(new ApiClientError(401, 'private detail'))
  const view = mount(); await screen.findByText('Company')
  await fireEvent.click(screen.getByText('oidcIdentityLink.unlink')); await fill('pw')
  await fireEvent.submit(screen.getByTestId('oidc-identity-unlink-form'))
  await waitFor(() => expect(state.replace).toHaveBeenCalledWith('/login?redirect=/profile'))
  expect(view.client.getQueryData(['auth', 'me'])).toMatchObject({ user: { group: 'guest' } })
  expect(view.emitted().sessionRevoked).toHaveLength(1)
  expect(hasOIDCIdentityUnknown(alice)).toBe(false)
})
it.each(['same-user-relogin', 'different-user', 'unmount'] as const)('isolates a late unlink success after %s', async outcome => {
  const request = deferred<{ unlinked: true }>()
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, providers: [{ ...directory.providers[0]!, linked: true }] })
  requests.unlink.mockReturnValue(request.promise)
  const view = mount()
  await fireEvent.click(await screen.findByText('oidcIdentityLink.unlink'))
  await fill('pw')
  await fireEvent.submit(screen.getByTestId('oidc-identity-unlink-form'))
  const input = vi.mocked(unlinkOIDCIdentity).mock.calls[0]![2]
  const userId = outcome === 'different-user' ? bob : alice
  if (outcome === 'unmount') view.unmount()
  else {
    identity(view.client, '')
    identity(view.client, userId)
    await view.rerender({ userId, active: true })
  }
  request.resolve({ unlinked: true })
  await request.promise
  await nextTick()
  expect(input.currentPassword).toBe('')
  expect(view.emitted().sessionRevoked).toBeUndefined()
  expect(state.replace).not.toHaveBeenCalled()
  expect(view.client.getQueryData(['auth', 'me'])).toMatchObject({ user: { id: userId } })
  expect(hasOIDCIdentityUnknown(alice)).toBe(false)
  if (outcome === 'different-user') {
    expect(hasOIDCIdentityUnknown(bob)).toBe(false)
    expect((await screen.findByText('oidcIdentityLink.unlink')).hasAttribute('disabled')).toBe(false)
  }
})
it.each(['new-user', 'inactive', 'directory-error'] as const)('closes unlink confirmation and secrets after %s', async outcome => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, providers: [{ ...directory.providers[0]!, linked: true }] })
  const view = mount()
  await fireEvent.click(await screen.findByText('oidcIdentityLink.unlink'))
  await fill('private password')
  if (outcome === 'new-user') { identity(view.client, bob); await view.rerender({ userId: bob, active: true }) }
  else if (outcome === 'inactive') await view.rerender({ userId: alice, active: false })
  else {
    vi.mocked(getOIDCIdentities).mockRejectedValue(new Error('unavailable'))
    await view.client.refetchQueries({ queryKey: ['account', 'oidc-identities'] })
  }
  await waitFor(() => expect(screen.queryByTestId('oidc-identity-unlink-form')).toBeNull())
  expect(screen.queryByDisplayValue('private password')).toBeNull()
  expect(unlinkOIDCIdentity).not.toHaveBeenCalled()
})
it.each(['network', '500', 'malformed'] as const)('retains the original owner unknown after late %s even when another identity is current', async outcome => {
  const request = deferred<{ unlinked: true }>()
  requests.unlink.mockReturnValue(request.promise)
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, providers: [{ ...directory.providers[0]!, linked: true }] })
  const view = mount(); await fireEvent.click(await screen.findByText('oidcIdentityLink.unlink')); await fill('pw')
  await fireEvent.submit(screen.getByTestId('oidc-identity-unlink-form'))
  identity(view.client, ''); identity(view.client, bob); await view.rerender({ userId: bob, active: true })
  request.reject(outcome === 'network' ? new Error('reset') : outcome === '500' ? new ApiClientError(900000, 'server') : new ApiResponseDecodeError('malformed', 200))
  await request.promise.catch(() => undefined); await nextTick()
  expect(hasOIDCIdentityUnknown(alice)).toBe(true)
  expect(hasOIDCIdentityUnknown(bob)).toBe(false)
  expect(view.emitted().sessionRevoked).toBeUndefined()
  expect(state.replace).not.toHaveBeenCalled()
})
it('keeps a pending claim through cancel and remount so another unlink cannot start', async () => {
  const request = deferred<{ unlinked: true }>()
  requests.unlink.mockReturnValue(request.promise)
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, providers: [{ ...directory.providers[0]!, linked: true }] })
  const view = mount(); await fireEvent.click(await screen.findByText('oidcIdentityLink.unlink')); await fill('pw')
  await fireEvent.submit(screen.getByTestId('oidc-identity-unlink-form'))
  await fireEvent.click(screen.getByText('oidcIdentityLink.cancel'))
  expect((screen.getByText('oidcIdentityLink.unlink') as HTMLButtonElement).disabled).toBe(true)
  view.unmount(); mount()
  const action = await screen.findByText('oidcIdentityLink.unlink')
  expect((action as HTMLButtonElement).disabled).toBe(true)
  await fireEvent.click(action)
  expect(screen.queryByTestId('oidc-identity-unlink-form')).toBeNull()
  expect(unlinkOIDCIdentity).toHaveBeenCalledTimes(1)
  request.resolve({ unlinked: true }); await request.promise; await nextTick()
  await waitFor(() => expect((action as HTMLButtonElement).disabled).toBe(false))
})
it('keeps unknown across unmount, prepares and executes only explicit selected recovery id', async () => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, providers: [{ ...directory.providers[0]!, linked: true }] })
  requests.unlink.mockRejectedValue(new Error('timeout'))
  const view = mount(); await screen.findByText('Company')
  await fireEvent.click(screen.getByText('oidcIdentityLink.unlink'))
  await fireEvent.update(screen.getByLabelText('oidcIdentityLink.currentPassword'), 'pw')
  await fireEvent.submit(screen.getByTestId('oidc-identity-unlink-form'))
  await screen.findByText('oidcIdentityLink.resultUnknown')
  expect(hasOIDCIdentityUnknown(alice)).toBe(true)
  view.unmount()
  expect(hasOIDCIdentityUnknown(alice)).toBe(true)
  const again = mount(); await screen.findByText('oidcIdentityLink.resultUnknown')
  await fireEvent.click(screen.getByText('oidcIdentityLink.prepareRecovery'))
  await screen.findByText('oidcIdentityLink.recoveryPrepared')
  expect(getOIDCIdentityRecoveryOperation(alice)).toBe('d9428888-122b-4d2b-9000-1a2b3c4d5e6f')
  await fireEvent.click(screen.getByText('oidcIdentityLink.executeRecovery'))
  await waitFor(() => expect(executeOIDCIdentityUnlinkRecovery).toHaveBeenCalledWith(alice, 'd9428888-122b-4d2b-9000-1a2b3c4d5e6f', expect.objectContaining({ userId: alice })))
  expect(hasOIDCIdentityUnknown(alice)).toBe(false)
  again.unmount()
})
it.each(['password', 'link'] as const)('keeps %s unknown blocked without exposing OIDC unlink recovery', async kind => {
  const claim = claimCredentialOperation({ userId: alice, epoch: 41 }, kind)!
  markCredentialOperationUnknown(claim)
  const view = mount()
  await screen.findByText('oidcIdentityLink.nonUnlinkResultUnknown')
  await screen.findByText('oidcIdentityLink.nonUnlinkUnknownHelp')
  expect(screen.queryByText('oidcIdentityLink.prepareRecovery')).toBeNull()
  expect(screen.queryByText('oidcIdentityLink.executeRecovery')).toBeNull()
  expect(screen.queryByText('oidcIdentityLink.restartRecovery')).toBeNull()
  expect(prepareOIDCIdentityUnlinkRecovery).not.toHaveBeenCalled()
  expect(executeOIDCIdentityUnlinkRecovery).not.toHaveBeenCalled()
  expect(hasOIDCIdentityUnknown(alice)).toBe(true)
  expect(claimCredentialOperation({ userId: alice, epoch: 42 }, 'password')).toBeUndefined()
  expect(claimCredentialOperation({ userId: alice, epoch: 42 }, 'unlink')).toBeUndefined()
  expect(claimCredentialOperation({ userId: alice, epoch: 42 }, 'link')).toBeUndefined()
  view.unmount()
})
it('ignores a late recovery prepare for a different current account', async () => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, providers: [{ ...directory.providers[0]!, linked: true }] })
  requests.unlink.mockRejectedValue(new Error('unlink response lost'))
  const prepared = deferred<{ operationId: string; expiresAt: string }>()
  requests.prepare.mockReturnValue(prepared.promise)
  const view = mount(); await fireEvent.click(await screen.findByText('oidcIdentityLink.unlink')); await fill('pw')
  await fireEvent.submit(screen.getByTestId('oidc-identity-unlink-form'))
  await fireEvent.click(await screen.findByText('oidcIdentityLink.prepareRecovery'))
  await waitFor(() => expect(prepareOIDCIdentityUnlinkRecovery).toHaveBeenCalledTimes(1))
  identity(view.client, ''); identity(view.client, bob); await view.rerender({ userId: bob, active: true })
  prepared.resolve({ operationId: 'd9428888-122b-4d2b-9000-1a2b3c4d5e6f', expiresAt: '2026-12-30T00:05:00Z' })
  await prepared.promise; await nextTick()
  expect(hasOIDCIdentityUnknown(alice)).toBe(true)
  expect(hasOIDCIdentityUnknown(bob)).toBe(false)
  expect(state.replace).not.toHaveBeenCalled()
  expect(view.client.getQueryData(['auth', 'me'])).toMatchObject({ user: { id: bob } })
})
it('expires only the current session when recovery execute returns unauthorized', async () => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, providers: [{ ...directory.providers[0]!, linked: true }] })
  requests.unlink.mockRejectedValue(new Error('unlink response lost'))
  const view = mount(); await fireEvent.click(await screen.findByText('oidcIdentityLink.unlink')); await fill('pw')
  await fireEvent.submit(screen.getByTestId('oidc-identity-unlink-form'))
  await fireEvent.click(await screen.findByText('oidcIdentityLink.prepareRecovery'))
  await screen.findByText('oidcIdentityLink.recoveryPrepared')
  requests.execute.mockRejectedValueOnce(new ApiClientError(401, 'private detail'))
  await fireEvent.click(screen.getByText('oidcIdentityLink.executeRecovery'))
  await waitFor(() => expect(state.replace).toHaveBeenCalledWith('/login?redirect=/profile'))
  expect(view.client.getQueryData(['auth', 'me'])).toMatchObject({ user: { group: 'guest' } })
  expect(view.emitted().sessionRevoked).toHaveLength(1)
  expect(hasOIDCIdentityUnknown(alice)).toBe(true)
})
it.each(['success', 'failure'] as const)('does not settle the current account when an older recovery execute returns %s', async outcome => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, providers: [{ ...directory.providers[0]!, linked: true }] })
  requests.unlink.mockRejectedValue(new Error('unlink response lost'))
  const executed = deferred<{ recovered: true }>()
  requests.execute.mockReturnValue(executed.promise)
  const view = mount(); await fireEvent.click(await screen.findByText('oidcIdentityLink.unlink')); await fill('pw')
  await fireEvent.submit(screen.getByTestId('oidc-identity-unlink-form'))
  await fireEvent.click(await screen.findByText('oidcIdentityLink.prepareRecovery'))
  await screen.findByText('oidcIdentityLink.recoveryPrepared')
  await fireEvent.click(screen.getByText('oidcIdentityLink.executeRecovery'))
  await waitFor(() => expect(executeOIDCIdentityUnlinkRecovery).toHaveBeenCalledTimes(1))
  identity(view.client, ''); identity(view.client, bob); await view.rerender({ userId: bob, active: true })
  if (outcome === 'success') executed.resolve({ recovered: true })
  else executed.reject(new ApiClientError(401, 'old session'))
  await executed.promise.catch(() => undefined); await nextTick()
  expect(state.replace).not.toHaveBeenCalled()
  expect(view.emitted().sessionRevoked).toBeUndefined()
  expect(view.client.getQueryData(['auth', 'me'])).toMatchObject({ user: { id: bob } })
})
it('a stale recovery receipt cannot clear the newer unknown credential operation', async () => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, providers: [{ ...directory.providers[0]!, linked: true }] })
  requests.unlink.mockRejectedValue(new Error('unlink response lost'))
  const executed = deferred<{ recovered: true }>()
  requests.execute.mockReturnValue(executed.promise)
  mount(); await fireEvent.click(await screen.findByText('oidcIdentityLink.unlink')); await fill('pw')
  await fireEvent.submit(screen.getByTestId('oidc-identity-unlink-form'))
  await fireEvent.click(await screen.findByText('oidcIdentityLink.prepareRecovery'))
  await screen.findByText('oidcIdentityLink.recoveryPrepared')
  await fireEvent.click(screen.getByText('oidcIdentityLink.executeRecovery'))
  await waitFor(() => expect(executeOIDCIdentityUnlinkRecovery).toHaveBeenCalledTimes(1))
  const old = getCredentialOperationClaim(alice)!
  expect(clearOIDCIdentityUnknown(alice, old)).toBe(true)
  const current = claimCredentialOperation({ userId: alice, epoch: old.epoch }, 'password')!
  markCredentialOperationUnknown(current)
  executed.resolve({ recovered: true }); await executed.promise; await nextTick()
  expect(getCredentialOperationClaim(alice)).toBe(current)
  expect(hasOIDCIdentityUnknown(alice)).toBe(true)
  expect(state.replace).not.toHaveBeenCalled()
})
it('retains a rejected prepared ID until explicit discard and preserves the original unknown gate', async () => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, providers: [{ ...directory.providers[0]!, linked: true }] })
  requests.unlink.mockRejectedValue(new Error('timeout'))
  mount(); await screen.findByText('Company')
  await fireEvent.click(screen.getByText('oidcIdentityLink.unlink'))
  await fireEvent.update(screen.getByLabelText('oidcIdentityLink.currentPassword'), 'pw')
  await fireEvent.submit(screen.getByTestId('oidc-identity-unlink-form'))
  await screen.findByText('oidcIdentityLink.resultUnknown')
  await fireEvent.click(screen.getByText('oidcIdentityLink.prepareRecovery'))
  await screen.findByText('oidcIdentityLink.recoveryPrepared')
  requests.execute.mockRejectedValueOnce(new ApiClientError(340106, 'conflict'))
  await fireEvent.click(screen.getByText('oidcIdentityLink.executeRecovery'))
  await screen.findByText('oidcIdentityLink.recoveryFailed')
  expect(getOIDCIdentityRecoveryOperation(alice)).toBe('d9428888-122b-4d2b-9000-1a2b3c4d5e6f')
  expect(screen.queryByText('oidcIdentityLink.prepareRecovery')).toBeNull()
  await fireEvent.click(screen.getByText('oidcIdentityLink.restartRecovery'))
  expect(hasOIDCIdentityUnknown(alice)).toBe(true)
  expect(getOIDCIdentityRecoveryOperation(alice)).toBeUndefined()
  expect(prepareOIDCIdentityUnlinkRecovery).toHaveBeenCalledTimes(1)
  expect(executeOIDCIdentityUnlinkRecovery).toHaveBeenCalledTimes(1)
  await fireEvent.click(screen.getByText('oidcIdentityLink.prepareRecovery'))
  await waitFor(() => expect(prepareOIDCIdentityUnlinkRecovery).toHaveBeenCalledTimes(2))
})
it('allows explicit restart after an unknown execute retry confirms an expired or missing operation', async () => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, providers: [{ ...directory.providers[0]!, linked: true }] })
  requests.unlink.mockRejectedValue(new Error('timeout'))
  const view = mount(); await fireEvent.click(await screen.findByText('oidcIdentityLink.unlink')); await fill('pw')
  await fireEvent.submit(screen.getByTestId('oidc-identity-unlink-form'))
  await fireEvent.click(await screen.findByText('oidcIdentityLink.prepareRecovery'))
  await screen.findByText('oidcIdentityLink.recoveryPrepared')
  requests.execute.mockRejectedValueOnce(new Error('lost response'))
  await fireEvent.click(screen.getByText('oidcIdentityLink.executeRecovery'))
  await screen.findByText('oidcIdentityLink.recoveryFailed')
  requests.execute.mockRejectedValueOnce(new ApiClientError(340106, 'conflict'))
  await fireEvent.click(screen.getByText('oidcIdentityLink.executeRecovery'))
  await screen.findByText('oidcIdentityLink.recoveryFailed')
  expect(hasOIDCIdentityUnknown(alice)).toBe(true)
  expect(await screen.findByText('oidcIdentityLink.restartRecovery')).toBeTruthy()
  await fireEvent.click(screen.getByText('oidcIdentityLink.restartRecovery'))
  expect(hasOIDCIdentityUnknown(alice)).toBe(true)
  expect(getOIDCIdentityRecoveryOperation(alice)).toBeUndefined()
  requests.prepare.mockResolvedValueOnce({ operationId: 'd9428888-122b-4d2b-9000-1a2b3c4d5e60', expiresAt: '2026-12-30T00:05:00Z' })
  view.unmount(); mount()
  await screen.findByText('oidcIdentityLink.prepareRecovery')
  await fireEvent.click(screen.getByText('oidcIdentityLink.prepareRecovery'))
  await screen.findByText('oidcIdentityLink.recoveryPrepared')
  expect(hasOIDCIdentityUnknown(alice)).toBe(true)
  expect(getOIDCIdentityRecoveryOperation(alice)).toBe('d9428888-122b-4d2b-9000-1a2b3c4d5e60')
  expect(prepareOIDCIdentityUnlinkRecovery).toHaveBeenCalledTimes(2)
})
it('does not let an old unlink 401 revoke a same-user new login epoch', async () => {
  const request = deferred<{ unlinked: true }>()
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, providers: [{ ...directory.providers[0]!, linked: true }] })
  requests.unlink.mockReturnValue(request.promise)
  const view = mount()
  await screen.findByText('Company')
  await fireEvent.click(screen.getByText('oidcIdentityLink.unlink'))
  await fireEvent.update(screen.getByLabelText('oidcIdentityLink.currentPassword'), 'pw')
  await fireEvent.submit(screen.getByTestId('oidc-identity-unlink-form'))
  const input = vi.mocked(unlinkOIDCIdentity).mock.calls[0]![2]
  identity(view.client, '')
  identity(view.client, alice)
  await view.rerender({ userId: alice, active: true })
  request.reject(new ApiClientError(401, 'old session'))
  await request.promise.catch(() => undefined)
  expect(input.currentPassword).toBe('')
  expect(view.client.getQueryData(['auth', 'me'])).toMatchObject({ user: { id: alice } })
  expect(state.replace).not.toHaveBeenCalled()
  expect(hasOIDCIdentityUnknown(alice)).toBe(false)
})
it('keeps an uncertain link-start gate without using unlink recovery or retrying start', async () => {
  requests.start.mockRejectedValue(new Error('connection reset'))
  mount(); await open(); await fill(); await submit()
  await screen.findByText('oidcIdentityLink.nonUnlinkResultUnknown')
  expect(hasOIDCIdentityUnknown(alice)).toBe(true)
  expect(screen.queryByText('oidcIdentityLink.prepareRecovery')).toBeNull()
  expect(prepareOIDCIdentityUnlinkRecovery).not.toHaveBeenCalled()
  expect(executeOIDCIdentityUnlinkRecovery).not.toHaveBeenCalled()
  expect(startOIDCIdentityLink).toHaveBeenCalledTimes(1)
  expect(state.replace).not.toHaveBeenCalled()
})
afterEach(() => { cleanup(); clients.splice(0).forEach(client => client.clear()) })

it('loads for the current identity and requires explicit confirmation', async () => {
  mount()
  await screen.findByText('Company')
  expect(getOIDCIdentities).toHaveBeenCalledWith(alice)
  expect(screen.queryByTestId('oidc-identity-link-form')).toBeNull()
  await open()
  expect(screen.getByText('oidcIdentityLink.confirmation')).toBeTruthy()
  expect(screen.getByLabelText('oidcIdentityLink.currentPassword').getAttribute('autocomplete')).toBe('current-password')
})
it('waits for the directory and retries a persistent read failure', async () => {
  const read = deferred<OIDCIdentityDirectory>()
  vi.mocked(getOIDCIdentities).mockReturnValueOnce(read.promise)
  mount()
  expect(screen.getByRole('progressbar')).toBeTruthy()
  read.reject(new Error('private detail'))
  await screen.findByText('oidcIdentityLink.loadFailed')
  await fireEvent.click(screen.getByText('oidcIdentityLink.retry'))
  await screen.findByText('Company')
  expect(getOIDCIdentities).toHaveBeenCalledTimes(2)
})
it('shows empty and OIDC-only states without a write action', async () => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({ canLink: false, canUnlink: false, requiresPassword: false, reauthenticationRequired: false, providers: [] })
  mount()
  await screen.findByText('oidcIdentityLink.empty')
  expect(screen.getByText('oidcIdentityLink.passwordRequired')).toBeTruthy()
  expect(screen.queryByText('oidcIdentityLink.link')).toBeNull()
})
it('allows unlink when the directory grants unlink but not link', async () => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({
    canLink: false, canUnlink: true, requiresPassword: true, reauthenticationRequired: false,
    providers: [{ key: 'company', displayName: 'Company', linked: true, available: true }],
  })
  mount()
  await screen.findByText('Company')
  expect(screen.queryByText('oidcIdentityLink.link')).toBeNull()
  await fireEvent.click(screen.getByText('oidcIdentityLink.unlink'))
  await fill('pw')
  await fireEvent.submit(screen.getByTestId('oidc-identity-unlink-form'))
  await waitFor(() => expect(unlinkOIDCIdentity).toHaveBeenCalledTimes(1))
})
it('confirms a recent OIDC login without requesting or sending a password', async () => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, requiresPassword: false })
  mount()
  await screen.findByText('oidcIdentityLink.recentAuthentication')
  await open()
  expect(screen.queryByLabelText('oidcIdentityLink.currentPassword')).toBeNull()
  await submit()
  await waitFor(() => expect(navigateOIDCIdentityLink).toHaveBeenCalledTimes(1))
  expect(startOIDCIdentityLink).toHaveBeenCalledWith(alice, 'company', {}, expect.any(Number))
})
it('requires a new normal OIDC login when the session is outside the window', async () => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, requiresPassword: false, reauthenticationRequired: true })
  mount()
  await screen.findByText('oidcIdentityLink.reauthenticationRequired')
  expect((screen.getByText('oidcIdentityLink.link') as HTMLButtonElement).disabled).toBe(true)
  expect(startOIDCIdentityLink).not.toHaveBeenCalled()
})
it('shows linked unavailable providers without replacement or unlink', async () => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({ canLink: true, canUnlink: true, requiresPassword: true, reauthenticationRequired: false, providers: [{ ...directory.providers[0]!, linked: true, available: false }] })
  mount()
  await screen.findByText('oidcIdentityLink.unavailable')
  expect(screen.getByText('oidcIdentityLink.linked')).toBeTruthy()
  expect(screen.queryByText('oidcIdentityLink.link')).toBeNull()
})
it('preserves the password, avoids caches and clears password after success', async () => {
  const request = deferred<{ authorizationUrl: string; expiresAt: string }>()
  requests.start.mockReturnValue(request.promise)
  const { client } = mount()
  await open(); await fill(); await submit(); await submit()
  expect(startOIDCIdentityLink).toHaveBeenCalledTimes(1)
  const input = vi.mocked(startOIDCIdentityLink).mock.calls[0]![2]
  expect(input.currentPassword).toBe(' old 密码 ')
  expect(client.getMutationCache().getAll()).toEqual([])
  expect(JSON.stringify(client.getQueryCache().getAll().map(q => q.state.data))).not.toContain(' old 密码 ')
  request.resolve({ authorizationUrl: 'https://id.example/authorize?state=once', expiresAt: '2026-12-30T00:05:00Z' })
  await waitFor(() => expect(navigateOIDCIdentityLink).toHaveBeenCalledExactlyOnceWith('https://id.example/authorize?state=once'))
  expect(getCredentialOperationClaim(alice)).toMatchObject({ userId: alice, kind: 'link', unknown: false })
  expect(input.currentPassword).toBe('')
  expect(JSON.stringify(client.getQueryCache().getAll().map(q => q.state.data))).not.toContain('state=once')
  expect(screen.queryByTestId('oidc-identity-link-form')).toBeNull()
})
it('reports a browser navigation failure after clearing confirmation secrets', async () => {
  const response = { authorizationUrl: 'https://id.example/authorize?state=once', expiresAt: '2026-12-30T00:05:00Z' }
  requests.start.mockResolvedValue(response)
  vi.mocked(navigateOIDCIdentityLink).mockImplementation(() => { throw new DOMException('private detail', 'SecurityError') })
  mount(); await open(); await fill(); await submit()
  await waitFor(() => expect(toast.error).toHaveBeenCalledWith('oidcIdentityLink.failed'))
  expect(response.authorizationUrl).toBe('')
  expect(vi.mocked(startOIDCIdentityLink).mock.calls[0]![2].currentPassword).toBe('')
  expect(screen.queryByTestId('oidc-identity-link-form')).toBeNull()
  await waitFor(() => expect(getOIDCIdentities).toHaveBeenCalledTimes(2))
  expect(getCredentialOperationClaim(alice)).toBeUndefined()
})
it('preserves a replacement credential claim when navigation fails after the original token is replaced', async () => {
  let replacement: ReturnType<typeof claimCredentialOperation>
  vi.mocked(navigateOIDCIdentityLink).mockImplementation(() => {
    const claim = getCredentialOperationClaim(alice)!
    releaseCredentialOperation(claim)
    replacement = claimCredentialOperation({ userId: alice, epoch: claim.epoch + 1 }, 'password')
    throw new DOMException('private detail', 'SecurityError')
  })
  mount(); await open(); await fill(); await submit()
  await waitFor(() => expect(toast.error).toHaveBeenCalledWith('oidcIdentityLink.failed'))
  expect(getCredentialOperationClaim(alice)).toBe(replacement)
  expect(replacement).toMatchObject({ kind: 'password', unknown: false })
  await fireEvent(window, new PageTransitionEvent('pageshow', { persisted: true }))
  expect(getCredentialOperationClaim(alice)).toBe(replacement)
})
it('releases only the current non-unknown navigation claim when restored from bfcache', async () => {
  vi.mocked(navigateOIDCIdentityLink).mockImplementation(() => {})
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, requiresPassword: false })
  mount(); await open(); await submit()
  await waitFor(() => expect(navigateOIDCIdentityLink).toHaveBeenCalledTimes(1))
  const claim = getCredentialOperationClaim(alice)!
  const readsBeforePageShow = vi.mocked(getOIDCIdentities).mock.calls.length
  await fireEvent(window, new PageTransitionEvent('pageshow', { persisted: false }))
  expect(getCredentialOperationClaim(alice)).toBe(claim)
  await fireEvent(window, new PageTransitionEvent('pageshow', { persisted: true }))
  expect(getCredentialOperationClaim(alice)).toBeUndefined()
  await waitFor(() => expect(getOIDCIdentities).toHaveBeenCalledTimes(readsBeforePageShow + 1))
  expect(getOIDCIdentities).toHaveBeenLastCalledWith(alice)
})
it('does not release a navigation claim after owner changes or a newer claim replaces it', async () => {
  vi.mocked(navigateOIDCIdentityLink).mockImplementation(() => {})
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, requiresPassword: false })
  const view = mount(); await open(); await submit()
  await waitFor(() => expect(navigateOIDCIdentityLink).toHaveBeenCalledTimes(1))
  const old = getCredentialOperationClaim(alice)!
  const token = old.token
  releaseCredentialOperation(old)
  expect(getCredentialOperationClaim(alice)).toBeUndefined()
  const current = claimCredentialOperation({ userId: alice, epoch: old.epoch + 1 }, 'password')!
  expect(current.token).toBeGreaterThan(token)
  await fireEvent(window, new PageTransitionEvent('pageshow', { persisted: true }))
  expect(getCredentialOperationClaim(alice)).toBe(current)
  expect(current).not.toBe(old)
  view.unmount()
})
it('releases the stale captured navigation claim after a same-user epoch change without refetching', async () => {
  vi.mocked(navigateOIDCIdentityLink).mockImplementation(() => {})
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, requiresPassword: false })
  const view = mount(); await open(); await submit()
  await waitFor(() => expect(navigateOIDCIdentityLink).toHaveBeenCalledTimes(1))
  const oldClaim = getCredentialOperationClaim(alice)!
  const beforeReads = vi.mocked(getOIDCIdentities).mock.calls.length

  identity(view.client, '')
  identity(view.client, alice)
  await nextTick()
  await waitFor(() => expect(vi.mocked(getOIDCIdentities).mock.calls.length).toBeGreaterThan(beforeReads))
  const currentKey = view.client.getQueryCache().getAll().find(entry => entry.queryKey[0] === 'account' && entry.queryKey[1] === 'oidc-identities')?.queryKey
  expect(currentKey?.[3]).toBeGreaterThan(oldClaim.epoch)
  const readsAfterEpochChange = vi.mocked(getOIDCIdentities).mock.calls.length

  await fireEvent(window, new PageTransitionEvent('pageshow', { persisted: true }))
  expect(getCredentialOperationClaim(alice)).toBeUndefined()
  expect(vi.mocked(getOIDCIdentities)).toHaveBeenCalledTimes(readsAfterEpochChange)
  view.unmount()
})
it('releases only the stale captured navigation token after switching to another user', async () => {
  vi.mocked(navigateOIDCIdentityLink).mockImplementation(() => {})
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, requiresPassword: false })
  const view = mount(); await open(); await submit()
  await waitFor(() => expect(navigateOIDCIdentityLink).toHaveBeenCalledTimes(1))
  const oldClaim = getCredentialOperationClaim(alice)!

  identity(view.client, '')
  identity(view.client, bob)
  await nextTick()
  const newOwnerClaim = claimCredentialOperation({ userId: bob, epoch: oldClaim.epoch + 1 }, 'password')!
  const readsAfterSwitch = vi.mocked(getOIDCIdentities).mock.calls.length

  await fireEvent(window, new PageTransitionEvent('pageshow', { persisted: true }))
  expect(getCredentialOperationClaim(alice)).toBeUndefined()
  expect(getCredentialOperationClaim(bob)).toBe(newOwnerClaim)
  expect(vi.mocked(getOIDCIdentities)).toHaveBeenCalledTimes(readsAfterSwitch)
  view.unmount()
})
it('keeps a navigation claim unknown when restored from bfcache', async () => {
  vi.mocked(navigateOIDCIdentityLink).mockImplementation(() => {})
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, requiresPassword: false })
  mount(); await open(); await submit()
  await waitFor(() => expect(navigateOIDCIdentityLink).toHaveBeenCalledTimes(1))
  const claim = getCredentialOperationClaim(alice)!
  expect(claim).toBeTruthy()
  markCredentialOperationUnknown(claim)
  await fireEvent(window, new PageTransitionEvent('pageshow', { persisted: true }))
  expect(getCredentialOperationClaim(alice)).toBe(claim)
  expect(hasOIDCIdentityUnknown(alice)).toBe(true)
})
it.each([
  [100001, 'invalid'], [110101, 'wrongPassword'], [110103, 'rateLimited'], [110105, 'passwordRequired'],
  [120001, 'notAllowed'], [340101, 'unavailable'], [340106, 'conflict'], [340107, 'notAllowed'], [340108, 'reauthenticationRequired'], [340104, 'unavailable'], [999999, 'failed'], [900000, 'failed'], [500, 'failed'],
])('clears password after every error outcome %s', async (code, message) => {
  requests.start.mockRejectedValue(new ApiClientError(code, 'private detail'))
  mount(); await open(); await fill(); await submit()
  await waitFor(() => expect(toast.error).toHaveBeenCalledWith(`oidcIdentityLink.${message}`))
  expect(vi.mocked(startOIDCIdentityLink).mock.calls[0]![2].currentPassword).toBe('')
  expect(screen.queryByTestId('oidc-identity-link-form')).toBeNull()
})
it('clears password and closes confirmation on cancel', async () => {
  mount(); await open(); await fill(); await fireEvent.click(screen.getByText('oidcIdentityLink.cancel'))
  expect(screen.queryByTestId('oidc-identity-link-form')).toBeNull()
  await open()
  expect((screen.getByLabelText('oidcIdentityLink.currentPassword') as HTMLInputElement).value).toBe('')
  expect(startOIDCIdentityLink).not.toHaveBeenCalled()
})
it.each(['', 'é'.repeat(2049), '\ud800'])('rejects invalid raw password %#', async password => {
  mount(); await open(); await fill(password); await submit()
  await screen.findByText('oidcIdentityLink.invalidPassword')
  expect(startOIDCIdentityLink).not.toHaveBeenCalled()
})
it('accepts the 4096 UTF-8 byte boundary and valid astral input', async () => {
  mount(); await open(); await fill('😀'.repeat(1024)); await submit()
  await waitFor(() => expect(navigateOIDCIdentityLink).toHaveBeenCalledTimes(1))
})
it.each(['success', '401', 'error'] as const)('does not navigate after account epoch changes %s', async outcome => {
  const request = deferred<{ authorizationUrl: string; expiresAt: string }>()
  requests.start.mockReturnValue(request.promise)
  const { client, rerender } = mount()
  await open(); await fill(); await submit()
  const input = vi.mocked(startOIDCIdentityLink).mock.calls[0]![2]
  identity(client, '')
  identity(client, bob)
  await rerender({ userId: bob, active: true })
  expect(input.currentPassword).toBe('')
  if (outcome === 'success') request.resolve({ authorizationUrl: 'https://id.example/authorize', expiresAt: '2026-12-30T00:05:00Z' })
  else request.reject(outcome === '401' ? new ApiClientError(401, 'private detail') : new Error('private detail'))
  await request.promise.catch(() => undefined)
  await waitFor(() => expect(getOIDCIdentities).toHaveBeenLastCalledWith(bob))
  expect(client.getQueryData(['auth', 'me'])).toMatchObject({ user: { id: bob } })
  expect(navigateOIDCIdentityLink).not.toHaveBeenCalled()
  expect(state.replace).not.toHaveBeenCalled()
  expect(toast.error).not.toHaveBeenCalled()
})
it('isolates same-user relogin and late directory 401', async () => {
  const read = deferred<OIDCIdentityDirectory>()
  vi.mocked(getOIDCIdentities).mockReturnValueOnce(read.promise)
  const { client } = mount()
  identity(client, ''); identity(client, alice)
  read.reject(new ApiClientError(401, 'old session'))
  await screen.findByText('Company')
  expect(state.replace).not.toHaveBeenCalled()
  expect(client.getQueryData(['auth', 'me'])).toMatchObject({ user: { id: alice } })
})
it.each(['success', '401'] as const)('clears in-flight secrets on unmount %s', async outcome => {
  const request = deferred<{ authorizationUrl: string; expiresAt: string }>()
  requests.start.mockReturnValue(request.promise)
  const { unmount } = mount()
  await open(); await fill(); await submit()
  const input = vi.mocked(startOIDCIdentityLink).mock.calls[0]![2]
  unmount()
  expect(input.currentPassword).toBe('')
  if (outcome === 'success') request.resolve({ authorizationUrl: 'https://id.example/authorize', expiresAt: '2026-12-30T00:05:00Z' })
  else request.reject(new ApiClientError(401, 'private detail'))
  await request.promise.catch(() => undefined)
  expect(navigateOIDCIdentityLink).not.toHaveBeenCalled()
  expect(state.replace).not.toHaveBeenCalled()
})
it('requires authoritative status after refetch failure', async () => {
  const { client } = mount()
  await open(); await fill()
  vi.mocked(getOIDCIdentities).mockRejectedValue(new Error('background failed'))
  await client.refetchQueries({ queryKey: ['account', 'oidc-identities'] })
  await screen.findByText('oidcIdentityLink.loadFailed')
  expect(screen.queryByTestId('oidc-identity-link-form')).toBeNull()
  expect(screen.queryByText('oidcIdentityLink.link')).toBeNull()
  expect(startOIDCIdentityLink).not.toHaveBeenCalled()
})
it.each(['linked', 'failed', 'conflict', 'not_allowed', 'session_expired', 'reauthentication_required', 'unknown', ['linked', 'failed']])('cleans callback marker and uses a fresh authoritative directory %#', async result => {
  state.query = { oidcLinkResult: result, keep: 'value' }
  mount()
  await screen.findByText('Company')
  expect(state.replace).toHaveBeenCalledWith({ path: '/profile', query: { keep: 'value' } })
  expect(screen.queryByText('oidcIdentityLink.linked')).toBeNull()
  expect(getOIDCIdentities).toHaveBeenCalledTimes(1)
})
it.each(['read', 'start'])('revokes the current failed session through the existing identity recovery %s', async stage => {
  if (stage === 'read') vi.mocked(getOIDCIdentities).mockRejectedValue(new ApiClientError(401, 'private detail'))
  else requests.start.mockRejectedValue(new ApiClientError(401, 'private detail'))
  const { client } = mount()
  if (stage === 'start') { await open(); await fill(); await submit() }
  await waitFor(() => expect(state.replace).toHaveBeenCalledWith('/login?redirect=/profile'))
  expect(client.getQueryData(['auth', 'me'])).toMatchObject({ user: { group: 'guest' } })
})

it('treats an unknown transport failure as a bounded friendly error', async () => {
  requests.start.mockRejectedValue(new Error('private detail'))
  mount(); await open(); await fill(); await submit()
  await waitFor(() => expect(toast.error).toHaveBeenCalledWith('oidcIdentityLink.failed'))
})
it('hides and clears an open form when current authentication becomes unavailable', async () => {
  const { rerender } = mount()
  await open(); await fill()
  await rerender({ userId: alice, active: false })
  expect(screen.queryByTestId('oidc-identity-link-form')).toBeNull()
  await rerender({ userId: alice, active: true })
  await waitFor(() => expect((screen.getByText('oidcIdentityLink.link') as HTMLButtonElement).disabled).toBe(false))
  await open()
  expect((screen.getByLabelText('oidcIdentityLink.currentPassword') as HTMLInputElement).value).toBe('')
})
it('rejects queued submission after cancel and cancels an already pending request without navigating', async () => {
  const request = deferred<{ authorizationUrl: string; expiresAt: string }>()
  requests.start.mockReturnValue(request.promise)
  mount(); await open(); await fill()
  const oldForm = screen.getByTestId('oidc-identity-link-form')
  await fireEvent.click(screen.getByText('oidcIdentityLink.cancel'))
  await fireEvent.submit(oldForm)
  expect(startOIDCIdentityLink).not.toHaveBeenCalled()
  await open(); await fill(); await submit()
  await fireEvent.click(screen.getByText('oidcIdentityLink.cancel'))
  request.resolve({ authorizationUrl: 'https://id.example/', expiresAt: '2026-12-30T00:05:00Z' })
  await request.promise
  expect(navigateOIDCIdentityLink).not.toHaveBeenCalled()
})
it.each([{ available: false }, { linked: true }, { key: 'other' }])('rechecks a selected provider before submit %#', async change => {
  const { client } = mount()
  await open(); await fill()
  const query = client.getQueryCache().find({ queryKey: ['account', 'oidc-identities'], exact: false })!
  client.setQueryData(query.queryKey, { canLink: true, canUnlink: true, requiresPassword: true, reauthenticationRequired: false, providers: [{ ...directory.providers[0], ...change }] })
  await submit()
  expect(startOIDCIdentityLink).not.toHaveBeenCalled()
})
it.each([{ available: false }, { linked: true }, { key: 'other' }])('rechecks a queued provider action before opening %#', async change => {
  const { client } = mount()
  const button = await screen.findByText('oidcIdentityLink.link')
  const query = client.getQueryCache().find({ queryKey: ['account', 'oidc-identities'], exact: false })!
  client.setQueryData(query.queryKey, { canLink: true, canUnlink: true, requiresPassword: true, reauthenticationRequired: false, providers: [{ ...directory.providers[0], ...change }] })
  await fireEvent.click(button)
  expect(screen.queryByTestId('oidc-identity-link-form')).toBeNull()
})
it('does not open a queued action while a background read is pending', async () => {
  const { client } = mount()
  const button = await screen.findByText('oidcIdentityLink.link')
  const read = deferred<OIDCIdentityDirectory>()
  vi.mocked(getOIDCIdentities).mockReturnValue(read.promise)
  const refresh = client.refetchQueries({ queryKey: ['account', 'oidc-identities'] })
  await nextTick()
  await fireEvent.click(button)
  expect(screen.queryByTestId('oidc-identity-link-form')).toBeNull()
  read.resolve(directory); await refresh
})
it('rejects a cancelled directory request before HTTP and a late success after identity change', async () => {
  const { client, rerender } = mount()
  await screen.findByText('Company')
  const entry = client.getQueryCache().find({ queryKey: ['account', 'oidc-identities'], exact: false })!
  const execute = entry.options.queryFn as (context: { signal: AbortSignal; queryKey: readonly unknown[] }) => Promise<unknown>
  const run = (context: { signal: AbortSignal }) => execute({ ...context, queryKey: entry.queryKey })
  const aborted = new AbortController(); aborted.abort()
  const before = vi.mocked(getOIDCIdentities).mock.calls.length
  await expect(run({ signal: aborted.signal })).rejects.toThrow('Identity unavailable')
  expect(getOIDCIdentities).toHaveBeenCalledTimes(before)
  await rerender({ userId: alice, active: false })
  await expect(run({ signal: new AbortController().signal })).rejects.toThrow('Identity unavailable')
  await rerender({ userId: alice, active: true })
  const read = deferred<OIDCIdentityDirectory>()
  vi.mocked(getOIDCIdentities).mockReturnValueOnce(read.promise)
  const late = run({ signal: new AbortController().signal })
  identity(client, bob)
  read.resolve(directory)
  await expect(late).rejects.toThrow('Identity directory unavailable')
})

it.each(['another-user', 'same-user-new-epoch'])('does not send a queued old query after %s becomes current', async transition => {
  const { client, rerender } = mount()
  await screen.findByText('Company')
  const entry = client.getQueryCache().find({ queryKey: ['account', 'oidc-identities'], exact: false })!
  const run = entry.options.queryFn as (context: { signal: AbortSignal; queryKey: readonly unknown[] }) => Promise<unknown>
  identity(client, '')
  const next = transition === 'another-user' ? bob : alice
  identity(client, next)
  await rerender({ userId: next, active: true })
  await waitFor(() => expect(getOIDCIdentities).toHaveBeenLastCalledWith(next))
  const calls = vi.mocked(getOIDCIdentities).mock.calls.length
  await expect(run({ signal: new AbortController().signal, queryKey: entry.queryKey })).rejects.toThrow('Identity unavailable')
  expect(getOIDCIdentities).toHaveBeenCalledTimes(calls)
})
it.each(['unmount', 'new-login'] as const)('a delayed session cleanup cannot route away after %s', async outcome => {
  const { client, unmount } = mount()
  await open(); await fill()
  const gate = deferred<void>()
  vi.spyOn(client, 'cancelQueries').mockReturnValue(gate.promise)
  requests.start.mockRejectedValue(new ApiClientError(401, 'private detail'))
  await submit()
  await waitFor(() => expect(client.getQueryData(['auth', 'me'])).toMatchObject({ user: { group: 'guest' } }))
  if (outcome === 'unmount') unmount()
  else identity(client, bob)
  gate.resolve(); await gate.promise; await nextTick()
  expect(state.replace).not.toHaveBeenCalled()
})

it.each(['current-login', 'same-user-relogin', 'different-user'] as const)('handles a cancelled start 401 only for its exact current identity %s', async outcome => {
  const request = deferred<{ authorizationUrl: string; expiresAt: string }>()
  requests.start.mockReturnValue(request.promise)
  const { client, rerender, emitted } = mount()
  await open(); await fill(); await submit()
  const input = vi.mocked(startOIDCIdentityLink).mock.calls[0]![2]
  await fireEvent.click(screen.getByText('oidcIdentityLink.cancel'))
  expect(input.currentPassword).toBe('')
  if (outcome !== 'current-login') {
    identity(client, '')
    const userId = outcome === 'same-user-relogin' ? alice : bob
    identity(client, userId)
    await rerender({ userId, active: true })
  }
  request.reject(new ApiClientError(401, 'private detail'))
  await request.promise.catch(() => undefined)
  await nextTick()
  if (outcome === 'current-login') {
    await waitFor(() => expect(state.replace).toHaveBeenCalledWith('/login?redirect=/profile'))
    expect(client.getQueryData(['auth', 'me'])).toMatchObject({ user: { group: 'guest' } })
    expect(emitted().sessionRevoked).toHaveLength(1)
  } else {
    expect(client.getQueryData(['auth', 'me'])).toMatchObject({ user: { id: outcome === 'same-user-relogin' ? alice : bob } })
    expect(state.replace).not.toHaveBeenCalled()
    expect(emitted().sessionRevoked).toBeUndefined()
  }
  expect(navigateOIDCIdentityLink).not.toHaveBeenCalled()
  expect(toast.error).not.toHaveBeenCalled()
})

it('ignores ordinary start feedback after cancellation while keeping the current identity', async () => {
  const request = deferred<{ authorizationUrl: string; expiresAt: string }>()
  requests.start.mockReturnValue(request.promise)
  const { client } = mount()
  await open(); await fill(); await submit()
  await fireEvent.click(screen.getByText('oidcIdentityLink.cancel'))
  request.reject(new ApiClientError(110101, 'private detail'))
  await request.promise.catch(() => undefined)
  await nextTick()
  expect(client.getQueryData(['auth', 'me'])).toMatchObject({ user: { id: alice } })
  expect(state.replace).not.toHaveBeenCalled()
  expect(navigateOIDCIdentityLink).not.toHaveBeenCalled()
  expect(toast.error).not.toHaveBeenCalled()
})
it('rejects an invalid unlink password and a queued cancelled unlink form', async () => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, providers: [{ ...directory.providers[0]!, linked: true }] })
  mount(); await fireEvent.click(await screen.findByText('oidcIdentityLink.unlink'))
  const form = screen.getByTestId('oidc-identity-unlink-form')
  await fireEvent.submit(form)
  await screen.findByText('oidcIdentityLink.invalidPassword')
  expect(unlinkOIDCIdentity).not.toHaveBeenCalled()
  await fill('pw'); await fireEvent.click(screen.getByText('oidcIdentityLink.cancel'))
  await fireEvent.submit(form)
  expect(unlinkOIDCIdentity).not.toHaveBeenCalled()
})
it('rechecks that the selected provider remains linked before sending unlink', async () => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, providers: [{ ...directory.providers[0]!, linked: true }] })
  const { client } = mount(); await fireEvent.click(await screen.findByText('oidcIdentityLink.unlink')); await fill('pw')
  const query = client.getQueryCache().find({ queryKey: ['account', 'oidc-identities'], exact: false })!
  client.setQueryData(query.queryKey, directory)
  await fireEvent.submit(screen.getByTestId('oidc-identity-unlink-form'))
  expect(unlinkOIDCIdentity).not.toHaveBeenCalled()
})
it('does not route or toast a late definitive unlink refusal for the previous account', async () => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, providers: [{ ...directory.providers[0]!, linked: true }] })
  const pending = deferred<{ unlinked: true }>(); requests.unlink.mockReturnValue(pending.promise)
  const view = mount(); await fireEvent.click(await screen.findByText('oidcIdentityLink.unlink')); await fill('pw')
  await fireEvent.submit(screen.getByTestId('oidc-identity-unlink-form'))
  identity(view.client, ''); identity(view.client, bob); await view.rerender({ userId: bob, active: true })
  pending.reject(new ApiClientError(110101, 'wrong password')); await pending.promise.catch(() => undefined); await nextTick()
  expect(toast.error).not.toHaveBeenCalled()
  expect(state.replace).not.toHaveBeenCalled()
  expect(hasOIDCIdentityUnknown(alice)).toBe(false)
})
it('rejects a queued recovery action after its unknown state was resolved', async () => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, providers: [{ ...directory.providers[0]!, linked: true }] })
  requests.unlink.mockRejectedValue(new Error('unlink response lost'))
  mount(); await fireEvent.click(await screen.findByText('oidcIdentityLink.unlink')); await fill('pw')
  await fireEvent.submit(screen.getByTestId('oidc-identity-unlink-form'))
  const button = await screen.findByText('oidcIdentityLink.prepareRecovery')
  expect(clearOIDCIdentityUnknown(alice, getCredentialOperationClaim(alice)!)).toBe(true)
  await fireEvent.click(button)
  expect(prepareOIDCIdentityUnlinkRecovery).not.toHaveBeenCalled()
  expect(executeOIDCIdentityUnlinkRecovery).not.toHaveBeenCalled()
})
it('rejects a queued restart after the original unknown operation was resolved', async () => {
  vi.mocked(getOIDCIdentities).mockResolvedValue({ ...directory, providers: [{ ...directory.providers[0]!, linked: true }] })
  requests.unlink.mockRejectedValue(new Error('unlink response lost'))
  mount(); await fireEvent.click(await screen.findByText('oidcIdentityLink.unlink')); await fill('pw')
  await fireEvent.submit(screen.getByTestId('oidc-identity-unlink-form'))
  await fireEvent.click(await screen.findByText('oidcIdentityLink.prepareRecovery'))
  await screen.findByText('oidcIdentityLink.recoveryPrepared')
  requests.execute.mockRejectedValueOnce(new ApiClientError(340106, 'conflict'))
  await fireEvent.click(screen.getByText('oidcIdentityLink.executeRecovery'))
  const button = await screen.findByText('oidcIdentityLink.restartRecovery')
  expect(clearOIDCIdentityUnknown(alice, getCredentialOperationClaim(alice)!)).toBe(true)
  await fireEvent.click(button)
  expect(getOIDCIdentityRecoveryOperation(alice)).toBeUndefined()
  expect(hasOIDCIdentityUnknown(alice)).toBe(false)
  expect(prepareOIDCIdentityUnlinkRecovery).toHaveBeenCalledTimes(1)
})
