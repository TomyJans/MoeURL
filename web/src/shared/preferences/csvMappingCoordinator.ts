import { shallowRef, triggerRef, type ShallowRef } from 'vue'
import { QueryClient } from '@tanstack/vue-query'
import type { UserResponse } from '@/entities/auth/api'

interface Scope { userId: string; epoch: number }
export interface BulkAuthority { scope: Scope; userId: string; authority: number }
export interface BulkWriteOperation {
  readonly id: number
  readonly kind: 'preset' | 'create'
  readonly context: BulkAuthority
  readonly input: unknown
  status: 'inFlight' | 'unknown'
  hadUnknown: boolean
  outcome?: 'success' | 'failure' | 'unknown'
}
interface RecoveryAttempt {
  id: number
  operation: BulkWriteOperation
  context: BulkAuthority
  status: 'inFlight' | 'unknown' | 'failed'
}
const coordinators = new WeakMap<QueryClient, ReturnType<typeof createCoordinator>>()

/** Detaches a complete JSON payload from any subsequent mutable form changes. */
function freezeJson(value: unknown): unknown {
  if (Array.isArray(value)) return Object.freeze(value.map(freezeJson))
  if (value !== null && typeof value === 'object') return Object.freeze(Object.fromEntries(Object.entries(value).map(([key, item]) => [key, freezeJson(item)])))
  return value
}
/** Owns per-account safety state for the lifetime of one QueryClient. */
function createCoordinator(client: QueryClient) {
  const entries = new Map<string, ShallowRef<BulkWriteOperation | null>>()
  const creations = new Map<string, Map<number, BulkWriteOperation>>()
  const versions = new Map<string, number>()
  const recoveries = new Map<string, ShallowRef<RecoveryAttempt | null>>()
  const histories = new Map<string, Array<{ id: number; outcome: BulkWriteOperation['outcome']; superseded: true }>>()
  let sequence = 0, authority = 0, signature = ''
  function reconcile() {
    const user = client.getQueryData<UserResponse>(['auth', 'me'])?.user
    const ordered = (values: string[] = []) => [...new Set(values)].sort()
    const next = JSON.stringify([client.getQueryState(['auth', 'me'])?.status, user?.id, user?.group, ordered(user?.supplementalGroups), ordered(user?.permissions)])
    if (signature !== next) { signature = next; authority++ }
  }
  client.getQueryCache().subscribe(event => { if (event.query.queryKey[0] === 'auth' && event.query.queryKey[1] === 'me') reconcile() })
  function entry(userId: string) {
    let value = entries.get(userId)
    if (!value) { value = shallowRef<BulkWriteOperation | null>(null); entries.set(userId, value) }
    return value
  }
  function context(scope: Scope): BulkAuthority { reconcile(); return { scope, userId: scope.userId, authority } }
  function recovery(userId: string) {
    let value = recoveries.get(userId)
    if (!value) { value = shallowRef<RecoveryAttempt | null>(null); recoveries.set(userId, value) }
    return value
  }
  function isCurrent(candidate: BulkAuthority, scope: Scope) { reconcile(); return candidate.scope === scope && candidate.authority === authority && candidate.userId === scope.userId }
  function begin(kind: BulkWriteOperation['kind'], current: BulkAuthority, input: unknown, retry?: BulkWriteOperation | null) {
    const state = entry(current.userId), existing = state.value
    if (existing) {
      if (kind !== 'create' || existing.kind !== 'create') return null
      if (retry) {
        if (creations.get(current.userId)?.get(retry.id) !== retry || retry.status !== 'unknown') return null
        retry.status = 'inFlight'; triggerRef(state)
        return retry
      }
    }
    const operation: BulkWriteOperation = { id: ++sequence, kind, context: current, input: freezeJson(input), status: 'inFlight', hadUnknown: false }
    versions.set(current.userId, operation.id)
    if (kind === 'create') {
      const active = creations.get(current.userId) ?? new Map<number, BulkWriteOperation>()
      active.set(operation.id, operation); creations.set(current.userId, active)
    }
    state.value = operation
    return operation
  }
  function finish(operation: BulkWriteOperation, outcome: NonNullable<BulkWriteOperation['outcome']>, current: boolean) {
    const state = entry(operation.context.userId)
    const active = creations.get(operation.context.userId)
    if (operation.kind === 'create' ? active?.get(operation.id) !== operation : state.value !== operation) return
    operation.outcome = outcome
    if (outcome === 'unknown') operation.hadUnknown = true
    if (outcome === 'unknown' || !current || operation.hadUnknown && outcome === 'failure') {
      operation.status = 'unknown'; triggerRef(state)
    } else if (operation.kind === 'create') {
      active!.delete(operation.id)
      state.value = [...active!.values()].at(-1) ?? null
    } else state.value = null
  }
  function startRead(current: BulkAuthority) {
    const operation = entry(current.userId).value
    return { context: current, operation, version: versions.get(current.userId) ?? 0 }
  }
  function acceptsRead(ticket: ReturnType<typeof startRead>, current: BulkAuthority) {
    return ticket.context.userId === current.userId && ticket.version === (versions.get(current.userId) ?? 0)
      && isCurrent(ticket.context, current.scope) && current.authority === ticket.context.authority && entry(current.userId).value === ticket.operation
  }
  function startRecovery(current: BulkAuthority) {
    const operation = entry(current.userId).value
    if (operation?.kind !== 'preset' || operation.status !== 'unknown' || recovery(current.userId).value?.status === 'inFlight') return null
    const ticket: RecoveryAttempt = { id: ++sequence, operation, context: current, status: 'inFlight' }
    versions.set(current.userId, ticket.id)
    recovery(current.userId).value = ticket
    return ticket
  }
  function canFinishRecovery(ticket: RecoveryAttempt, current: BulkAuthority) {
    return recovery(current.userId).value === ticket && entry(current.userId).value === ticket.operation
      && versions.get(current.userId) === ticket.id && isCurrent(ticket.context, current.scope) && ticket.context.authority === current.authority
  }
  function finishRecovery(ticket: RecoveryAttempt, outcome: 'success' | 'failure' | 'unknown', current: BulkAuthority, active: boolean) {
    const state = recovery(ticket.context.userId)
    if (state.value !== ticket) return false
    if (outcome !== 'success' || !active || !canFinishRecovery(ticket, current)) {
      ticket.status = outcome === 'failure' ? 'failed' : 'unknown'; triggerRef(state)
      return false
    }
    const history = histories.get(current.userId) ?? []
    history.push({ id: ticket.operation.id, outcome: ticket.operation.outcome, superseded: true }); histories.set(current.userId, history)
    entry(current.userId).value = null
    state.value = null
    return true
  }
  function discardCreate(operation: BulkWriteOperation) {
    const active = creations.get(operation.context.userId)
    if (operation.kind === 'create' && operation.status === 'unknown' && active?.get(operation.id) === operation) {
      active.delete(operation.id)
      entry(operation.context.userId).value = [...active.values()].at(-1) ?? null
    }
  }
  return { entry, context, isCurrent, begin, finish, startRead, acceptsRead, recovery, startRecovery, canFinishRecovery, finishRecovery, discardCreate, history: (userId: string) => histories.get(userId) ?? [] }
}

/** Shares locks without tying them to query cache entries or component lifecycle. */
export function getBulkWriteCoordinator(client: QueryClient) {
  let coordinator = coordinators.get(client)
  if (!coordinator) { coordinator = createCoordinator(client); coordinators.set(client, coordinator) }
  return coordinator
}
