import { describe, expect, it } from 'vitest'
import { mappingToPreference, preferenceToMapping } from './csv-mapping-preference-adapter'

const empty = { target: 0, title: null, tags: null, customSlug: null, redirectMode: null, expiration: null, visitLimit: null, countdown: null }
describe('fixed eight-field preference adapter', () => {
  it('round trips every control using the existing parser names', () => {
    const controls = { target: 7, title: 6, tags: 5, customSlug: 4, redirectMode: 3, expiration: 2, visitLimit: 1, countdown: 0 }
    const config = mappingToPreference(8, controls)!
    expect(config).toEqual({ schemaVersion: 1, columnCount: 8, columns: { target: 7, title: 6, tags: 5, customSlug: 4, redirectMode: 3, expiresAt: 2, maxVisits: 1, intermediateDelaySeconds: 0 } })
    expect(preferenceToMapping(config)).toEqual(controls)
    expect(Object.keys(config)).toEqual(['schemaVersion', 'columnCount', 'columns'])
  })
  it.each([1, 8])('preserves every explicit null at width %i', width => {
    expect(preferenceToMapping(mappingToPreference(width, empty)!)).toEqual(empty)
  })
  it.each([0, 9, 1.5, NaN])('rejects invalid width %s', width => {
    expect(mappingToPreference(width, empty)).toBeNull()
  })
  it.each([null, -1, 8, 0.5, NaN, Infinity])('rejects invalid target %s', target => {
    expect(mappingToPreference(8, { ...empty, target })).toBeNull()
  })
  it.each(['title', 'tags', 'customSlug', 'redirectMode', 'expiration', 'visitLimit', 'countdown'] as const)('rejects duplicate or out of range %s', field => {
    expect(mappingToPreference(8, { ...empty, [field]: 0 })).toBeNull()
    expect(mappingToPreference(1, { ...empty, [field]: 1 })).toBeNull()
  })
})
