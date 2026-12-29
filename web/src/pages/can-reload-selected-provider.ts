export function canReloadSelectedProvider(mutationPending: boolean, providerID: string | undefined, conflictedProviderIDs: ReadonlySet<string>) {
  return !mutationPending && providerID !== undefined && conflictedProviderIDs.has(providerID)
}
