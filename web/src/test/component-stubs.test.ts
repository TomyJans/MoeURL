import { fireEvent, render, screen } from '@testing-library/vue'
import { describe, expect, it, vi } from 'vitest'

import { componentStubs } from './component-stubs'

describe('componentStubs', () => {
  it.each([false, true])('selects a toggle value in the mounting millisecond (nested target: %s)', async (nested) => {
    const clock = vi.spyOn(Date, 'now').mockReturnValue(2_000_000_000_000)
    try {
      await Promise.resolve()
      render({
        components: { VBtn: componentStubs.VBtn, VBtnToggle: componentStubs.VBtnToggle },
        data: () => ({ selected: 'direct' }),
        template: '<VBtnToggle v-model="selected"><VBtn value="intermediate"><span>Intermediate</span></VBtn></VBtnToggle><output>{{ selected }}</output>',
      })
      await fireEvent.click(nested ? screen.getByText('Intermediate') : screen.getByRole('button'))
      expect(screen.getByRole('status').textContent).toBe('intermediate')
    } finally {
      clock.mockRestore()
    }
  })

  it.each([
    [false, false, 0], [true, true, 0], [true, false, 1], [false, true, 1],
  ] as const)('closes a menu once after its item callback (nested: %s, controlled: %s, elapsed: %s)', async (nested, controlled, elapsed) => {
    const clock = vi.spyOn(Date, 'now').mockReturnValue(2_000_000_000_000)
    const events: string[] = []
    try {
      await Promise.resolve()
      render({
        components: { VBtn: componentStubs.VBtn, VListItem: componentStubs.VListItem, VMenu: componentStubs.VMenu },
        data: () => ({ open: false }),
        methods: {
          update(this: { open: boolean }, value: boolean) { events.push(`update:${value}`); if (controlled) this.open = value },
          select() { events.push('select') },
        },
        template: `<VMenu ${controlled ? ':model-value="open"' : ''} @update:model-value="update"><template #activator="{ props }"><VBtn v-bind="props">More</VBtn></template><VListItem tag="div" role="menuitem" @click="select"><span>Select</span></VListItem></VMenu>`,
      })
      await fireEvent.click(screen.getByRole('button', { name: 'More' }))
      expect(events).toEqual(['update:true'])
      clock.mockReturnValue(2_000_000_000_000 + elapsed)
      await fireEvent.click(nested ? screen.getByText('Select') : screen.getByRole('menuitem'))
      expect(events).toEqual(['update:true', 'select', 'update:false'])
      expect(screen.queryByRole('menuitem')).toBeNull()
      expect(screen.getByRole('button', { name: 'More' }).getAttribute('aria-expanded')).toBe('false')
      await fireEvent.click(screen.getByRole('button', { name: 'More' }))
      expect(screen.getByRole('menuitem')).toBeTruthy()
    } finally {
      clock.mockRestore()
    }
  })

  it('preserves an externally controlled open value until its parent changes it', async () => {
    const clock = vi.spyOn(Date, 'now').mockReturnValue(2_000_000_000_000)
    const events: string[] = []
    try {
      await Promise.resolve()
      const view = render({
        components: { VListItem: componentStubs.VListItem, VMenu: componentStubs.VMenu },
        props: { open: Boolean },
        methods: { update(value: boolean) { events.push(`update:${value}`) }, select() { events.push('select') } },
        template: '<VMenu :model-value="open" @update:model-value="update"><VListItem tag="div" role="menuitem" @click="select">Select</VListItem></VMenu>',
      }, { props: { open: true } })
      await fireEvent.click(screen.getByRole('menuitem'))
      expect(events).toEqual(['select', 'update:false'])
      expect(screen.getByRole('menuitem')).toBeTruthy()
      await view.rerender({ open: false })
      expect(screen.queryByRole('menuitem')).toBeNull()
    } finally {
      clock.mockRestore()
    }
  })

  it('keeps disabled item dispatch available for page guard tests while closing the menu', async () => {
    const clock = vi.spyOn(Date, 'now').mockReturnValue(2_000_000_000_000)
    const select = vi.fn()
    try {
      await Promise.resolve()
      render({
        components: { VBtn: componentStubs.VBtn, VListItem: componentStubs.VListItem, VMenu: componentStubs.VMenu },
        methods: { select },
        template: '<VMenu><template #activator="{ props }"><VBtn v-bind="props">More</VBtn></template><VListItem tag="div" role="menuitem" disabled aria-disabled="true" @click="select">Select</VListItem></VMenu>',
      })
      await fireEvent.click(screen.getByRole('button', { name: 'More' }))
      expect(screen.getByRole('menuitem').getAttribute('aria-disabled')).toBe('true')
      await fireEvent.click(screen.getByRole('menuitem'))
      expect(select).toHaveBeenCalledOnce()
      expect(screen.queryByRole('menuitem')).toBeNull()
    } finally {
      clock.mockRestore()
    }
  })

  it('renders RouterLink with real link semantics', () => {
    render({
      components: {
        RouterLink: componentStubs.RouterLink,
      },
      template: '<RouterLink to="/admin/user">Users</RouterLink>',
    })

    expect(screen.getByRole('link', { name: 'Users' }).getAttribute('href')).toBe('/admin/user')
  })
})
