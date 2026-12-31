import { computed, nextTick, onBeforeUnmount, shallowRef, toRef } from 'vue'
import { useQuery, useQueryClient, type QueryClient } from '@tanstack/vue-query'
import { me, type UserResponse } from '@/entities/auth/api'
import { ApiClientError } from '@/shared/api/client'
import { csvMappingConfigSchema, csvMappingPreferenceKey, CsvMappingPreferenceUnknownError, getCsvMappingPreference, updateCsvMappingPreference, recoverCsvMappingPreference, type CsvMappingConfig, type CsvMappingPreference } from '@/entities/user/csv-mapping-preference'
import { useAccountIdentity } from './useAccountPreferences'
import { getBulkWriteCoordinator, type BulkAuthority } from './csvMappingCoordinator'

const authCacheGenerations = new WeakMap<QueryClient, { value: number }>()
/** Tracks successful auth-cache writes independently of component lifetime. */
function authCacheGeneration(client: QueryClient) {
  let tracker = authCacheGenerations.get(client)
  if (!tracker) {
    tracker = { value: 0 }
    authCacheGenerations.set(client, tracker)
    client.getQueryCache().subscribe(event => {
      if (event.type === 'updated' && event.query.queryKey[0] === 'auth' && event.query.queryKey[1] === 'me' && event.action.type === 'success') tracker!.value++
    })
  }
  return tracker
}

/** Supplies explicit owner reads and shared write safety without hydrating a local mapping. */
export function useCsvMappingPreference() {
  const client = useQueryClient(), identity = useAccountIdentity(), coordinator = getBulkWriteCoordinator(client)
  const authGeneration = authCacheGeneration(client)
  let alive = true, localRevision = 0, readSequence = 0
  let lastContext = coordinator.context(identity.scope.value)
  const error = shallowRef<'forbidden' | 'conflict' | 'invalid' | 'unknown' | 'read' | 'empty' | 'columnMismatch' | null>(null)
  const proposal = shallowRef<{ config: CsvMappingConfig; context: BulkAuthority; localRevision: number; readSequence: number; ticket: ReturnType<typeof coordinator.startRead> } | null>(null)
  const queryKey = computed(() => [...csvMappingPreferenceKey(identity.scope.value.userId), identity.scope.value.epoch])
  const query = useQuery<CsvMappingPreference>({ queryKey, enabled: false, retry: false, staleTime: Infinity })
  // Getter refs forward shared invalidations while preserving operation and ticket identity.
  const operation = toRef(() => coordinator.entry(identity.scope.value.userId).value)
  const recovery = toRef(() => coordinator.recovery(identity.scope.value.userId).value)
  function canRead() {
    const user = client.getQueryData<UserResponse>(['auth', 'me'])?.user
    return client.getQueryState(['auth', 'me'])?.status === 'success' && !!user?.id && user.group !== 'guest' && user.username !== 'guest'
      && user.permissions.includes('short_link:create') && user.permissions.includes('domain:use_default')
  }
  function canUseConfig(config: CsvMappingConfig) {
    if (!canRead()) return false
    const permissions = client.getQueryData<UserResponse>(['auth', 'me'])!.user.permissions
    const metadata = config.columns.title !== null || config.columns.tags !== null
    const advanced = [config.columns.customSlug, config.columns.redirectMode, config.columns.expiresAt, config.columns.maxVisits, config.columns.intermediateDelaySeconds].some(value => value !== null)
    return (!(metadata || advanced) || permissions.includes('short_link:set_metadata')) && (!advanced || permissions.includes('short_link:custom_slug'))
  }
  function current(context: BulkAuthority, revision: number) { return alive && revision === localRevision && identity.isCurrent(context.scope) && coordinator.isCurrent(context, identity.scope.value) && canRead() }
  /** Retires local confirmations for every explicit file or mapping intent, including same-value edits. */
  function retire() { localRevision++; proposal.value = null }
  const unsubscribe = client.getQueryCache().subscribe(event => {
    if (event.query.queryKey[0] !== 'auth' || event.query.queryKey[1] !== 'me') return
    const context = coordinator.context(identity.scope.value)
    if (context.scope !== lastContext.scope || context.authority !== lastContext.authority) { lastContext = context; retire() }
  })
  function report(failure: unknown, context: BulkAuthority, revision: number, writing: boolean) {
    if (!current(context, revision)) return
    proposal.value = null
    error.value = failure instanceof ApiClientError && [120001, 401, 403].includes(failure.code) ? 'forbidden'
      : failure instanceof ApiClientError && failure.code === 300104 ? 'conflict'
        : failure instanceof ApiClientError && failure.code === 100001 ? 'invalid' : writing ? 'unknown' : 'read'
    if (error.value === 'forbidden') {
      retire()
      const generation = authGeneration.value
      // Publish only a successful current-identity refresh, independently of this component.
      void me().then(value => {
        if (identity.isCurrent(context.scope) && coordinator.isCurrent(context, identity.scope.value) && generation === authGeneration.value) client.setQueryData(['auth', 'me'], value)
      }).catch(() => undefined)
    }
  }
  /** GET updates a current snapshot without releasing any unresolved server write. */
  async function read(): Promise<CsvMappingPreference | null> {
    if (!alive || !canRead() || client.getQueryState(queryKey.value)?.fetchStatus === 'fetching') return null
    const context = coordinator.context(identity.scope.value), revision = localRevision, sequence = ++readSequence, key = queryKey.value
    const ticket = coordinator.startRead(context)
    proposal.value = null; error.value = null
    try {
      const value = await client.fetchQuery({ queryKey: key, staleTime: 0, retry: false, queryFn: async () => {
        const result = await getCsvMappingPreference(context.userId)
        if (!current(context, revision) || sequence !== readSequence || !coordinator.acceptsRead(ticket, coordinator.context(identity.scope.value))) throw new Error('Preference read retired')
        return result
      } })
      await nextTick()
      if (!current(context, revision) || sequence !== readSequence || !coordinator.acceptsRead(ticket, coordinator.context(identity.scope.value)) || client.getQueryState(key)?.fetchStatus !== 'idle') return null
      return value
    } catch (failure) {
      if (sequence === readSequence && coordinator.acceptsRead(ticket, coordinator.context(identity.scope.value))) report(failure, context, revision, false)
      return null
    }
  }
  async function write(config: CsvMappingConfig | null, expectedUpdatedAt: string | null) {
    if (!alive || !canRead() || config !== null && (!csvMappingConfigSchema.safeParse(config).success || !canUseConfig(config))) return null
    const context = coordinator.context(identity.scope.value), revision = localRevision, key = queryKey.value
    const registered = coordinator.begin('preset', context, { config, expectedUpdatedAt })
    if (!registered) return null
    proposal.value = null; error.value = null
    try {
      const value = await updateCsvMappingPreference(registered.input as { config: CsvMappingConfig | null; expectedUpdatedAt: string | null }, context.userId)
      const valid = current(context, revision)
      if (valid) client.setQueryData(key, value)
      coordinator.finish(registered, 'success', valid)
      if (!valid) return null
      return value
    } catch (failure) {
      const valid = current(context, revision)
      report(failure, context, revision, true)
      coordinator.finish(registered, failure instanceof CsvMappingPreferenceUnknownError ? 'unknown' : 'failure', valid)
      return null
    }
  }
  /** Only a successful explicit server-side CAS barrier may release a preset block. */
  async function recover(): Promise<CsvMappingPreference | null> {
    if (!alive || !canRead()) return null
    const context = coordinator.context(identity.scope.value)
    const ticket = coordinator.startRecovery(context)
    if (!ticket) return null
    retire(); error.value = null
    const revision = localRevision, key = queryKey.value
    try {
      const value = await recoverCsvMappingPreference(context.userId)
      await nextTick()
      const valid = current(context, revision) && coordinator.canFinishRecovery(ticket, coordinator.context(identity.scope.value))
      if (valid) client.setQueryData(key, value)
      return coordinator.finishRecovery(ticket, 'success', coordinator.context(identity.scope.value), valid) ? value : null
    } catch (failure) {
      report(failure, context, revision, true)
      coordinator.finishRecovery(ticket, failure instanceof CsvMappingPreferenceUnknownError ? 'unknown' : 'failure', coordinator.context(identity.scope.value), false)
      return null
    }
  }
  /** Prepares a confirmation only for the current local file width and authority. */
  async function load(columnCount: number) {
    error.value = null
    const context = coordinator.context(identity.scope.value), revision = localRevision
    const ticket = coordinator.startRead(context)
    const value = await read()
    if (!current(context, revision) || !coordinator.acceptsRead(ticket, coordinator.context(identity.scope.value))) return null
    if (!value) { error.value ??= 'read'; return null }
    if (!value.config) { error.value = 'empty'; return null }
    if (value.config.columnCount !== columnCount) { error.value = 'columnMismatch'; return null }
    if (!canUseConfig(value.config)) { error.value = 'forbidden'; return null }
    proposal.value = { config: value.config, context: coordinator.context(identity.scope.value), localRevision, readSequence, ticket }
    return value.config
  }
  /** Consumes an approval once while leaving application of controls to the caller. */
  function confirmLoad() {
    const value = proposal.value
    proposal.value = null
    if (!value || value.readSequence !== readSequence || !current(value.context, value.localRevision) || !coordinator.acceptsRead(value.ticket, coordinator.context(identity.scope.value)) || !canUseConfig(value.config)) return null
    return csvMappingConfigSchema.parse(value.config)
  }
  onBeforeUnmount(() => { alive = false; retire(); unsubscribe() })
  return { query, queryKey, operation, recovery, error, proposal, read, recover, save: write, clear: (version: string | null) => write(null, version), load, confirmLoad, retire, canUseConfig, history: () => coordinator.history(identity.scope.value.userId) }
}
