import { z } from 'zod'
import { apiGet, apiPost, ApiClientError } from '@/shared/api/client'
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

interface RecoveryState { inFlight: boolean; unknown: boolean; ownerEpoch: number; operationId?: string; recoveryInFlight: boolean; recovered: boolean }
const recoveryByUser = new Map<string, RecoveryState>()
export const oidcIdentityRecoveryRevision = ref(0)
function stateFor(userId: string, epoch = -1): RecoveryState {
  let state = recoveryByUser.get(userId)
  if (!state) { state = { inFlight: false, unknown: false, ownerEpoch: epoch, recoveryInFlight: false, recovered: false }; recoveryByUser.set(userId, state) }
  return state
}
export function hasOIDCIdentityUnknown(userId: string) { return recoveryByUser.get(userId)?.unknown === true }
export function hasOIDCIdentityUnknownForEpoch(userId: string, epoch: number) { const state = recoveryByUser.get(userId); return state?.unknown === true && (state.ownerEpoch === epoch || state.ownerEpoch >= 0) }
export function hasOIDCIdentityInFlight(userId: string) { const state = recoveryByUser.get(userId); return state?.inFlight === true || state?.unknown === true || state?.recoveryInFlight === true }
export function hasOIDCIdentityRecoveryReceipt(userId: string) { return recoveryByUser.get(userId)?.recovered === true }
export function hasOIDCIdentityRecoveryOperation(userId: string) { return Boolean(recoveryByUser.get(userId)?.operationId) }
export function setOIDCIdentityInFlight(userId: string, unknown = false, epoch = -1) {
  const state = stateFor(userId, epoch); state.inFlight = !unknown; state.unknown ||= unknown
  oidcIdentityRecoveryRevision.value += 1
}
export function clearOIDCIdentityInFlight(userId: string) {
  const state = recoveryByUser.get(userId)
  if (!state || state.unknown) return
  state.inFlight = false
  oidcIdentityRecoveryRevision.value += 1
}
export function clearOIDCIdentityInFlightForEpoch(userId: string, epoch: number) { const state = recoveryByUser.get(userId); if (state && !state.unknown && state.ownerEpoch === epoch) { state.inFlight = false; oidcIdentityRecoveryRevision.value += 1 } }
export function setOIDCIdentityRecoveryOperation(userId: string, operationId: string, epoch = -1) {
  const state = stateFor(userId, epoch)
  state.unknown = true
  if (operationId) state.operationId = operationId
  else state.operationId = undefined
  recoveryByUser.set(userId, state)
  oidcIdentityRecoveryRevision.value += 1
}
export function getOIDCIdentityRecoveryOperation(userId: string) { return recoveryByUser.get(userId)?.operationId }
export function setOIDCIdentityRecoveryInFlight(userId: string, value: boolean) { stateFor(userId).recoveryInFlight = value; oidcIdentityRecoveryRevision.value += 1 }
export function clearOIDCIdentityUnknown(userId: string) { const state = recoveryByUser.get(userId); if (state) { state.unknown = false; state.operationId = undefined; state.recoveryInFlight = false; state.recovered = true }; oidcIdentityRecoveryRevision.value += 1 }

/** Creates one identity precondition header using a canonical user UUID. */
function expectedIdentity(userId: string) {
  if (!userSchema.safeParse(userId).success) throw invalidResponse()
  return { 'X-MoeURL-Expected-User-ID': userId }
}

/** Returns a bounded error without echoing protocol parameters or response fields. */
function invalidResponse() { return new ApiClientError(100001, 'Invalid identity linking response') }

/** Reads only the authenticated user's secret-free OIDC directory. */
export async function getOIDCIdentities(userId: string): Promise<OIDCIdentityDirectory> {
  const response = await apiGet<unknown>('/account/oidc/identities', expectedIdentity(userId))
  const result = directorySchema.safeParse(response.data)
  if (!result.success) throw invalidResponse()
  return result.data
}

/** Posts a short-lived raw password directly without query or mutation storage. */
export async function startOIDCIdentityLink(userId: string, providerKey: string, input: OIDCIdentityLinkInput) {
  if (hasOIDCIdentityInFlight(userId)) throw invalidResponse()
  const headers = expectedIdentity(userId)
  const key = keySchema.safeParse(providerKey)
  if (!key.success) throw invalidResponse()
  const response = await apiPost<unknown>(`/account/oidc/${key.data}/link/start`, input, undefined, headers)
  const result = startSchema.safeParse(response.data)
  if (!result.success) throw invalidResponse()
  validateAuthorizationURL(result.data.authorizationUrl)
  return result.data
}

export async function unlinkOIDCIdentity(userId: string, providerKey: string, input: OIDCIdentityUnlinkInput) {
  const key = keySchema.safeParse(providerKey)
  if (!key.success || hasOIDCIdentityUnknown(userId)) throw invalidResponse()
  const response = await apiPost<unknown>(`/account/oidc/${key.data}/unlink`, input, undefined, expectedIdentity(userId))
  const result = unlinkSchema.safeParse(response.data)
  if (!result.success) throw invalidResponse()
  return result.data
}

export async function prepareOIDCIdentityUnlinkRecovery(userId: string): Promise<OIDCIdentityUnlinkRecovery> {
  const response = await apiPost<unknown>('/account/oidc/unlink/recovery/prepare', {}, undefined, expectedIdentity(userId))
  const result = prepareSchema.safeParse(response.data)
  if (!result.success) throw invalidResponse()
  return result.data
}

export async function executeOIDCIdentityUnlinkRecovery(userId: string, operationId: string) {
  const id = prepareSchema.shape.operationId.safeParse(operationId)
  if (!id.success) throw invalidResponse()
  const response = await apiPost<unknown>('/account/oidc/unlink/recovery/execute', { operationId: id.data }, undefined, expectedIdentity(userId))
  const result = executeSchema.safeParse(response.data)
  if (!result.success) throw invalidResponse()
  return result.data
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
