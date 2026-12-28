import { cleanup, fireEvent, render, screen, within } from '@testing-library/vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, ref } from 'vue'

import { componentStubs } from '@/test/component-stubs'
import type { OIDCGroupMappingConfig } from '@/entities/oidc/group-mapping'
import type { UserGroupListResponse } from '@/entities/user-group/api'

import OIDCGroupMappingEditor from './OIDCGroupMappingEditor.vue'

const state = vi.hoisted(() => ({
  data: undefined as unknown as ReturnType<typeof ref<UserGroupListResponse | undefined>>,
  error: undefined as unknown as ReturnType<typeof ref<boolean>>,
  pending: undefined as unknown as ReturnType<typeof ref<boolean>>,
  refetch: vi.fn(),
}))

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('@/entities/user-group/api', () => ({ listUserGroups: vi.fn() }))
vi.mock('@tanstack/vue-query', () => ({
  useQuery: vi.fn(() => ({ data: state.data, isError: state.error, isPending: state.pending, refetch: state.refetch })),
}))

const customKey = '00000000-0000-4000-8000-000000000951'
const defaultGroups = {
  groups: [
    { key: 'user', name: 'User', description: '', builtin: true, editable: true, memberCount: 0, permissions: [], updatedAt: '2026-09-11T00:00:00Z' },
    { key: customKey, name: 'Engineering', description: '', builtin: false, editable: true, memberCount: 0, permissions: [], updatedAt: '2026-09-11T00:00:00Z' },
  ],
  permissions: [],
  presets: [],
} satisfies UserGroupListResponse

function mountEditor(initial: OIDCGroupMappingConfig = { enabled: true, claimName: 'groups', mappings: [] }, disabled = false) {
  const Harness = defineComponent({
    setup() {
      const model = ref(initial)
      return () => h(OIDCGroupMappingEditor, { modelValue: model.value, disabled, 'onUpdate:modelValue': value => { model.value = value } })
    },
  })
  return render(Harness, { global: { stubs: componentStubs } })
}

beforeEach(() => {
  state.data = ref(defaultGroups)
  state.error = ref(false)
  state.pending = ref(false)
  state.refetch.mockReset()
})
afterEach(cleanup)

describe('OIDCGroupMappingEditor', () => {
  it('filters builtin groups and keeps external values exactly as entered', async () => {
    mountEditor({ enabled: true, claimName: 'groups', mappings: [{ externalValue: 'Engineering', groupKey: customKey }] })
    const select = screen.getByTestId('oidc-group-mapping-target').querySelector('select') as HTMLSelectElement
    expect([...select.options].map(option => option.value)).toEqual([customKey])
    expect(select.value).toBe(customKey)
    const externalInput = screen.getByTestId('oidc-group-mapping-external').querySelector('input') as HTMLInputElement
    await fireEvent.update(externalInput, ' Engineering ')
    expect(externalInput.value).toBe(' Engineering ')
    await fireEvent.update(select as HTMLElement, customKey)
    expect(select.value).toBe(customKey)
    await fireEvent.update(screen.getByTestId('oidc-group-mapping-claim').querySelector('input') as HTMLElement, 'roles')
    expect(screen.getByTestId('oidc-group-mapping-claim').querySelector('input')).toHaveProperty('value', 'roles')
  })

  it('adds and removes rows and blocks a 101st mapping', async () => {
    mountEditor()
    await fireEvent.click(screen.getByTestId('oidc-group-mapping-add'))
    expect(screen.getAllByTestId('oidc-group-mapping-row')).toHaveLength(1)
    await fireEvent.click(screen.getByTestId('oidc-group-mapping-remove'))
    expect(screen.queryAllByTestId('oidc-group-mapping-row')).toHaveLength(0)

    const mappings = Array.from({ length: 100 }, (_, index) => ({ externalValue: `group-${index}`, groupKey: customKey }))
    const view = mountEditor({ enabled: true, claimName: 'groups', mappings })
    expect((within(view.container as HTMLElement).getByTestId('oidc-group-mapping-add') as HTMLElement).hasAttribute('disabled')).toBe(true)
  })

  it('shows a loading failure and retries the group list', async () => {
    state.error.value = true
    mountEditor()
    expect(screen.getByText('oidc.groupMapping.loadFailed')).toBeTruthy()
    await fireEvent.click(screen.getByRole('button', { name: 'oidc.groupMapping.retry' }))
    expect(state.refetch).toHaveBeenCalledOnce()
  })

  it('shows loading and empty states and respects disabled rows', async () => {
    state.pending.value = true
    mountEditor()
    expect(screen.getByRole('progressbar')).toBeTruthy()
    cleanup()

    state.pending.value = false
    state.data.value = undefined
    mountEditor()
    expect(screen.getByText('oidc.groupMapping.empty')).toBeTruthy()
    cleanup()

    state.data.value = defaultGroups
    const existing = mountEditor({ enabled: true, claimName: 'groups', mappings: [{ externalValue: 'Engineering', groupKey: customKey }] })
    await fireEvent.click(within(existing.container as HTMLElement).getByTestId('oidc-group-mapping-add'))
    cleanup()
    const disabled = mountEditor({ enabled: true, claimName: 'groups', mappings: [{ externalValue: 'Engineering', groupKey: customKey }] }, true)
    const disabledRemove = within(disabled.container as HTMLElement).getByTestId('oidc-group-mapping-remove') as HTMLElement
    const disabledAdd = within(disabled.container as HTMLElement).getByTestId('oidc-group-mapping-add') as HTMLElement
    expect(disabledRemove).toHaveProperty('disabled', true)
    expect(disabledAdd).toHaveProperty('disabled', true)
    await fireEvent.click(disabledRemove)
    await fireEvent.click(disabledAdd)
  })
})
