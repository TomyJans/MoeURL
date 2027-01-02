import { z } from 'zod'
import { apiGet, apiPost, ApiClientError, ApiResponseDecodeError } from '@/shared/api/client'
import { ref } from 'vue'

const keySchema = z.string().regex(/^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$/)
const userSchema = z.uuid().refine(value => value === value.toLowerCase())
const directorySchema = z.strictObject({
  canLink: z.boolean(),
  canUnlink: z.boolean(),
  requiresPassword: z.boolean(),
  reauthenticationRequired: z.boolean(),
  providers: z.array(z.strictObject({ key: keySchema, displayName: z.string().min(1).max(100), available: z.boolean(), linked: z.boolean() }))
    .refine(rows => new Set(rows.map(row => row.key)).size === rows.length),
})
const startSchema = z.strictObject({ authorizationUrl: z.string(), expiresAt: z.iso.datetime({ offset: true }) })
const unlinkSchema = z.strictObject({ unlinked: z.literal(true) })
const prepareSchema = z.strictObject({ operationId: z.uuid().refine(value => value === value.toLowerCase() && value[14] === '4' && '89ab'.includes(value[19])), expiresAt: z.iso.datetime({ offset: true }) })
const executeSchema = z.strictObject({ recovered: z.literal(true) })
export type OIDCIdentityDirectory = z.infer<typeof directorySchema>
export interface OIDCIdentityLinkInput { currentPassword?: string }
export interface OIDCIdentityUnlinkInput { currentPassword: string }
export interface OIDCIdentityUnlinkRecovery { operationId: string; expiresAt: string }

export interface CredentialOperationOwner { userId: string; epoch: number }
export interface CredentialOperationClaim extends CredentialOperationOwner { readonly token: number; readonly kind: 'link' | 'unlink' | 'password'; unknown: boolean }
interface RecoveryState { claim?: CredentialOperationClaim; operationId?: string; recoveryInFlight: boolean; recovered: boolean; executeUnknown: boolean; recoveryError: boolean; recoveryConflict: boolean }
const recoveryByUser = new Map<string, RecoveryState>()
export const oidcIdentityRecoveryRevision = ref(0)
let nextCredentialToken = 0
function changed() { oidcIdentityRecoveryRevision.value += 1 }
function stateFor(userId: string): RecoveryState {
  let state = recoveryByUser.get(userId)
  if (!state) { state = { recoveryInFlight: false, recovered: false, executeUnknown: false, recoveryError: false, recoveryConflict: false }; recoveryByUser.set(userId, state) }
  return state
}
/** Claims one write before its first await. A later epoch for the same owner remains blocked. */
export function claimCredentialOperation(owner: CredentialOperationOwner, kind: CredentialOperationClaim['kind']): CredentialOperationClaim | undefined {
  const state = stateFor(owner.userId)
  if (state.claim || state.recoveryInFlight) return undefined
  const claim = { ...owner, kind, token: ++nextCredentialToken, unknown: false }
  state.claim = claim; state.recovered = false; state.operationId = undefined; state.executeUnknown = false; state.recoveryError = false; state.recoveryConflict = false; changed()
  return claim
}
export function getCredentialOperationClaim(userId: string) { return recoveryByUser.get(userId)?.claim }
export function hasOIDCIdentityUnlinkUnknown(userId: string) { const claim = getCredentialOperationClaim(userId); return claim?.kind === 'unlink' && claim.unknown === true }
function ownsClaim(claim: CredentialOperationClaim) { return getCredentialOperationClaim(claim.userId)?.token === claim.token }
export function releaseCredentialOperation(claim: CredentialOperationClaim): boolean {
  if (!ownsClaim(claim) || claim.unknown) return false
  stateFor(claim.userId).claim = undefined; changed(); return true
}
export function markCredentialOperationUnknown(claim: CredentialOperationClaim) {
  if (!ownsClaim(claim)) return
  claim.unknown = true; stateFor(claim.userId).recovered = false; changed()
}
/** Uses trusted local classes and numeric server status codes, never response metadata. */
export function isCredentialOperationUncertain(error: unknown) { return error instanceof ApiResponseDecodeError || !(error instanceof ApiClientError) || error.code === 900000 || error.code >= 500 && error.code <= 599 }
export function hasOIDCIdentityUnknown(userId: string) { return getCredentialOperationClaim(userId)?.unknown === true }
export function hasOIDCIdentityUnknownForEpoch(userId: string, epoch: number) { void epoch; return hasOIDCIdentityUnknown(userId) }
export function hasOIDCIdentityInFlight(userId: string) { const state = recoveryByUser.get(userId); return Boolean(state?.claim || state?.recoveryInFlight) }
export function hasOIDCIdentityRecoveryReceipt(userId: string) { return recoveryByUser.get(userId)?.recovered === true }
export function hasOIDCIdentityRecoveryOperation(userId: string) { return Boolean(recoveryByUser.get(userId)?.operationId) }
export function setOIDCIdentityInFlight(userId: string, unknown = false, epoch = -1) {
  const claim = getCredentialOperationClaim(userId) ?? claimCredentialOperation({ userId, epoch }, 'unlink')
  if (claim && unknown) markCredentialOperationUnknown(claim)
}
export function clearOIDCIdentityInFlight(userId: string) { const claim = getCredentialOperationClaim(userId); if (claim) releaseCredentialOperation(claim) }
export function clearOIDCIdentityInFlightForEpoch(userId: string, epoch: number) { const claim = getCredentialOperationClaim(userId); if (claim?.epoch === epoch) releaseCredentialOperation(claim) }
export function setOIDCIdentityRecoveryOperation(userId: string, operationId: string, epoch = -1) {
  setOIDCIdentityInFlight(userId, true, epoch)
  stateFor(userId).operationId = operationId || undefined; changed()
}
export function getOIDCIdentityRecoveryOperation(userId: string) { return recoveryByUser.get(userId)?.operationId }
export function getOIDCIdentityRecoveryStatus(userId: string) {
  const state = recoveryByUser.get(userId)
  return { error: state?.recoveryError === true, conflict: state?.recoveryConflict === true }
}
export function setOIDCIdentityRecoveryStatus(userId: string, claim: CredentialOperationClaim, error: boolean, conflict: boolean) {
  const state = recoveryByUser.get(userId)
  if (!state || claim.userId !== userId || state.claim?.token !== claim.token) return false
  state.recoveryError = error; state.recoveryConflict = conflict; changed(); return true
}
/** Clears recovery feedback only for the still-current unknown unlink owned by this claim. */
export function clearOIDCIdentityRecoveryStatus(userId: string, claim = getCredentialOperationClaim(userId)): boolean {
  const state = recoveryByUser.get(userId)
  if (!state || !claim || claim.userId !== userId || state.claim?.token !== claim.token || claim.kind !== 'unlink' || !claim.unknown) return false
  state.recoveryError = false; state.recoveryConflict = false; changed(); return true
}
/** Discards a rejected recovery operation while preserving the credential unknown barrier. */
export function restartOIDCIdentityRecovery(userId: string): boolean {
  const state = recoveryByUser.get(userId)
  const claim = state?.claim
  if (!state || claim?.kind !== 'unlink' || !claim.unknown || !state.operationId || state.executeUnknown || state.recoveryInFlight) return false
  state.operationId = undefined; state.recoveryError = false; state.recoveryConflict = false; changed(); return true
}
export function setOIDCIdentityRecoveryInFlight(userId: string, value: boolean) { stateFor(userId).recoveryInFlight = value; changed() }
/** A recovery receipt may settle only the operation captured before execute began. */
export function clearOIDCIdentityUnknown(userId: string, expectedClaim: CredentialOperationClaim): boolean {
  if (!expectedClaim) return false
  const state = recoveryByUser.get(userId)
  if (!state?.claim || expectedClaim.kind !== 'unlink' || expectedClaim.unknown !== true || state.claim.kind !== 'unlink' || state.claim.unknown !== true || state.claim.token !== expectedClaim.token) return false
  state.claim = undefined; state.operationId = undefined; state.recoveryInFlight = false; state.executeUnknown = false; state.recoveryError = false; state.recoveryConflict = false; state.recovered = true; changed(); return true
}
export function hasOIDCIdentityRecoveryExecuteUnknown(userId: string) { return recoveryByUser.get(userId)?.executeUnknown === true }
export function setOIDCIdentityRecoveryExecuteUnknown(userId: string, value: boolean, claim?: CredentialOperationClaim) {
  if (claim && !ownsClaim(claim)) return
  stateFor(userId).executeUnknown = value; changed()
}
export function discardOIDCIdentityRecoveryOperation(userId: string, claim: CredentialOperationClaim): boolean {
  const state = recoveryByUser.get(userId)
  if (claim.kind !== 'unlink' || !ownsClaim(claim) || !state || state.executeUnknown || state.recoveryInFlight) return false
  state.operationId = undefined; changed(); return true
}

/** Creates one identity precondition header using a canonical user UUID. */
function expectedIdentity(userId: string) {
  if (!userSchema.safeParse(userId).success) throw invalidInput()
  return { 'X-MoeURL-Expected-User-ID': userId }
}

/** Returns a bounded error without echoing protocol parameters or response fields. */
function invalidResponse() { return new ApiResponseDecodeError('Invalid identity linking response', 200) }
function invalidInput() { return new ApiClientError(100001, 'Invalid identity linking request') }

/** Reads only the authenticated user's secret-free OIDC directory. */
export async function getOIDCIdentities(userId: string): Promise<OIDCIdentityDirectory> {
  const response = await apiGet<unknown>('/account/oidc/identities', expectedIdentity(userId))
  const result = directorySchema.safeParse(response.data)
  if (!result.success) throw invalidResponse()
  return result.data
}

/** Posts a short-lived raw password directly without query or mutation storage. */
export async function startOIDCIdentityLink(userId: string, providerKey: string, input: OIDCIdentityLinkInput, epoch = -1) {
  const headers = expectedIdentity(userId)
  const key = keySchema.safeParse(providerKey)
  if (!key.success) throw invalidInput()
  const claim = claimCredentialOperation({ userId, epoch }, 'link')
  if (!claim) throw invalidInput()
  try {
    const response = await apiPost<unknown>(`/account/oidc/${key.data}/link/start`, input, undefined, headers)
    const result = startSchema.safeParse(response.data)
    if (!result.success) throw invalidResponse()
    validateAuthorizationURL(result.data.authorizationUrl)
    return { ...result.data, operationClaim: claim }
  } catch (error) {
    if (isCredentialOperationUncertain(error)) markCredentialOperationUnknown(claim)
    else releaseCredentialOperation(claim)
    throw error
  }
}

export async function unlinkOIDCIdentity(userId: string, providerKey: string, input: OIDCIdentityUnlinkInput, epoch = -1) {
  const headers = expectedIdentity(userId)
  const key = keySchema.safeParse(providerKey)
  if (!key.success) throw invalidInput()
  const claim = claimCredentialOperation({ userId, epoch }, 'unlink')
  if (!claim) throw invalidInput()
  try {
    const response = await apiPost<unknown>(`/account/oidc/${key.data}/unlink`, input, undefined, headers)
    const result = unlinkSchema.safeParse(response.data)
    if (!result.success) throw invalidResponse()
    releaseCredentialOperation(claim)
    return result.data
  } catch (error) {
    if (isCredentialOperationUncertain(error)) markCredentialOperationUnknown(claim)
    else releaseCredentialOperation(claim)
    throw error
  }
}

export async function prepareOIDCIdentityUnlinkRecovery(userId: string, claim = getCredentialOperationClaim(userId)): Promise<OIDCIdentityUnlinkRecovery> {
  const state = stateFor(userId)
  if (!claim || claim.kind !== 'unlink' || !ownsClaim(claim) || !claim.unknown || state.operationId || state.recoveryInFlight || state.executeUnknown) throw invalidInput()
  state.recoveryInFlight = true; changed()
  try {
  const response = await apiPost<unknown>('/account/oidc/unlink/recovery/prepare', {}, undefined, expectedIdentity(userId))
  const result = prepareSchema.safeParse(response.data)
  if (!result.success) throw invalidResponse()
  if (ownsClaim(claim) && !state.operationId) { state.operationId = result.data.operationId; changed() }
  return result.data
  } finally { if (ownsClaim(claim)) { state.recoveryInFlight = false; changed() } }
}

export async function executeOIDCIdentityUnlinkRecovery(userId: string, operationId: string, claim = getCredentialOperationClaim(userId)) {
  const id = prepareSchema.shape.operationId.safeParse(operationId)
  const state = stateFor(userId)
  if (!id.success || !claim || claim.kind !== 'unlink' || !ownsClaim(claim) || !claim.unknown || state.operationId !== operationId || state.recoveryInFlight) throw invalidInput()
  state.recoveryInFlight = true; changed()
  try {
    const response = await apiPost<unknown>('/account/oidc/unlink/recovery/execute', { operationId: id.data }, undefined, expectedIdentity(userId))
    const result = executeSchema.safeParse(response.data)
    if (!result.success) throw invalidResponse()
    return result.data
  } catch (error) {
    if (ownsClaim(claim) && error instanceof ApiClientError && error.code === 340106) {
      // The authenticated owner-scoped server response proves this recovery ID
      // is missing or expired. The original unlink remains unknown, while this
      // specific execute can be explicitly discarded and replaced.
      state.executeUnknown = false
      state.recoveryConflict = true
      changed()
    } else if (ownsClaim(claim) && isCredentialOperationUncertain(error)) setOIDCIdentityRecoveryExecuteUnknown(userId, true, claim)
    throw error
  } finally { if (ownsClaim(claim)) { state.recoveryInFlight = false; changed() } }
}

/** Validates a complete trusted-protocol navigation, with HTTP limited to development loopback. */
export function validateAuthorizationURL(value: string, development = import.meta.env.DEV): string {
  if (!/^https?:\/\//.test(value) || /[\\#]/.test(value) || Array.from(value).some(character => character.charCodeAt(0) <= 32 || character.charCodeAt(0) === 127)) throw invalidResponse()
  let url: URL
  try { url = new URL(value) } catch { throw invalidResponse() }
  if (url.username || url.password || /^https?:\/\/[^/]*@/.test(value)) throw invalidResponse()
  const loopback = url.hostname === 'localhost' || url.hostname === '[::1]' || /^127(?:\.\d{1,3}){3}$/.test(url.hostname)
  if (url.protocol !== 'https:' && !(development && url.protocol === 'http:' && loopback)) throw invalidResponse()
  return value
}

/** Navigates once through the browser's full-page API without retaining the URL. */
export function navigateOIDCIdentityLink(value: string, assign: (url: string) => void = url => window.location.assign(url)) {
  assign(validateAuthorizationURL(value))
}
