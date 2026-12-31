import { afterEach, expect, it, vi } from 'vitest'
import { csvMappingConfigSchema, csvMappingPreferenceKey, getCsvMappingPreference, updateCsvMappingPreference, recoverCsvMappingPreference } from './csv-mapping-preference'

const config = { schemaVersion: 1 as const, columnCount: 8, columns: { target: 0, title: 1, tags: 2, customSlug: 3, redirectMode: 4, expiresAt: 5, maxVisits: 6, intermediateDelaySeconds: 7 } }
const updatedAt = '2026-12-30T15:00:00.123456Z'
function respond(data: unknown, code = 0, status = 200) {
  const fetcher = vi.fn(async () => new Response(JSON.stringify({ code, message: '', data }), { status }))
  vi.stubGlobal('fetch', fetcher)
  return fetcher
}
afterEach(() => vi.unstubAllGlobals())

it('sends only strict fixed position metadata and the captured owner with a complete CAS revision', async () => {
  const preference = { config, updatedAt }
  const fetcher = respond({ preference })
  expect(await getCsvMappingPreference('A')).toEqual(preference)
  expect(csvMappingPreferenceKey('A')).toEqual(['user', 'csv-mapping-preference', 'A'])
  expect(fetcher).toHaveBeenLastCalledWith('/api/v1/user/csv-mapping-preference', expect.objectContaining({ method: 'GET', credentials: 'include', headers: expect.objectContaining({ 'X-MoeURL-Expected-User-ID': 'A' }) }))
  expect(await updateCsvMappingPreference({ config, expectedUpdatedAt: updatedAt }, 'A')).toEqual(preference)
  expect(fetcher).toHaveBeenLastCalledWith('/api/v1/user/csv-mapping-preference/update', expect.objectContaining({ method: 'POST', body: JSON.stringify({ config, expectedUpdatedAt: updatedAt }), headers: expect.objectContaining({ 'X-MoeURL-Expected-User-ID': 'A' }) }))
})
it.each([null, updatedAt])('preserves empty config and its tombstone revision %s', async revision => {
  respond({ preference: { config: null, updatedAt: revision } })
  expect(await updateCsvMappingPreference({ config: null, expectedUpdatedAt: revision }, 'A')).toEqual({ config: null, updatedAt: revision })
})
it.each([
  undefined, {}, { ...config, header: 'secret' }, { ...config, schemaVersion: 2 }, { ...config, columnCount: 0 }, { ...config, columnCount: 9 },
  ...[null, -1, 8, 0.1, '0', false].map(target => ({ ...config, columns: { ...config.columns, target } })),
  { ...config, columns: { ...config.columns, title: 0 } }, { ...config, columns: { target: 0 } },
  { ...config, columns: { ...config.columns, filename: 'secret.csv' } },
])('rejects invalid or expanded position metadata %j', async invalid => {
  expect(csvMappingConfigSchema.safeParse(invalid).success).toBe(false)
  const fetcher = respond({ preference: { config, updatedAt } })
  await expect(updateCsvMappingPreference({ config: invalid, expectedUpdatedAt: null } as never, 'A')).rejects.toMatchObject({ code: 100001 })
  expect(fetcher).not.toHaveBeenCalled()
})
it.each([
  null, {}, { preference: {} }, { preference: { config, updatedAt: null } },
  { preference: { config, updatedAt, secret: 'private' } }, { preference: { config, updatedAt }, extra: true },
  ...['2026-02-30T00:00:00Z', '2026-12-30T15:00:00.1234567Z', 'yesterday'].map(revision => ({ preference: { config, updatedAt: revision } })),
])('rejects malformed or expanded server snapshots %j', async data => {
  respond(data)
  await expect(getCsvMappingPreference('A')).rejects.toMatchObject({ name: 'CsvMappingPreferenceUnknownError' })
  await expect(updateCsvMappingPreference({ config, expectedUpdatedAt: null }, 'A')).rejects.toMatchObject({ name: 'CsvMappingPreferenceUnknownError' })
})
it.each([100001, 120001, 300104])('preserves definite business error %s without resending', async code => {
  const fetcher = respond(null, code)
  await expect(updateCsvMappingPreference({ config, expectedUpdatedAt: null }, 'A')).rejects.toMatchObject({ code })
  expect(fetcher).toHaveBeenCalledTimes(1)
})
it.each(['network', 'malformed', 'http500'] as const)('marks %s as unknown without exposing upstream details or retrying', async kind => {
  const fetcher = vi.fn(async () => {
    if (kind === 'network') throw new Error('private upstream')
    return kind === 'malformed' ? new Response('private upstream') : new Response('private upstream', { status: 500 })
  })
  vi.stubGlobal('fetch', fetcher)
  await expect(updateCsvMappingPreference({ config, expectedUpdatedAt: null }, 'A')).rejects.toMatchObject({ name: 'CsvMappingPreferenceUnknownError', message: 'CSV mapping preference result unknown' })
  expect(fetcher).toHaveBeenCalledTimes(1)
})

it('requests a strict explicit recovery barrier and refuses an unfenced null revision', async () => {
  const fetcher = respond({ preference: { config: null, updatedAt } })
  expect(await recoverCsvMappingPreference('A')).toEqual({ config: null, updatedAt })
  expect(fetcher).toHaveBeenLastCalledWith('/api/v1/user/csv-mapping-preference/recover', expect.objectContaining({ method: 'POST', body: '{}', headers: expect.objectContaining({ 'X-MoeURL-Expected-User-ID': 'A' }) }))
  respond({ preference: { config: null, updatedAt: null } })
  await expect(recoverCsvMappingPreference('A')).rejects.toMatchObject({ name: 'CsvMappingPreferenceUnknownError' })
})
