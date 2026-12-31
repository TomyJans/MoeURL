import { z } from 'zod'
import { apiGet, apiPost, ApiClientError } from '@/shared/api/client'

const keySchema = z.string().regex(/^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$/)
const userSchema = z.uuid().refine(value => value === value.toLowerCase())
const directorySchema = z.strictObject({
  canLink: z.boolean(),
  requiresPassword: z.boolean(),
  reauthenticationRequired: z.boolean(),
  providers: z.array(z.strictObject({ key: keySchema, displayName: z.string().min(1).max(100), available: z.boolean(), linked: z.boolean() }))
    .refine(rows => new Set(rows.map(row => row.key)).size === rows.length),
})
const startSchema = z.strictObject({ authorizationUrl: z.string(), expiresAt: z.iso.datetime({ offset: true }) })
export type OIDCIdentityDirectory = z.infer<typeof directorySchema>
export interface OIDCIdentityLinkInput { currentPassword?: string }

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
  const headers = expectedIdentity(userId)
  const key = keySchema.safeParse(providerKey)
  if (!key.success) throw invalidResponse()
  const response = await apiPost<unknown>(`/account/oidc/${key.data}/link/start`, input, undefined, headers)
  const result = startSchema.safeParse(response.data)
  if (!result.success) throw invalidResponse()
  validateAuthorizationURL(result.data.authorizationUrl)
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
