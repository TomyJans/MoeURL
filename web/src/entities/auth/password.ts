import { z } from 'zod'
import { apiGet, apiPost, ApiClientError, ApiResponseDecodeError } from '@/shared/api/client'
import { claimCredentialOperation, isCredentialOperationUncertain, markCredentialOperationUnknown, releaseCredentialOperation, type CredentialOperationOwner } from '@/entities/oidc/identity-link'

export interface ChangePasswordInput {
  currentPassword: string
  newPassword: string
}

/** Loads whether the current account can change its existing local password. */
export async function getPasswordStatus(): Promise<{ canChangePassword: boolean }> {
  const response = await apiGet<unknown>('/auth/password/status')
  const result = z.strictObject({ canChangePassword: z.boolean() }).safeParse(response.data)
  if (!result.success) throw new ApiClientError(100001, 'Invalid password status response')
  return result.data
}

/** Changes the current account's password and revokes all its existing sessions. */
export async function changePassword(input: ChangePasswordInput, owner: CredentialOperationOwner): Promise<{ changed: true }> {
  if (!owner?.userId) throw new ApiClientError(100001, 'Credential operation requires an owner')
  const claim = claimCredentialOperation(owner, 'password')
  if (!claim) throw new ApiClientError(100001, 'Credential operation already pending')
  try {
    const response = await apiPost<unknown>('/auth/password/change', input)
    const result = z.strictObject({ changed: z.literal(true) }).safeParse(response.data)
    if (!result.success) throw new ApiResponseDecodeError('Invalid password change response', 200)
    releaseCredentialOperation(claim)
    return result.data
  } catch (error) {
    if (isCredentialOperationUncertain(error)) markCredentialOperationUnknown(claim)
    else releaseCredentialOperation(claim)
    throw error
  }
}
