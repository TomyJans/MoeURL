import { cleanup, fireEvent, screen, waitFor } from '@testing-library/vue'
import { afterEach, expect, it, vi } from 'vitest'
import { setImmediate } from 'node:timers'
import { batchAlice, batchManager, membershipResponse, mountBatchMembership } from '@/test/user-batch-group'

const navigation = vi.hoisted(() => ({ replace: vi.fn() }))
vi.mock('vue-router', async importOriginal => ({ ...await importOriginal<typeof import('vue-router')>(), useRouter: () => ({ replace: navigation.replace }) }))

let view: ReturnType<typeof mountBatchMembership> | undefined
afterEach(() => { cleanup(); view?.client.clear(); vi.unstubAllGlobals(); navigation.replace.mockReset() })

for (const sample of [
  { locale: 'en' as const, more: 'More actions', notice: 'Resetting the password signs this account out on all devices and cancels pending identity links.' },
  { locale: 'zh-CN' as const, more: '更多操作', notice: '重置密码将退出该账号的所有设备，并使未完成的身份绑定失效。' },
]) {
  it('explains password reset session revocation before writing in ' + sample.locale, async () => {
    view = mountBatchMembership({ users: [batchAlice], locale: sample.locale })
    await screen.findByText('alice')
    await fireEvent.click(screen.getByRole('button', { name: sample.more }))
    expect(await screen.findByText(sample.notice)).toBeTruthy()
    expect(view.state.writes).toHaveLength(0)
  })
}

/** Supplies a real page and one controllable HTTP response without replacing identity handling. */
async function startReset(self = true) {
  let complete!: (response: Response) => void
  const response = new Promise<Response>(resolve => { complete = resolve })
  const target = self ? { ...batchAlice, ...batchManager, builtin: false, status: 'active' as const, supplementalGroups: [] } : batchAlice
  view = mountBatchMembership({ users: [target], overrides: { '/api/v1/admin/user/reset-password': () => response } })
  await screen.findByText(target.username)
  await fireEvent.click(screen.getByRole('button', { name: 'More actions' }))
  await fireEvent.update(screen.getByLabelText('New password'), 'replacement-password')
  await fireEvent.click(screen.getByRole('button', { name: 'Reset password' }))
  await waitFor(() => expect(view!.state.writes).toHaveLength(1))
  return { complete, response }
}

it('retires the current identity and navigates to login after an administrator resets their own password', async () => {
  const pending = await startReset()
  pending.complete(membershipResponse({ reset: true }))
  await waitFor(() => expect(navigation.replace).toHaveBeenCalledWith('/login?redirect=/admin/user'))
  expect(view!.client.getQueryData(['auth', 'me'])).toMatchObject({ user: { id: '', group: 'guest', permissions: [] } })
  expect(view!.state.requests.filter(path => path.startsWith('/api/v1/admin/user/list?'))).toHaveLength(1)
})

it('keeps the administrator signed in after resetting another account', async () => {
  const pending = await startReset(false)
  pending.complete(membershipResponse({ reset: true }))
  await waitFor(() => expect(view!.state.requests.filter(path => path.startsWith('/api/v1/admin/user/list?'))).toHaveLength(2))
  expect(view!.client.getQueryData(['auth', 'me'])).toEqual({ user: batchManager })
  expect(navigation.replace).not.toHaveBeenCalled()
})

for (const sameAccount of [false, true]) {
  it('ignores late self-reset success after ' + (sameAccount ? 'the same account enters a new login epoch' : 'another account signs in'), async () => {
    const pending = await startReset()
    const next = sameAccount ? { ...batchManager } : { ...batchManager, id: batchAlice.id, username: 'replacement-admin' }
    view!.client.setQueryData(['auth', 'me'], { user: { id: '', username: 'guest', group: 'guest', permissions: [] } })
    view!.client.setQueryData(['auth', 'me'], { user: next })
    pending.complete(membershipResponse({ reset: true }))
    await pending.response
    await new Promise<void>(resolve => setImmediate(resolve))
    expect(view!.client.getQueryData(['auth', 'me'])).toEqual({ user: next })
    expect(navigation.replace).not.toHaveBeenCalled()
  })
}

it('keeps the current identity when a self-reset fails', async () => {
  const pending = await startReset()
  pending.complete(membershipResponse(null, 900000))
  await waitFor(() => expect(screen.getByRole('button', { name: 'Reset password' })).toHaveProperty('disabled', false))
  expect(view!.client.getQueryData(['auth', 'me'])).toEqual({ user: batchManager })
  expect(navigation.replace).not.toHaveBeenCalled()
})

// A completed self-reset revokes application identity even after its originating page is gone.
it('retires the current identity after an unmounted page receives self-reset success without navigating', async () => {
  const pending = await startReset()
  view!.unmount()
  pending.complete(membershipResponse({ reset: true }))
  await waitFor(() => expect(view!.client.getQueryData(['auth', 'me'])).toMatchObject({ user: { id: '', group: 'guest', permissions: [] } }))
  expect(view!.state.requests.filter(path => path.startsWith('/api/v1/admin/user/list?'))).toHaveLength(1)
  expect(navigation.replace).not.toHaveBeenCalled()
})

for (const sameAccount of [false, true]) {
  it('preserves a replacement identity after unmounted self-reset success when ' + (sameAccount ? 'the same account starts a new epoch' : 'another account signs in'), async () => {
    const pending = await startReset()
    view!.unmount()
    const next = sameAccount ? { ...batchManager } : { ...batchManager, id: batchAlice.id, username: 'replacement-admin' }
    view!.client.setQueryData(['auth', 'me'], { user: { id: '', username: 'guest', group: 'guest', permissions: [] } })
    view!.client.setQueryData(['auth', 'me'], { user: next })
    pending.complete(membershipResponse({ reset: true }))
    await pending.response
    await new Promise<void>(resolve => setImmediate(resolve))
    expect(view!.client.getQueryData(['auth', 'me'])).toEqual({ user: next })
    expect(navigation.replace).not.toHaveBeenCalled()
  })
}

it('retires a successful self-reset identity even when administrator permission changed during the request', async () => {
  const pending = await startReset()
  view!.client.setQueryData(['auth', 'me'], { user: { ...batchManager, permissions: [] } })
  pending.complete(membershipResponse({ reset: true }))
  await waitFor(() => expect(view!.client.getQueryData(['auth', 'me'])).toMatchObject({ user: { id: '', group: 'guest', permissions: [] } }))
  expect(navigation.replace).toHaveBeenCalledWith('/login?redirect=/admin/user')
  expect(view!.state.requests.filter(path => path.startsWith('/api/v1/admin/user/list?'))).toHaveLength(1)
})
