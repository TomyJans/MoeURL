import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiClientError, ApiResponseDecodeError } from '@/shared/api/client'
import { clearOIDCIdentityUnknown, getCredentialOperationClaim, hasOIDCIdentityUnknown, hasOIDCIdentityUnknownForEpoch, startOIDCIdentityLink, unlinkOIDCIdentity, claimCredentialOperation, markCredentialOperationUnknown } from '@/entities/oidc/identity-link'
import { changePassword, getPasswordStatus } from './password'

let owner = { userId: '', epoch: 1 }
let ownerSequence = 396
beforeEach(() => { owner = { userId: `00000000-0000-4000-8000-${String(ownerSequence++).padStart(12, '0')}`, epoch: 1 } })

/** Supplies an untrusted response through the real authenticated HTTP client. */
function respond(data: unknown, code = 0, status = 200) {
  const fetcher = vi.fn(async () => new Response(JSON.stringify({ code, message: 'private server detail', data, meta: {} }), { status }))
  vi.stubGlobal('fetch', fetcher)
  return fetcher
}

afterEach(() => { const claim = getCredentialOperationClaim(owner.userId); if (claim?.unknown) clearOIDCIdentityUnknown(owner.userId, claim); vi.unstubAllGlobals() })

describe('password API', () => {
  it('rejects a missing owner before sending credentials', async () => {
    const fetcher = respond({ changed: true })
    const input = { currentPassword: 'old', newPassword: 'password' }
    await expect(changePassword(input, undefined as never)).rejects.toMatchObject({ code: 100001 })
    await expect(changePassword(input, { userId: '', epoch: 1 })).rejects.toMatchObject({ code: 100001 })
    expect(fetcher).not.toHaveBeenCalled()
  })
  it('rejects a password write when the same owner already has a credential claim', async () => {
    const fetcher = respond({ changed: true })
    const claimed = claimCredentialOperation(owner, 'unlink')
    await expect(changePassword({ currentPassword: 'old', newPassword: 'password' }, owner)).rejects.toMatchObject({ code: 100001 })
    expect(fetcher).not.toHaveBeenCalled()
    expect(getCredentialOperationClaim(owner.userId)).toBe(claimed)
  })
  it.each(['network', '500', 'json', 'envelope', 'dto'])('keeps the original owner unknown for uncertain password outcome %s', async kind => {
    vi.stubGlobal('fetch', vi.fn(async () => {
      if (kind === 'network') throw new Error('connection lost')
      if (kind === '500') return new Response('{}', { status: 500 })
      if (kind === 'json') return new Response('bad json')
      if (kind === 'envelope') return new Response(JSON.stringify({ code: '0', message: 'OK', data: {}, meta: {} }))
      return new Response(JSON.stringify({ code: 0, message: 'OK', data: { changed: true, private: true }, meta: {} }))
    }))
    await expect(changePassword({ currentPassword: 'old', newPassword: 'password' }, owner)).rejects.toThrow()
    expect(hasOIDCIdentityUnknownForEpoch(owner.userId, 999)).toBe(true)
    expect(getCredentialOperationClaim(owner.userId)).toMatchObject({ ...owner, kind: 'password', unknown: true })
  })
  it('claims password before HTTP and blocks reverse link and unlink writes', async () => {
    let complete!: (response: Response) => void
    const fetcher = vi.fn(() => new Promise<Response>(resolve => { complete = resolve }))
    vi.stubGlobal('fetch', fetcher)
    const password = changePassword({ currentPassword: 'old', newPassword: 'password' }, owner)
    await expect(startOIDCIdentityLink(owner.userId, 'company', {}, owner.epoch)).rejects.toMatchObject({ code: 100001 })
    await expect(unlinkOIDCIdentity(owner.userId, 'company', { currentPassword: 'old' }, owner.epoch)).rejects.toMatchObject({ code: 100001 })
    expect(fetcher).toHaveBeenCalledTimes(1)
    complete(new Response(JSON.stringify({ code: 0, message: 'OK', data: { changed: true }, meta: {} })))
    await password
    expect(getCredentialOperationClaim(owner.userId)).toBeUndefined()
  })
  it('releases deterministic business rejection despite forged unknown metadata', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ code: 100001, message: 'denied', data: null, meta: { unknown: true, status: 500 } }))))
    await expect(changePassword({ currentPassword: 'old', newPassword: 'password' }, owner)).rejects.toMatchObject({ code: 100001 })
    expect(hasOIDCIdentityUnknown(owner.userId)).toBe(false)
    expect(getCredentialOperationClaim(owner.userId)).toBeUndefined()
  })
  it('does not let an old recovery receipt clear a newer unknown claim', () => {
    const old = claimCredentialOperation(owner, 'unlink')!
    markCredentialOperationUnknown(old)
    expect(clearOIDCIdentityUnknown(owner.userId, old)).toBe(true)
    const next = claimCredentialOperation({ ...owner, epoch: 2 }, 'password')!
    markCredentialOperationUnknown(next)
    expect(clearOIDCIdentityUnknown(owner.userId, old)).toBe(false)
    expect(hasOIDCIdentityUnknown(owner.userId)).toBe(true)
  })
  it.each([true, false])('loads the strict availability flag %s', async (canChangePassword) => {
    const fetcher = respond({ canChangePassword })
    await expect(getPasswordStatus()).resolves.toEqual({ canChangePassword })
    expect(fetcher).toHaveBeenCalledWith('/api/v1/auth/password/status', expect.objectContaining({ method: 'GET', credentials: 'include' }))
  })

  it('posts only the original credentials and accepts a confirmed change', async () => {
    const fetcher = respond({ changed: true })
    const input = { currentPassword: ' old ', newPassword: '  特殊"\\$<>&密码  ' }
    await expect(changePassword(input, owner)).resolves.toEqual({ changed: true })
    expect(fetcher).toHaveBeenCalledWith('/api/v1/auth/password/change', expect.objectContaining({ method: 'POST', credentials: 'include', body: JSON.stringify(input) }))
    expect((fetcher.mock.calls[0] as unknown as [string, RequestInit])[1].headers).toEqual({ Accept: 'application/json', 'Content-Type': 'application/json' })
  })

  it.each([{}, null, { canChangePassword: 'true' }, { canChangePassword: true, extra: false }])('rejects malformed status %j', async (data) => {
    respond(data)
    await expect(getPasswordStatus()).rejects.toMatchObject({ code: 100001 })
  })

  it.each([{}, null, { changed: false }, { changed: true, extra: false }])('rejects unconfirmed change %j', async (data) => {
    respond(data)
    await expect(changePassword({ currentPassword: 'old', newPassword: 'password' }, owner)).rejects.toBeInstanceOf(ApiClientError)
    expect(hasOIDCIdentityUnknown(owner.userId)).toBe(true)
    expect(getCredentialOperationClaim(owner.userId)).toMatchObject({ ...owner, kind: 'password', unknown: true })
  })

  it('classifies a malformed change DTO as a trusted decode failure', async () => {
    respond({ changed: false })
    await expect(changePassword({ currentPassword: 'old', newPassword: 'password' }, owner)).rejects.toBeInstanceOf(ApiResponseDecodeError)
  })

  it.each([100001, 110101, 110103, 110105, 900000])('preserves business failure %s', async (code) => {
    respond(null, code)
    await expect(changePassword({ currentPassword: 'old', newPassword: 'password' }, owner)).rejects.toMatchObject({ code })
  })

  it('preserves the shared HTTP 401 mapping for expired sessions', async () => {
    respond(null, 110101, 401)
    await expect(getPasswordStatus()).rejects.toMatchObject({ code: 401 })
  })
})
