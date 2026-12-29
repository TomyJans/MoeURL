import { cleanup, fireEvent, screen, within } from '@testing-library/vue'
import { afterEach, expect, it, vi } from 'vitest'
import { batchAlice, mountBatchMembership } from '@/test/user-batch-group'

let view: ReturnType<typeof mountBatchMembership> | undefined
afterEach(() => { cleanup(); view?.client.clear(); vi.unstubAllGlobals() })

it('shows OIDC group sources separately and keeps them out of the editable manual selection', async () => {
  view = mountBatchMembership({
    users: [{ ...batchAlice, supplementalGroups: [{ key: 'manual', name: 'Manual support' }], oidcSupplementalGroups: [{ key: 'mapped', name: 'Provider engineering' }] }],
    customGroups: [{ key: 'manual', name: 'Manual support' }, { key: 'mapped', name: 'Provider engineering' }],
  })
  await screen.findByText('alice')
  const source = screen.getByTestId('console-user-oidc-groups')
  expect(within(source).getByText('Provider engineering')).toBeTruthy()
  expect(within(source).getByText('Managed by the login provider')).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'More actions' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Manage supplemental groups' }))
  const dialog = within(screen.getByRole('dialog'))
  expect(dialog.getByRole('checkbox', { name: 'Manual support' })).toHaveProperty('checked', true)
  expect(dialog.getByRole('checkbox', { name: 'Provider engineering' })).toHaveProperty('checked', false)
  expect(view.state.writes).toHaveLength(0)
})
