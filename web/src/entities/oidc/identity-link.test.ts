import { afterEach, describe, expect, it, vi } from 'vitest'
import { apiGet, apiPost } from '@/shared/api/client'
import { getOIDCIdentities, startOIDCIdentityLink, navigateOIDCIdentityLink, validateAuthorizationURL, unlinkOIDCIdentity, prepareOIDCIdentityUnlinkRecovery, executeOIDCIdentityUnlinkRecovery, clearOIDCIdentityUnknown, setOIDCIdentityInFlight, hasOIDCIdentityUnknown } from './identity-link'

vi.mock('@/shared/api/client', async importOriginal => ({ ...await importOriginal<typeof import('@/shared/api/client')>(), apiGet: vi.fn(), apiPost: vi.fn() }))
const user = '00000000-0000-4000-8000-000000000096'
const provider = { key: 'company', displayName: 'Company', available: true, linked: false }
const envelope = (data: unknown) => ({ code: 0, message: 'OK', meta: {}, data })
afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals() })

describe('OIDC identity linking API', () => {
  it('posts unlink and exact recovery contracts with identity header and blocks link while unresolved', async () => {
    clearOIDCIdentityUnknown(user)
    vi.mocked(apiPost).mockResolvedValueOnce(envelope({ unlinked: true }))
    await expect(unlinkOIDCIdentity(user, 'company', { currentPassword: 'old' })).resolves.toEqual({ unlinked: true })
    expect(apiPost).toHaveBeenLastCalledWith('/account/oidc/company/unlink', { currentPassword: 'old' }, undefined, { 'X-MoeURL-Expected-User-ID': user })
    setOIDCIdentityInFlight(user, true)
    await expect(startOIDCIdentityLink(user, 'company', {})).rejects.toMatchObject({ code: 100001 })
    vi.mocked(apiPost).mockResolvedValueOnce(envelope({ operationId: 'd9428888-122b-4d2b-9000-1a2b3c4d5e6f', expiresAt: '2026-12-30T00:05:00Z' }))
    const prepared = await prepareOIDCIdentityUnlinkRecovery(user)
    expect(apiPost).toHaveBeenLastCalledWith('/account/oidc/unlink/recovery/prepare', {}, undefined, { 'X-MoeURL-Expected-User-ID': user })
    vi.mocked(apiPost).mockResolvedValueOnce(envelope({ recovered: true }))
    await expect(executeOIDCIdentityUnlinkRecovery(user, prepared.operationId)).resolves.toEqual({ recovered: true })
    expect(apiPost).toHaveBeenLastCalledWith('/account/oidc/unlink/recovery/execute', { operationId: prepared.operationId }, undefined, { 'X-MoeURL-Expected-User-ID': user })
    expect(hasOIDCIdentityUnknown(user)).toBe(true)
    clearOIDCIdentityUnknown(user)
  })
  it('reads strict directory with one expected identity header', async () => {
    vi.mocked(apiGet).mockResolvedValue(envelope({ canLink: true, canUnlink: true, requiresPassword: true, reauthenticationRequired: false, providers: [provider] }))
    await expect(getOIDCIdentities(user)).resolves.toEqual({ canLink: true, canUnlink: true, requiresPassword: true, reauthenticationRequired: false, providers: [provider] })
    expect(apiGet).toHaveBeenLastCalledWith('/account/oidc/identities', { 'X-MoeURL-Expected-User-ID': user })
  })
  it.each([
    { canLink: true, canUnlink: true, requiresPassword: true, reauthenticationRequired: false, providers: [provider], subject: 'private' },
    { canLink: true, canUnlink: true, requiresPassword: true, reauthenticationRequired: false, providers: [{ ...provider, email: 'private' }] },
    { canLink: true, canUnlink: true, requiresPassword: true, reauthenticationRequired: false, providers: [provider, provider] },
    { canLink: true, canUnlink: true, requiresPassword: true, reauthenticationRequired: false, providers: [{ ...provider, key: '../bad' }] },
    { canLink: true, canUnlink: true, requiresPassword: true, reauthenticationRequired: false, providers: [{ ...provider, available: 'true' }] },
    { providers: [] },
  ])('rejects malformed or private directory fields %#', async data => {
    vi.mocked(apiGet).mockResolvedValue(envelope(data))
    await expect(getOIDCIdentities(user)).rejects.toMatchObject({ code: 100001, message: 'Invalid identity linking response' })
  })
  it('preserves the raw password and parses only an ephemeral navigation response', async () => {
    const result = { authorizationUrl: 'https://id.example/authorize?state=ephemeral', expiresAt: '2026-12-30T00:05:00Z' }
    vi.mocked(apiPost).mockResolvedValue(envelope(result))
    await expect(startOIDCIdentityLink(user, 'company', { currentPassword: ' old 密码 ' })).resolves.toEqual(result)
    expect(apiPost).toHaveBeenLastCalledWith('/account/oidc/company/link/start', { currentPassword: ' old 密码 ' }, undefined, { 'X-MoeURL-Expected-User-ID': user })
  })
  it.each(['', 'no-uuid', 'AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA'])('rejects invalid expected user before HTTP %#', async id => {
    const get = vi.mocked(apiGet).mockClear()
    await expect(getOIDCIdentities(id)).rejects.toMatchObject({ code: 100001 })
    expect(get).not.toHaveBeenCalled()
  })
  it.each([
    { authorizationUrl: 'https://id.example/', expiresAt: 'invalid' },
    { authorizationUrl: 'javascript:alert(1)', expiresAt: '2026-12-30T00:05:00Z' },
    { authorizationUrl: 'https://id.example/', expiresAt: '2026-12-30T00:05:00Z', subject: 'private' },
  ])('does not expose malformed start response details %#', async data => {
    vi.mocked(apiPost).mockResolvedValue(envelope(data))
    await expect(startOIDCIdentityLink(user, 'company', { currentPassword: 'old' })).rejects.toMatchObject({ code: 100001, message: 'Invalid identity linking response' })
  })
  it.each(['javascript:alert(1)', '/relative', '//id.example/', 'https://user:pass@id.example/', 'https://id.example/#secret', 'https://id.example/\nfoo', 'http://id.example/', ' https://id.example/', 'https:\\id.example/'])('rejects unsafe navigation %#', value => {
    expect(() => validateAuthorizationURL(value, false)).toThrow()
  })
  it('allows HTTPS and development loopback HTTP only', () => {
    expect(validateAuthorizationURL('https://id.example/authorize?state=once', false)).toBe('https://id.example/authorize?state=once')
    for (const host of ['127.0.0.1', '127.10.20.30', '[::1]', 'localhost']) expect(validateAuthorizationURL(`http://${host}:19000/authorize`, true)).toContain('/authorize')
    expect(() => validateAuthorizationURL('http://127.0.0.1/', false)).toThrow()
    expect(() => validateAuthorizationURL('http://example.com/', true)).toThrow()
    expect(() => validateAuthorizationURL('http://127.0.0.1.example.com/', true)).toThrow()
  })
  it('performs one full page navigation using the validated URL', () => {
    const assign = vi.fn()
    navigateOIDCIdentityLink('https://id.example/authorize', assign)
    expect(assign).toHaveBeenCalledExactlyOnceWith('https://id.example/authorize')
    expect(() => navigateOIDCIdentityLink('javascript:alert(1)', assign)).toThrow()
    expect(assign).toHaveBeenCalledTimes(1)
  })
  it('uses the real window navigation boundary by default', () => {
    const assign = vi.fn()
    vi.stubGlobal('window', { location: { assign } })
    navigateOIDCIdentityLink('https://id.example/authorize')
    expect(assign).toHaveBeenCalledExactlyOnceWith('https://id.example/authorize')
  })
  it('rejects an invalid provider before sending a password', async () => {
    vi.mocked(apiPost).mockClear()
    await expect(startOIDCIdentityLink(user, '../invalid', { currentPassword: 'secret' })).rejects.toMatchObject({ code: 100001 })
    expect(apiPost).not.toHaveBeenCalled()
    expect(() => validateAuthorizationURL('https://')).toThrow()
    expect(() => validateAuthorizationURL('https://user@id.example/')).toThrow()
    expect(() => validateAuthorizationURL('https://:pass@id.example/')).toThrow()
  })
})
