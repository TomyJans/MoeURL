import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { apiGet, apiPost } from '@/shared/api/client'
import { ApiClientError, ApiResponseDecodeError } from '@/shared/api/client'
import { getOIDCIdentities, startOIDCIdentityLink, navigateOIDCIdentityLink, validateAuthorizationURL, unlinkOIDCIdentity, prepareOIDCIdentityUnlinkRecovery, executeOIDCIdentityUnlinkRecovery, clearOIDCIdentityUnknown, setOIDCIdentityInFlight, hasOIDCIdentityUnknown, claimCredentialOperation, getCredentialOperationClaim, releaseCredentialOperation } from './identity-link'
import { clearOIDCIdentityRecoveryStatus, discardOIDCIdentityRecoveryOperation, getOIDCIdentityRecoveryOperation, getOIDCIdentityRecoveryStatus, hasOIDCIdentityRecoveryExecuteUnknown, markCredentialOperationUnknown, restartOIDCIdentityRecovery, setOIDCIdentityRecoveryExecuteUnknown, setOIDCIdentityRecoveryStatus } from './identity-link'
import { clearOIDCIdentityInFlight, clearOIDCIdentityInFlightForEpoch, setOIDCIdentityRecoveryInFlight, setOIDCIdentityRecoveryOperation, hasOIDCIdentityRecoveryOperation } from './identity-link'

vi.mock('@/shared/api/client', async importOriginal => ({ ...await importOriginal<typeof import('@/shared/api/client')>(), apiGet: vi.fn(), apiPost: vi.fn() }))
let user = ''
let ownerSequence = 901
beforeEach(() => { user = `00000000-0000-4000-8000-${String(ownerSequence++).padStart(12, '0')}` })
const provider = { key: 'company', displayName: 'Company', available: true, linked: false }
const envelope = (data: unknown) => ({ code: 0, message: 'OK', meta: {}, data })
afterEach(() => { const claim = getCredentialOperationClaim(user); if (claim?.unknown) clearOIDCIdentityUnknown(user, claim); else if (claim) releaseCredentialOperation(claim); vi.restoreAllMocks(); vi.unstubAllGlobals() })

describe('OIDC identity linking API', () => {
  it('requires both expected and current unlink claims to be unknown before clearing', () => {
    const claim = claimCredentialOperation({ userId: user, epoch: 50 }, 'unlink')!
    expect(clearOIDCIdentityUnknown(user, claim)).toBe(false)
    expect(getCredentialOperationClaim(user)).toBe(claim)
    markCredentialOperationUnknown(claim)
    const expectedKnown = { ...claim, unknown: false }
    expect(clearOIDCIdentityUnknown(user, expectedKnown)).toBe(false)
    expect(getCredentialOperationClaim(user)).toBe(claim)
    expect(clearOIDCIdentityUnknown(user, claim)).toBe(true)
    expect(getCredentialOperationClaim(user)).toBeUndefined()
  })
  it('returns release success only for the current non-unknown token', () => {
    const first = claimCredentialOperation({ userId: user, epoch: 51 }, 'link')!
    expect(releaseCredentialOperation(first)).toBe(true)
    expect(releaseCredentialOperation(first)).toBe(false)
    const next = claimCredentialOperation({ userId: user, epoch: 52 }, 'password')!
    expect(releaseCredentialOperation(first)).toBe(false)
    markCredentialOperationUnknown(next)
    expect(releaseCredentialOperation(next)).toBe(false)
    expect(getCredentialOperationClaim(user)).toBe(next)
    expect(clearOIDCIdentityUnknown(user, undefined as never)).toBe(false)
    expect(getCredentialOperationClaim(user)).toBe(next)
  })
  it.each(['password', 'link'] as const)('rejects direct unlink recovery APIs for a %s unknown claim', async kind => {
    const claim = claimCredentialOperation({ userId: user, epoch: 44 }, kind)!
    markCredentialOperationUnknown(claim)
    const id = 'd9428888-122b-4d2b-9000-1a2b3c4d5e6f'
    setOIDCIdentityRecoveryOperation(user, id)
    const callsBefore = vi.mocked(apiPost).mock.calls.length
    await expect(prepareOIDCIdentityUnlinkRecovery(user, claim)).rejects.toMatchObject({ code: 100001 })
    await expect(executeOIDCIdentityUnlinkRecovery(user, id, claim)).rejects.toMatchObject({ code: 100001 })
    expect(restartOIDCIdentityRecovery(user)).toBe(false)
    expect(discardOIDCIdentityRecoveryOperation(user, claim)).toBe(false)
    expect(clearOIDCIdentityUnknown(user, claim)).toBe(false)
    expect(clearOIDCIdentityRecoveryStatus(user, claim)).toBe(false)
    expect(vi.mocked(apiPost)).toHaveBeenCalledTimes(callsBefore)
    expect(getCredentialOperationClaim(user)).toBe(claim)
    expect(hasOIDCIdentityUnknown(user)).toBe(true)
    expect(getOIDCIdentityRecoveryOperation(user)).toBe(id)
  })
  it('ignores stale unknown markers and recovery execute updates', () => {
    const old = claimCredentialOperation({ userId: user, epoch: 1 }, 'unlink')!
    markCredentialOperationUnknown(old)
    expect(clearOIDCIdentityUnknown(user, old)).toBe(true)
    const current = claimCredentialOperation({ userId: user, epoch: 2 }, 'password')!
    markCredentialOperationUnknown(old)
    setOIDCIdentityRecoveryExecuteUnknown(user, true, old)
    expect(getCredentialOperationClaim(user)).toBe(current)
    expect(hasOIDCIdentityUnknown(user)).toBe(false)
    expect(hasOIDCIdentityRecoveryExecuteUnknown(user)).toBe(false)
    setOIDCIdentityRecoveryExecuteUnknown(user, true)
    expect(hasOIDCIdentityRecoveryExecuteUnknown(user)).toBe(true)
  })
  it('does not discard a newer recovery operation through a stale claim', () => {
    const old = claimCredentialOperation({ userId: user, epoch: 1 }, 'unlink')!
    markCredentialOperationUnknown(old)
    setOIDCIdentityRecoveryOperation(user, 'd9428888-122b-4d2b-9000-1a2b3c4d5e6f')
    expect(clearOIDCIdentityUnknown(user, old)).toBe(true)

    const current = claimCredentialOperation({ userId: user, epoch: 2 }, 'password')!
    markCredentialOperationUnknown(current)
    setOIDCIdentityRecoveryOperation(user, 'd9428888-122b-4d2b-9000-1a2b3c4d5e60')

    expect(discardOIDCIdentityRecoveryOperation(user, old)).toBe(false)
    expect(getCredentialOperationClaim(user)).toBe(current)
    expect(getOIDCIdentityRecoveryOperation(user)).toBe('d9428888-122b-4d2b-9000-1a2b3c4d5e60')
  })
  it('rejects invalid unlink provider before sending a request', async () => {
    vi.mocked(apiPost).mockClear()
    await expect(unlinkOIDCIdentity(user, '../bad', { currentPassword: 'old' })).rejects.toMatchObject({ code: 100001 })
    expect(apiPost).not.toHaveBeenCalled()
  })
  it('decodes malformed recovery prepare DTO and resets in-flight state', async () => {
    const claim = claimCredentialOperation({ userId: user, epoch: 9 }, 'unlink')!
    markCredentialOperationUnknown(claim)
    vi.mocked(apiPost).mockResolvedValueOnce(envelope({ operationId: 'invalid', expiresAt: '2026-12-30T00:05:00Z' }))
    await expect(prepareOIDCIdentityUnlinkRecovery(user, claim)).rejects.toBeInstanceOf(ApiResponseDecodeError)
    expect(getOIDCIdentityRecoveryOperation(user)).toBeUndefined()
    expect(hasOIDCIdentityRecoveryExecuteUnknown(user)).toBe(false)
  })
  it('clears only matching in-flight epochs and observes recovery guards', () => {
    clearOIDCIdentityInFlight(user)
    clearOIDCIdentityInFlightForEpoch(user, 3)
    setOIDCIdentityInFlight(user, false, 3)
    clearOIDCIdentityInFlightForEpoch(user, 4)
    expect(getCredentialOperationClaim(user)).toMatchObject({ userId: user, epoch: 3 })
    clearOIDCIdentityInFlightForEpoch(user, 3)
    expect(getCredentialOperationClaim(user)).toBeUndefined()
    setOIDCIdentityInFlight(user, false, 5)
    clearOIDCIdentityInFlight(user)
    expect(getCredentialOperationClaim(user)).toBeUndefined()
    setOIDCIdentityRecoveryInFlight(user, true)
    expect(claimCredentialOperation({ userId: user, epoch: 5 }, 'password')).toBeUndefined()
    setOIDCIdentityRecoveryInFlight(user, false)
    expect(claimCredentialOperation({ userId: user, epoch: 5 }, 'password')).toBeTruthy()
    setOIDCIdentityRecoveryOperation(user, '')
    expect(hasOIDCIdentityRecoveryOperation(user)).toBe(false)
  })
  it.each(['definite', 'uncertain', 'malformed'] as const)('retains the selected recovery ID after %s execution failure', async outcome => {
    const claim = claimCredentialOperation({ userId: user, epoch: 7 }, 'unlink')!
    markCredentialOperationUnknown(claim)
    const id = 'd9428888-122b-4d2b-9000-1a2b3c4d5e6f'
    setOIDCIdentityRecoveryOperation(user, id)
    if (outcome === 'malformed') vi.mocked(apiPost).mockResolvedValueOnce(envelope({ recovered: false }))
    else vi.mocked(apiPost).mockRejectedValueOnce(outcome === 'definite' ? new ApiClientError(340106, 'conflict') : new Error('lost response'))
    await expect(executeOIDCIdentityUnlinkRecovery(user, id, claim)).rejects.toThrow()
    expect(hasOIDCIdentityRecoveryExecuteUnknown(user)).toBe(outcome !== 'definite')
    expect(getOIDCIdentityRecoveryOperation(user)).toBe(id)
  })
  it('ignores a late execution failure after a newer claim is installed', async () => {
    const old = claimCredentialOperation({ userId: user, epoch: 1 }, 'unlink')!
    markCredentialOperationUnknown(old)
    const id = 'd9428888-122b-4d2b-9000-1a2b3c4d5e6f'
    setOIDCIdentityRecoveryOperation(user, id)
    let reject!: (error: Error) => void
    vi.mocked(apiPost).mockReturnValueOnce(new Promise((_resolve, no) => { reject = no }))
    const pending = executeOIDCIdentityUnlinkRecovery(user, id, old)
    clearOIDCIdentityUnknown(user, old)
    const next = claimCredentialOperation({ userId: user, epoch: 2 }, 'password')!
    reject(new Error('lost old response'))
    await expect(pending).rejects.toThrow('lost old response')
    expect(getCredentialOperationClaim(user)).toBe(next)
    expect(hasOIDCIdentityRecoveryExecuteUnknown(user)).toBe(false)
  })
  it('serializes prepare and execute, binds one selected ID, and preserves unknown execute across reentry', async () => {
    vi.mocked(apiPost).mockClear()
    const claim = claimCredentialOperation({ userId: user, epoch: 3 }, 'unlink')!
    markCredentialOperationUnknown(claim)
    const id = 'd9428888-122b-4d2b-9000-1a2b3c4d5e6f'
    let prepared!: (value: ReturnType<typeof envelope>) => void
    vi.mocked(apiPost).mockReturnValueOnce(new Promise(resolve => { prepared = resolve }))
    const prepare = prepareOIDCIdentityUnlinkRecovery(user, claim)
    await expect(prepareOIDCIdentityUnlinkRecovery(user, claim)).rejects.toMatchObject({ code: 100001 })
    expect(apiPost).toHaveBeenCalledTimes(1)
    prepared(envelope({ operationId: id, expiresAt: '2026-12-30T00:05:00Z' })); await prepare
    await expect(prepareOIDCIdentityUnlinkRecovery(user, claim)).rejects.toMatchObject({ code: 100001 })
    await expect(executeOIDCIdentityUnlinkRecovery(user, 'd9428888-122b-4d2b-9000-1a2b3c4d5e60', claim)).rejects.toMatchObject({ code: 100001 })
    expect(apiPost).toHaveBeenCalledTimes(1)
    let rejectExecute!: (error: Error) => void
    vi.mocked(apiPost).mockReturnValueOnce(new Promise((_resolve, reject) => { rejectExecute = reject }))
    const execute = executeOIDCIdentityUnlinkRecovery(user, id, claim)
    await expect(executeOIDCIdentityUnlinkRecovery(user, id, claim)).rejects.toMatchObject({ code: 100001 })
    expect(apiPost).toHaveBeenCalledTimes(2)
    rejectExecute(new Error('lost response')); await expect(execute).rejects.toThrow()
    expect(hasOIDCIdentityRecoveryExecuteUnknown(user)).toBe(true)
    expect(discardOIDCIdentityRecoveryOperation(user, claim)).toBe(false)
    await expect(prepareOIDCIdentityUnlinkRecovery(user, claim)).rejects.toMatchObject({ code: 100001 })
    expect(getOIDCIdentityRecoveryOperation(user)).toBe(id)
  })
  it('allows explicit discard after a definite conflict while retaining the unknown credential owner', async () => {
    const claim = claimCredentialOperation({ userId: user, epoch: 4 }, 'unlink')!
    markCredentialOperationUnknown(claim)
    vi.mocked(apiPost).mockResolvedValueOnce(envelope({ operationId: 'd9428888-122b-4d2b-9000-1a2b3c4d5e6f', expiresAt: '2026-12-30T00:05:00Z' }))
    const ticket = await prepareOIDCIdentityUnlinkRecovery(user, claim)
    vi.mocked(apiPost).mockRejectedValueOnce(new ApiClientError(340106, 'conflict'))
    await expect(executeOIDCIdentityUnlinkRecovery(user, ticket.operationId, claim)).rejects.toMatchObject({ code: 340106 })
    expect(discardOIDCIdentityRecoveryOperation(user, claim)).toBe(true)
    expect(hasOIDCIdentityUnknown(user)).toBe(true)
    vi.mocked(apiPost).mockResolvedValueOnce(envelope({ operationId: 'd9428888-122b-4d2b-9000-1a2b3c4d5e60', expiresAt: '2026-12-30T00:05:00Z' }))
    await expect(prepareOIDCIdentityUnlinkRecovery(user, claim)).resolves.toMatchObject({ operationId: 'd9428888-122b-4d2b-9000-1a2b3c4d5e60' })
  })
  it('clears execute uncertainty only after owner-scoped 340106 and rejects stale-claim mutation', async () => {
    const claim = claimCredentialOperation({ userId: user, epoch: 31 }, 'unlink')!
    markCredentialOperationUnknown(claim)
    const oldID = 'd9428888-122b-4d2b-9000-1a2b3c4d5e6f'
    setOIDCIdentityRecoveryOperation(user, oldID)
    setOIDCIdentityRecoveryExecuteUnknown(user, true, claim)

    vi.mocked(apiPost).mockRejectedValueOnce(new ApiClientError(340106, 'conflict'))
    await expect(executeOIDCIdentityUnlinkRecovery(user, oldID, claim)).rejects.toMatchObject({ code: 340106 })
    expect(hasOIDCIdentityUnknown(user)).toBe(true)
    expect(hasOIDCIdentityRecoveryExecuteUnknown(user)).toBe(false)
    expect(getOIDCIdentityRecoveryStatus(user)).toEqual({ error: false, conflict: true })
    expect(restartOIDCIdentityRecovery(user)).toBe(true)
    expect(hasOIDCIdentityUnknown(user)).toBe(true)
    expect(getOIDCIdentityRecoveryOperation(user)).toBeUndefined()

    expect(clearOIDCIdentityUnknown(user, claim)).toBe(true)
    const newer = claimCredentialOperation({ userId: user, epoch: 32 }, 'password')!
    expect(setOIDCIdentityRecoveryStatus(user, claim, true, true)).toBe(false)
    setOIDCIdentityRecoveryExecuteUnknown(user, true, claim)
    expect(getCredentialOperationClaim(user)).toBe(newer)
    expect(hasOIDCIdentityRecoveryExecuteUnknown(user)).toBe(false)
    expect(getOIDCIdentityRecoveryStatus(user)).toEqual({ error: false, conflict: false })
  })
  it('atomically restarts only a valid recovery operation and preserves state when capability is missing', () => {
    const claim = claimCredentialOperation({ userId: user, epoch: 11 }, 'unlink')!
    markCredentialOperationUnknown(claim)
    const id = 'd9428888-122b-4d2b-9000-1a2b3c4d5e6f'
    setOIDCIdentityRecoveryOperation(user, id)
    expect(setOIDCIdentityRecoveryStatus(user, claim, true, true)).toBe(true)
    expect(restartOIDCIdentityRecovery(user)).toBe(true)
    expect(hasOIDCIdentityUnknown(user)).toBe(true)
    expect(getCredentialOperationClaim(user)).toBe(claim)
    expect(getOIDCIdentityRecoveryOperation(user)).toBeUndefined()
    expect(getOIDCIdentityRecoveryStatus(user)).toEqual({ error: false, conflict: false })

    expect(setOIDCIdentityRecoveryStatus(user, claim, true, true)).toBe(true)
    setOIDCIdentityRecoveryOperation(user, id)
    setOIDCIdentityRecoveryExecuteUnknown(user, true, claim)
    expect(restartOIDCIdentityRecovery(user)).toBe(false)
    expect(getOIDCIdentityRecoveryOperation(user)).toBe(id)
    expect(getOIDCIdentityRecoveryStatus(user)).toEqual({ error: true, conflict: true })
  })
  it('clears recovery feedback only for the current unknown unlink claim', () => {
    expect(clearOIDCIdentityRecoveryStatus(user)).toBe(false)
    expect(getOIDCIdentityRecoveryStatus(user)).toEqual({ error: false, conflict: false })

    const old = claimCredentialOperation({ userId: user, epoch: 20 }, 'unlink')!
    markCredentialOperationUnknown(old)
    expect(setOIDCIdentityRecoveryStatus(user, old, true, true)).toBe(true)
    expect(clearOIDCIdentityRecoveryStatus(user)).toBe(true)
    expect(getOIDCIdentityRecoveryStatus(user)).toEqual({ error: false, conflict: false })

    expect(setOIDCIdentityRecoveryStatus(user, old, true, true)).toBe(true)
    expect(clearOIDCIdentityUnknown(user, old)).toBe(true)
    const current = claimCredentialOperation({ userId: user, epoch: 21 }, 'unlink')!
    markCredentialOperationUnknown(current)
    expect(setOIDCIdentityRecoveryStatus(user, current, true, true)).toBe(true)
    expect(setOIDCIdentityRecoveryStatus(user, old, false, false)).toBe(false)
    expect(clearOIDCIdentityRecoveryStatus(user, old)).toBe(false)
    expect(getCredentialOperationClaim(user)).toBe(current)
    expect(getOIDCIdentityRecoveryStatus(user)).toEqual({ error: true, conflict: true })
  })
  it('does not let late prepare overwrite a new claim or release its recovery request', async () => {
    const old = claimCredentialOperation({ userId: user, epoch: 4 }, 'unlink')!
    markCredentialOperationUnknown(old)
    let prepared!: (value: ReturnType<typeof envelope>) => void
    vi.mocked(apiPost).mockReturnValueOnce(new Promise(resolve => { prepared = resolve }))
    const pending = prepareOIDCIdentityUnlinkRecovery(user, old)
    clearOIDCIdentityUnknown(user, old)
    const next = claimCredentialOperation({ userId: user, epoch: 5 }, 'unlink')!
    markCredentialOperationUnknown(next)
    vi.mocked(apiPost).mockResolvedValueOnce(envelope({ operationId: 'd9428888-122b-4d2b-9000-1a2b3c4d5e60', expiresAt: '2026-12-30T00:05:00Z' }))
    await prepareOIDCIdentityUnlinkRecovery(user, next)
    prepared(envelope({ operationId: 'd9428888-122b-4d2b-9000-1a2b3c4d5e6f', expiresAt: '2026-12-30T00:05:00Z' })); await pending
    expect(getCredentialOperationClaim(user)).toEqual(next)
    expect(getOIDCIdentityRecoveryOperation(user)).toBe('d9428888-122b-4d2b-9000-1a2b3c4d5e60')
  })
  it('claims credential operations atomically per owner and token-scopes release', () => {
    const first = claimCredentialOperation({ userId: user, epoch: 1 }, 'unlink')
    expect(first).toBeTruthy()
    expect(claimCredentialOperation({ userId: user, epoch: 1 }, 'password')).toBeUndefined()
    expect(claimCredentialOperation({ userId: '00000000-0000-4000-8000-000000000097', epoch: 1 }, 'password')).toBeTruthy()
    releaseCredentialOperation(first!)
    const next = claimCredentialOperation({ userId: user, epoch: 2 }, 'password')
    expect(next).toBeTruthy()
    releaseCredentialOperation(first!)
    expect(getCredentialOperationClaim(user)).toEqual(next)
    releaseCredentialOperation(next!)
  })
  it('marks malformed strict DTO as unknown with the original owner even after its epoch changes', async () => {
    vi.mocked(apiPost).mockResolvedValueOnce(envelope({ unlinked: true, extra: true }))
    await expect(unlinkOIDCIdentity(user, 'company', { currentPassword: 'old' }, 7)).rejects.toBeInstanceOf(ApiResponseDecodeError)
    expect(hasOIDCIdentityUnknown(user)).toBe(true)
    expect(getCredentialOperationClaim(user)).toMatchObject({ userId: user, epoch: 7, kind: 'unlink', unknown: true })
    })
  it('does not mark a deterministic business refusal unknown and releases its claim', async () => {
    vi.mocked(apiPost).mockRejectedValueOnce(new (await import('@/shared/api/client')).ApiClientError(110101, 'denied', { unknown: true }))
    await expect(unlinkOIDCIdentity(user, 'company', { currentPassword: 'old' }, 8)).rejects.toMatchObject({ code: 110101 })
    expect(hasOIDCIdentityUnknown(user)).toBe(false)
    expect(getCredentialOperationClaim(user)).toBeUndefined()
  })
  it('posts unlink and exact recovery contracts with identity header and blocks link while unresolved', async () => {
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
    await expect(startOIDCIdentityLink(user, 'company', { currentPassword: ' old 密码 ' })).resolves.toMatchObject(result)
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
