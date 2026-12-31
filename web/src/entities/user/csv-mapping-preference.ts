import { z } from 'zod'
import { apiGet, apiPost, ApiClientError } from '@/shared/api/client'

const position = z.number().int().min(0).max(7)
export const csvMappingConfigSchema = z.strictObject({
  schemaVersion: z.literal(1),
  columnCount: z.number().int().min(1).max(8),
  columns: z.strictObject({
    target: position, title: position.nullable(), tags: position.nullable(), customSlug: position.nullable(),
    redirectMode: position.nullable(), expiresAt: position.nullable(), maxVisits: position.nullable(), intermediateDelaySeconds: position.nullable(),
  }),
}).refine(value => {
  const positions = Object.values(value.columns).filter(value => value !== null)
  return positions.every(index => index < value.columnCount) && positions.length === new Set(positions).size
})
export type CsvMappingConfig = z.infer<typeof csvMappingConfigSchema>
const revision = z.iso.datetime({ offset: true }).refine(value => {
  const fraction = /\.(\d+)/.exec(value)?.[1] ?? ''
  return fraction.length <= 9 && !/[1-9]/.test(fraction.slice(6))
}).nullable()
const preferenceSchema = z.strictObject({ config: csvMappingConfigSchema.nullable(), updatedAt: revision })
  .refine(value => value.config === null || value.updatedAt !== null)
const updateSchema = z.strictObject({ config: csvMappingConfigSchema.nullable(), expectedUpdatedAt: revision })
export type CsvMappingPreference = z.infer<typeof preferenceSchema>
export type UpdateCsvMappingPreferenceInput = z.infer<typeof updateSchema>
export const csvMappingPreferenceKey = (userId: string) => ['user', 'csv-mapping-preference', userId] as const

/** A transport or decoding failure cannot establish whether a write committed. */
export class CsvMappingPreferenceUnknownError extends Error {
  constructor() { super('CSV mapping preference result unknown'); this.name = 'CsvMappingPreferenceUnknownError' }
}
/** Rejects expanded server documents before any cache or local state consumes them. */
function parse(data: unknown): CsvMappingPreference {
  const result = z.strictObject({ preference: preferenceSchema }).safeParse(data)
  if (!result.success) throw new CsvMappingPreferenceUnknownError()
  return result.data.preference
}
/** Preserves definite business and authentication errors while hiding upstream details. */
function classify(error: unknown): never {
  if (error instanceof ApiClientError && [100001, 120001, 300104, 401, 403].includes(error.code)
    && error.message !== 'Invalid JSON response') throw error
  throw new CsvMappingPreferenceUnknownError()
}
/** Reads the current Cookie owner's independent position metadata. */
export async function getCsvMappingPreference(expectedUserId: string): Promise<CsvMappingPreference> {
  try { return parse((await apiGet<unknown>('/user/csv-mapping-preference', { 'X-MoeURL-Expected-User-ID': expectedUserId })).data) }
  catch (error) { return classify(error) }
}
/** Validates the complete narrow payload and performs one explicit CAS attempt. */
export async function updateCsvMappingPreference(input: UpdateCsvMappingPreferenceInput, expectedUserId: string): Promise<CsvMappingPreference> {
  const parsed = updateSchema.safeParse(input)
  if (!parsed.success) throw new ApiClientError(100001, 'Invalid CSV mapping preference input')
  try { return parse((await apiPost<unknown>('/user/csv-mapping-preference/update', parsed.data, undefined, { 'X-MoeURL-Expected-User-ID': expectedUserId })).data) }
  catch (error) { return classify(error) }
}

/** Fences old CAS writes while returning the unchanged current configuration and a fresh revision. */
export async function recoverCsvMappingPreference(expectedUserId: string): Promise<CsvMappingPreference> {
  try {
    const value = parse((await apiPost<unknown>('/user/csv-mapping-preference/recover', {}, undefined, { 'X-MoeURL-Expected-User-ID': expectedUserId })).data)
    if (value.updatedAt === null) throw new CsvMappingPreferenceUnknownError()
    return value
  } catch (error) { return classify(error) }
}
