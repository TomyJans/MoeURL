import { describe, expect, it } from 'vitest'

import { copyGroupMapping, groupMappingSchema, isCustomGroupKey } from './group-mapping'

const key = '00000000-0000-4000-8000-000000000951'
const mapping = { enabled: true, claimName: 'groups', mappings: [{ externalValue: ' Engineering ', groupKey: key }] }

describe('OIDC group mapping contract', () => {
  it('keeps exact strings and makes independent default and configured drafts', () => {
    expect(groupMappingSchema.parse(mapping)).toEqual(mapping)
    expect(copyGroupMapping()).toEqual({ enabled: false, claimName: '', mappings: [] })
    const copy = copyGroupMapping(mapping)
    copy.mappings[0]!.externalValue = 'changed'
    expect(mapping.mappings[0]!.externalValue).toBe(' Engineering ')
    expect(groupMappingSchema.parse({ enabled: false, claimName: '', mappings: [] })).toBeTruthy()
    expect(groupMappingSchema.parse({ enabled: true, claimName: '😀'.repeat(128), mappings: [] })).toBeTruthy()
    expect(groupMappingSchema.parse({ ...mapping, mappings: [{ externalValue: '😀'.repeat(256), groupKey: key }, { externalValue: 'alias', groupKey: key }] })).toBeTruthy()
  })

  it.each([
    { ...mapping, enabled: 'true' },
    { ...mapping, claimName: '' },
    { ...mapping, claimName: '  ' },
    { ...mapping, claimName: 'a'.repeat(129) },
    { ...mapping, claimName: '😀'.repeat(129) },
    { ...mapping, claimName: 'groups\n' },
    { ...mapping, secret: 'sensitive' },
    { ...mapping, mappings: [{ externalValue: '  ', groupKey: key }] },
    { ...mapping, mappings: [{ externalValue: 'a\u0085', groupKey: key }] },
    { ...mapping, mappings: [{ externalValue: 'a'.repeat(257), groupKey: key }] },
    { ...mapping, mappings: [{ externalValue: '😀'.repeat(257), groupKey: key }] },
    { ...mapping, mappings: [{ externalValue: 'a', groupKey: 'admin' }] },
    { ...mapping, mappings: [{ externalValue: 'a', groupKey: '00000000-0000-0000-0000-000000000000' }] },
    { ...mapping, mappings: [{ externalValue: 'a', groupKey: 'AAAAAAAA-0000-4000-8000-000000000951' }] },
    { ...mapping, mappings: [{ externalValue: 'a', groupKey: key, token: 'secret' }] },
    { ...mapping, mappings: [{ externalValue: 'same', groupKey: key }, { externalValue: 'same', groupKey: '00000000-0000-4000-8000-000000000952' }] },
    { ...mapping, mappings: Array.from({ length: 101 }, (_, index) => ({ externalValue: String(index), groupKey: `00000000-0000-4000-8000-${String(index + 1).padStart(12, '0')}` })) },
  ])('rejects malformed configuration without normalization', value => {
    expect(groupMappingSchema.safeParse(value).success).toBe(false)
  })

  it('recognizes only canonical nonzero custom group UUIDs', () => {
    expect(isCustomGroupKey(key)).toBe(true)
    expect(isCustomGroupKey('user')).toBe(false)
    expect(isCustomGroupKey('00000000-0000-0000-0000-000000000000')).toBe(false)
  })
})
