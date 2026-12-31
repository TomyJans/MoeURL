import { QueryClient } from '@tanstack/vue-query'
import { expect, it } from 'vitest'
import { getBulkWriteCoordinator } from './csvMappingCoordinator'

const user = { id: 'A', username: 'owner', group: 'user', supplementalGroups: ['g2', 'g1'], permissions: ['short_link:create', 'domain:use_default'] }
function fixture() {
  const client = new QueryClient()
  client.setQueryData(['auth', 'me'], { user })
  const coordinator = getBulkWriteCoordinator(client)
  const scope = { userId: 'A', epoch: 1 }
  return { client, coordinator, scope, context: () => coordinator.context(scope) }
}
it('shares the account lock across consumers while isolating QueryClients and other accounts', () => {
  const { client, coordinator, context } = fixture()
  const operation = coordinator.begin('preset', context(), { config: null, expectedUpdatedAt: null })!
  expect(operation).not.toBeNull()
  expect(getBulkWriteCoordinator(client).entry('A').value).toBe(operation)
  expect(coordinator.begin('create', context(), { requestId: 'other' })).toBeNull()
  expect(coordinator.entry('B').value).toBeNull()
  expect(getBulkWriteCoordinator(new QueryClient()).entry('A').value).toBeNull()
})
it('freezes metadata, retains unknown operations, and only accepts a post-transport read ticket', () => {
  const { coordinator, context } = fixture()
  const input = { config: { columns: { target: 0 } }, expectedUpdatedAt: null }
  const operation = coordinator.begin('preset', context(), input)!
  input.config.columns.target = 7
  expect(operation.input).toEqual({ config: { columns: { target: 0 } }, expectedUpdatedAt: null })
  expect(coordinator.startRecovery(context())).toBeNull()
  coordinator.finish(operation, 'unknown', true)
  expect(coordinator.acceptsRead(coordinator.startRead(context()), context())).toBe(true)
  expect(coordinator.entry('A').value?.status).toBe('unknown')
  const fresh = coordinator.startRecovery(context())!
  expect(coordinator.finishRecovery(fresh, 'success', context(), true)).toBe(true)
  expect(coordinator.entry('A').value).toBeNull()
  expect(coordinator.history('A')).toEqual([expect.objectContaining({ id: operation.id, outcome: 'unknown', superseded: true })])
  const next = coordinator.begin('preset', context(), { config: null })!
  coordinator.finish(operation, 'success', true)
  expect(coordinator.entry('A').value).toBe(next)
})
it('requires a current authority round after A to B to A and preserves the unknown history', () => {
  const { client, coordinator, context } = fixture()
  const old = context()
  const operation = coordinator.begin('preset', old, {})!
  client.setQueryData(['auth', 'me'], { user: { ...user, group: 'admin' } })
  client.setQueryData(['auth', 'me'], { user })
  expect(coordinator.isCurrent(old, old.scope)).toBe(false)
  coordinator.finish(operation, 'success', false)
  const read = coordinator.startRecovery(context())!
  client.setQueryData(['auth', 'me'], { user: { ...user, permissions: [] } })
  client.setQueryData(['auth', 'me'], { user })
  expect(coordinator.finishRecovery(read, 'success', context(), true)).toBe(false)
  expect(coordinator.finishRecovery(coordinator.startRecovery(context())!, 'success', context(), true)).toBe(true)
})
it('normalizes permission ordering but tracks query errors and scope identity', () => {
  const { client, coordinator, context, scope } = fixture()
  const first = context()
  client.setQueryData(['auth', 'me'], { user: { ...user, supplementalGroups: ['g1', 'g2', 'g1'], permissions: [...user.permissions].reverse() } })
  expect(coordinator.isCurrent(first, scope)).toBe(true)
  expect(coordinator.isCurrent(first, { ...scope })).toBe(false)
  client.getQueryCache().find({ queryKey: ['auth', 'me'] })!.setState({ status: 'error' })
  expect(coordinator.isCurrent(first, scope)).toBe(false)
})
it('keeps creation unknown through definite retry failures and prevents a preset GET from releasing it', () => {
  const { coordinator, context } = fixture()
  const input = { requestId: 'frozen', targetUrls: ['https://example.com'] }
  const operation = coordinator.begin('create', context(), input)!
  coordinator.finish(operation, 'unknown', true)
  expect(coordinator.startRecovery(context())).toBeNull()
  expect(coordinator.begin('preset', context(), {})).toBeNull()
  expect(coordinator.begin('create', context(), input, operation)).toBe(operation)
  coordinator.finish(operation, 'failure', true)
  expect(coordinator.entry('A').value?.status).toBe('unknown')
  coordinator.discardCreate(operation)
  expect(coordinator.entry('A').value).toBeNull()
})
it('keeps every unresolved creation registered while retiring only its own definite result', () => {
  const { coordinator, context } = fixture()
  const old = coordinator.begin('create', context(), { requestId: 'old' })!
  coordinator.finish(old, 'unknown', true)
  const newer = coordinator.begin('create', context(), { requestId: 'new' })!
  coordinator.finish(old, 'failure', true)
  expect(coordinator.entry('A').value).toBe(newer)
  coordinator.finish(newer, 'success', true)
  expect(coordinator.entry('A').value).toBe(old)
  expect(coordinator.begin('preset', context(), {})).toBeNull()
  coordinator.discardCreate(old)
  expect(coordinator.entry('A').value).toBeNull()
})
it('isolates retrying recovery attempts and a later new write from older barrier callbacks', () => {
  const { coordinator, context } = fixture()
  const operation = coordinator.begin('preset', context(), {})!
  coordinator.finish(operation, 'unknown', true)
  const old = coordinator.startRecovery(context())!
  coordinator.finishRecovery(old, 'unknown', context(), true)
  const fresh = coordinator.startRecovery(context())!
  expect(coordinator.finishRecovery(old, 'success', context(), true)).toBe(false)
  expect(coordinator.entry('A').value).toBe(operation)
  expect(coordinator.finishRecovery(fresh, 'success', context(), true)).toBe(true)
  const newOperation = coordinator.begin('preset', context(), {})!
  expect(coordinator.finishRecovery(fresh, 'success', context(), true)).toBe(false)
  expect(coordinator.entry('A').value).toBe(newOperation)
})
it('rejects a stale creation retry and cannot discard a currently transmitting request', () => {
  const { coordinator, context } = fixture()
  expect(coordinator.history('A')).toEqual([])
  const old = coordinator.begin('create', context(), {})!
  coordinator.discardCreate(old)
  expect(coordinator.entry('A').value).toBe(old)
  coordinator.finish(old, 'unknown', true)
  coordinator.discardCreate(old)
  const next = coordinator.begin('create', context(), {})!
  expect(coordinator.begin('create', context(), {}, old)).toBeNull()
  expect(coordinator.entry('A').value).toBe(next)
})
it('releases the preset gate after the last creation receives a definite success', () => {
  const { coordinator, context } = fixture()
  const operation = coordinator.begin('create', context(), { requestId: 'done' })!
  coordinator.finish(operation, 'success', true)
  expect(coordinator.entry('A').value).toBeNull()
  expect(coordinator.begin('preset', context(), { config: null })).not.toBeNull()
})
