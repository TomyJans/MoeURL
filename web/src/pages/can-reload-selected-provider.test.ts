import { describe, expect, it } from 'vitest'

import { canReloadSelectedProvider } from './can-reload-selected-provider'

describe('canReloadSelectedProvider', () => {
  it('allows only a conflicted provider while no mutation is pending', () => {
    const conflicted = new Set(['provider-id'])
    expect(canReloadSelectedProvider(false, 'provider-id', conflicted)).toBe(true)
    expect(canReloadSelectedProvider(true, 'provider-id', conflicted)).toBe(false)
    expect(canReloadSelectedProvider(false, undefined, conflicted)).toBe(false)
    expect(canReloadSelectedProvider(false, 'other-provider', conflicted)).toBe(false)
  })
})
