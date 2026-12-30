import { describe, expect, it } from 'vitest'
import { mergeBatchTags, parseMergeSources } from './batch-tag-merge'

describe('bounded multi-source tag merge', () => {
  it.each([
    [['A', 'other', 'B'], ['A', 'B'], 'C', ['C', 'other']],
    [['B', 'other', 'A'], ['A', 'B'], 'C', ['C', 'other']],
    [['A', 'other', 'C', 'B'], ['A', 'B'], 'C', ['other', 'C']],
    [['工作', '其他', 'Work'], ['工作', 'Work'], '工作', ['工作', '其他']],
    [['Work', '其他', '工作'], ['工作', 'Work'], '工作', ['其他', '工作']],
    [['Work', '其他'], ['工作', 'Work'], '工作', ['工作', '其他']],
    [['工作', '其他'], ['工作', 'Work'], '工作', ['工作', '其他']],
    [['其他'], ['工作', 'Work'], '工作', ['其他']],
    [[], ['A', 'B'], 'C', []],
  ])('transforms %j from %j to %s without moving an existing destination', (before, sources, target, after) => {
    expect(mergeBatchTags(before, sources, target)).toEqual(after)
  })
  it('preserves source order independence, uniqueness, length, other order, inputs and idempotence over all 1024 subsets', () => {
    const universe = Array.from({ length: 10 }, (_, i) => String(i)), sources = Object.freeze(['2', '5', '7'])
    for (let mask = 0; mask < 1024; mask++) for (const target of ['2', '8', 'new']) {
      const before = Object.freeze(universe.filter((_, i) => mask & (1 << i))), copy = [...before]
      const result = mergeBatchTags(before, sources, target)
      expect(result).toEqual(mergeBatchTags(before, [...sources].reverse(), target))
      expect(mergeBatchTags(result, sources, target)).toEqual(result)
      expect(result.length).toBeLessThanOrEqual(before.length)
      expect(new Set(result).size).toBe(result.length)
      expect(result.filter(tag => !sources.includes(tag) && tag !== target)).toEqual(before.filter(tag => !sources.includes(tag) && tag !== target))
      expect(before).toEqual(copy)
      expect(sources).toEqual(['2', '5', '7'])
    }
  })
  it.each(['A\nB', ' A \r\n　B　', 'a,b\n\ufeffC', '😀'.repeat(32) + '\nother'])('parses only LF and CRLF containers while preserving label data %j', value => {
    const expected = value === ' A \r\n　B　' ? ['A', 'B'] : value.split('\n')
    expect(parseMergeSources(value)).toEqual(expected)
  })
  it.each(['', 'A', '\nB', 'A\n', 'A\n\nB', 'A\rB', 'A\r\nB\r', 'A\t\nB', 'A\n A ', '\u0085A\nB', '\ud800\nB', '😀'.repeat(33) + '\nB', Array.from({ length: 11 }, (_, i) => String(i)).join('\n')])('rejects invalid source container %j', value => {
    expect(parseMergeSources(value)).toBeNull()
  })
  it('accepts ten sources with case and canonical composition preserved', () => {
    const values = ['A', 'a', 'é', 'e\u0301', '\ufeffB', 'x,y', '6', '7', '8', '9']
    expect(parseMergeSources(values.join('\r\n'))).toEqual(values)
  })
})
