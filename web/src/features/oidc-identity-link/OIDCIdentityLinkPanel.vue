<template>
  <section class="oidc-identity-link" data-testid="oidc-identity-link-panel">
    <h2>{{ t('oidcIdentityLink.title') }}</h2>
    <p>{{ t('oidcIdentityLink.description') }}</p>
    <v-alert v-if="callbackMessage" type="info" variant="tonal" role="status">{{ t(`oidcIdentityLink.${callbackMessage}`) }}</v-alert>
    <v-progress-linear v-if="eligible && query.isPending.value" indeterminate />
    <v-alert v-if="eligible && unknown" type="warning" variant="tonal" role="status">
      <p>{{ isUnlinkUnknown ? t('oidcIdentityLink.resultUnknown') : t('oidcIdentityLink.nonUnlinkResultUnknown') }}</p>
      <p>{{ isUnlinkUnknown ? t('oidcIdentityLink.recoveryWarning') : t('oidcIdentityLink.nonUnlinkUnknownHelp') }}</p>
      <div class="oidc-identity-link__actions">
        <v-btn v-if="isUnlinkUnknown" variant="tonal" :disabled="recovering" :loading="recovering" @click="recover">{{ operationId ? t('oidcIdentityLink.executeRecovery') : t('oidcIdentityLink.prepareRecovery') }}</v-btn>
        <v-btn v-if="isUnlinkUnknown && canRestartRecovery" variant="text" :disabled="recovering" @click="restartRecovery">{{ t('oidcIdentityLink.restartRecovery') }}</v-btn>
      </div>
      <p v-if="isUnlinkUnknown && operationId" role="status">{{ t('oidcIdentityLink.recoveryPrepared') }}</p>
      <p v-if="isUnlinkUnknown && recoveryStatus.error" role="alert">{{ t('oidcIdentityLink.recoveryFailed') }}</p>
    </v-alert>
    <v-alert v-if="eligible && !unknown && query.isError.value" type="error" variant="tonal">
      {{ t('oidcIdentityLink.loadFailed') }}
      <v-btn variant="text" :disabled="query.isFetching.value" @click="query.refetch()">{{ t('oidcIdentityLink.retry') }}</v-btn>
    </v-alert>
    <template v-else-if="eligible && directory && !unknown">
      <p v-if="directory.reauthenticationRequired">{{ t('oidcIdentityLink.reauthenticationRequired') }}</p>
      <p v-else-if="directory.canLink && !directory.requiresPassword">{{ t('oidcIdentityLink.recentAuthentication') }}</p>
      <p v-else-if="!directory.canLink">{{ t('oidcIdentityLink.passwordRequired') }}</p>
      <p v-if="directory.providers.length === 0">{{ t('oidcIdentityLink.empty') }}</p>
      <ul class="oidc-identity-link__providers">
        <li v-for="provider in directory.providers" :key="provider.key" :data-provider-key="provider.key">
          <div>
            <strong>{{ provider.displayName }}</strong>
            <span>{{ t(provider.linked ? 'oidcIdentityLink.linked' : 'oidcIdentityLink.notLinked') }}</span>
            <span v-if="!provider.available">{{ t('oidcIdentityLink.unavailable') }}</span>
          </div>
          <v-btn v-if="directory.canLink && provider.available && !provider.linked" :disabled="locked" variant="tonal" @click="begin(provider.key)">{{ t('oidcIdentityLink.link') }}</v-btn>
          <v-btn v-if="directory.canUnlink && provider.linked" :disabled="locked || unknown" variant="text" @click="beginUnlink(provider.key)">{{ t('oidcIdentityLink.unlink') }}</v-btn>
        </li>
      </ul>
    </template>
    <v-dialog :model-value="unlinkSelected !== null" max-width="560" scrollable @update:model-value="closeUnlink">
      <v-card>
        <v-card-title class="oidc-identity-link__dialog-title">{{ t('oidcIdentityLink.unlinkTitle') }}</v-card-title>
        <v-card-text>
          <form id="oidc-identity-unlink-form" data-testid="oidc-identity-unlink-form" class="oidc-identity-link__form" novalidate @submit.prevent="submitUnlink">
            <p>{{ t('oidcIdentityLink.unlinkWarning') }}</p>
            <v-text-field v-model="currentPassword" :label="t('oidcIdentityLink.currentPassword')" :error-messages="errors.currentPassword" :disabled="pending" type="password" autocomplete="current-password" variant="outlined" />
          </form>
        </v-card-text>
        <v-card-actions class="oidc-identity-link__actions">
          <v-btn type="button" variant="text" @click="closeUnlink">{{ t('oidcIdentityLink.cancel') }}</v-btn>
          <v-btn type="submit" form="oidc-identity-unlink-form" color="error" :disabled="locked || unknown" :loading="pending">{{ t('oidcIdentityLink.unlinkConfirm') }}</v-btn>
        </v-card-actions>
      </v-card>
    </v-dialog>
    <v-dialog :model-value="selected !== null" max-width="560" scrollable @update:model-value="closeConfirmation">
      <v-card>
        <v-card-title class="oidc-identity-link__dialog-title">{{ t('oidcIdentityLink.confirmTitle') }}</v-card-title>
        <v-card-text>
          <form id="oidc-identity-link-form" data-testid="oidc-identity-link-form" class="oidc-identity-link__form" novalidate @submit.prevent="submit">
            <p>{{ t('oidcIdentityLink.confirmation') }}</p>
            <v-text-field v-if="directory?.requiresPassword" v-model="currentPassword" :label="t('oidcIdentityLink.currentPassword')" :error-messages="errors.currentPassword" :disabled="pending" type="password" autocomplete="current-password" variant="outlined" />
          </form>
        </v-card-text>
        <v-card-actions class="oidc-identity-link__actions">
          <v-btn type="button" variant="text" @click="closeConfirmation">{{ t('oidcIdentityLink.cancel') }}</v-btn>
          <v-btn type="submit" form="oidc-identity-link-form" color="primary" :disabled="locked" :loading="pending">{{ t('oidcIdentityLink.continue') }}</v-btn>
        </v-card-actions>
      </v-card>
    </v-dialog>
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { useQuery, useQueryClient } from '@tanstack/vue-query'
import { useForm } from 'vee-validate'
import { z } from 'zod'
import { toast } from 'vue-sonner'
import { getOIDCIdentities, startOIDCIdentityLink, navigateOIDCIdentityLink, unlinkOIDCIdentity, prepareOIDCIdentityUnlinkRecovery, executeOIDCIdentityUnlinkRecovery, hasOIDCIdentityUnknown, hasOIDCIdentityUnlinkUnknown, hasOIDCIdentityUnknownForEpoch, hasOIDCIdentityRecoveryReceipt as hasRecoveryReceipt, getOIDCIdentityRecoveryOperation, getOIDCIdentityRecoveryStatus, setOIDCIdentityRecoveryStatus, clearOIDCIdentityRecoveryStatus, restartOIDCIdentityRecovery, hasOIDCIdentityInFlight, getCredentialOperationClaim, releaseCredentialOperation, hasOIDCIdentityRecoveryExecuteUnknown, clearOIDCIdentityUnknown, oidcIdentityRecoveryRevision, type OIDCIdentityLinkInput, type OIDCIdentityUnlinkInput } from '@/entities/oidc/identity-link'
import { ApiClientError } from '@/shared/api/client'
import { useAccountIdentity, revokeAccountIdentity } from '@/shared/preferences/useAccountPreferences'

const props = defineProps<{ userId: string; active: boolean }>()
const emit = defineEmits<{ sessionRevoked: [] }>()
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const client = useQueryClient()
const identity = useAccountIdentity()
const mounted = ref(true)
const pending = ref(false)
const recovering = ref(false)
const unknown = computed(() => { void oidcIdentityRecoveryRevision.value; return hasOIDCIdentityUnknownForEpoch(props.userId, identity.scope.value.epoch) })
const isUnlinkUnknown = computed(() => { void oidcIdentityRecoveryRevision.value; return hasOIDCIdentityUnlinkUnknown(props.userId) })
const operationId = computed(() => { void oidcIdentityRecoveryRevision.value; return getOIDCIdentityRecoveryOperation(props.userId) })
const recoveryStatus = computed(() => { void oidcIdentityRecoveryRevision.value; return getOIDCIdentityRecoveryStatus(props.userId) })
const canRestartRecovery = computed(() => recoveryStatus.value.conflict && !!operationId.value && !hasOIDCIdentityRecoveryExecuteUnknown(props.userId))
const revoked = ref(false)
const selected = ref<string | null>(null)
const unlinkSelected = ref<string | null>(null)
const { values, errors, defineField, setErrors, resetForm } = useForm({ initialValues: { currentPassword: '' } })
const [currentPassword] = defineField('currentPassword')
let requestInput: OIDCIdentityLinkInput | OIDCIdentityUnlinkInput | undefined
let sequence = 0
let navigationClaim: { claim: NonNullable<ReturnType<typeof getCredentialOperationClaim>>; owner: { userId: string; epoch: number } } | undefined
const passwordSchema = z.string().refine(value => value.length > 0 && !/[\uD800-\uDFFF]/u.test(value) && new globalThis.TextEncoder().encode(value).length <= 4096)
const eligible = computed(() => mounted.value && props.active && !revoked.value && !!props.userId && identity.scope.value.userId === props.userId)
const queryKey = computed(() => ['account', 'oidc-identities', identity.scope.value.userId, identity.scope.value.epoch] as const)
const callbackMessages: Record<string, string> = { linked: 'returned', failed: 'failed', conflict: 'conflict', not_allowed: 'notAllowed', session_expired: 'sessionExpired', reauthentication_required: 'reauthenticationRequired' }
const marker = route.query?.oidcLinkResult
const callbackMessage = ref(typeof marker === 'string' ? Object.hasOwn(callbackMessages, marker) ? callbackMessages[marker] : 'failed' : marker === undefined ? '' : 'failed')
if (marker !== undefined) {
  const query = { ...route.query }
  delete query.oidcLinkResult
  void router.replace({ path: '/profile', query })
}

const query = useQuery({
  queryKey, enabled: eligible, retry: false,
  /** Captures this login epoch before HTTP and checks it again before publishing. */
  async queryFn({ signal, queryKey: [, , userId, epoch] }) {
    const owner = identity.scope.value
    if (signal.aborted || !eligible.value || (hasOIDCIdentityUnknown(userId) && !hasRecoveryReceipt(userId)) || owner.userId !== userId || owner.epoch !== epoch) throw new Error('Identity unavailable')
    try {
      const value = await getOIDCIdentities(owner.userId)
      if (signal.aborted || !identity.isCurrent(owner) || !eligible.value) throw new Error('Identity unavailable')
      return value
    } catch (error) {
      if (!signal.aborted && identity.isCurrent(owner) && eligible.value && error instanceof ApiClientError && error.code === 401) void expireSession()
      throw directoryUnavailable()
    }
  },
})
const directory = query.data
const locked = computed(() => { void oidcIdentityRecoveryRevision.value; return !eligible.value || pending.value || recovering.value || hasOIDCIdentityInFlight(props.userId) || query.isFetching.value || query.isError.value || (!directory.value?.canLink && !directory.value?.canUnlink) || directory.value?.reauthenticationRequired })
/** Keeps upstream protocol details and secrets outside the query error tree. */
function directoryUnavailable() { return new Error('Identity directory unavailable') }
watch(identity.scope, (_owner, previous) => {
  closeConfirmation()
  closeUnlink()
  callbackMessage.value = ''
  const key = ['account', 'oidc-identities', previous.userId, previous.epoch]
  void client.cancelQueries({ queryKey: key, exact: true })
  client.removeQueries({ queryKey: key, exact: true })
}, { flush: 'sync' })
watch(() => props.active, value => { if (!value) { closeConfirmation(); closeUnlink() } }, { flush: 'sync' })
watch(query.isError, value => { if (value) { closeConfirmation(); closeUnlink() } }, { flush: 'sync' })
function onPageShow(event: globalThis.PageTransitionEvent) {
  const navigation = navigationClaim
  if (!event.persisted || !navigation) return
  if (!navigation.claim || !releaseCredentialOperation(navigation.claim)) return
  navigationClaim = undefined
  if (eligible.value && identity.isCurrent(navigation.owner)) void query.refetch()
}
globalThis.window.addEventListener('pageshow', onPageShow)
onBeforeUnmount(() => { mounted.value = false; globalThis.window.removeEventListener('pageshow', onPageShow); closeConfirmation(); closeUnlink() })

/** Drops both form state and the temporary input reference on every closing path. */
function closeConfirmation() {
  sequence += 1
  selected.value = null
  pending.value = false
  resetForm({ values: { currentPassword: '' } })
  if (requestInput) { if (requestInput.currentPassword !== undefined) requestInput.currentPassword = ''; requestInput = undefined }
}
function closeUnlink() {
  sequence += 1; unlinkSelected.value = null; pending.value = false; resetForm({ values: { currentPassword: '' } })
  if (requestInput) { requestInput.currentPassword = ''; requestInput = undefined }
}
function beginUnlink(key: string) {
  if (locked.value || !directory.value?.canUnlink || !directory.value.providers.some(row => row.key === key && row.linked)) return
  closeUnlink(); unlinkSelected.value = key
}

/** Opens confirmation only from a fresh, available, unlinked provider row. */
function begin(key: string) {
  if (locked.value || !directory.value!.providers.some(provider => provider.key === key && provider.available && !provider.linked)) return
  closeConfirmation()
  selected.value = key
}

/** Revokes only the request's current identity and avoids routing a later login away. */
async function expireSession() {
  emit('sessionRevoked')
  revoked.value = true
  closeConfirmation()
  closeUnlink()
  const cancelled = revokeAccountIdentity(client, true)
  const guest = identity.scope.value
  client.removeQueries({ predicate: entry => entry.queryKey[0] !== 'auth' || entry.queryKey[1] !== 'me' })
  await cancelled
  if (!mounted.value || !identity.isCurrent(guest) || guest.userId) return
  await router.replace('/login?redirect=/profile')
}

/** Sends one direct request and permits navigation only while its exact owner remains active. */
async function submit() {
  if (locked.value || !selected.value || unknown.value) return
  if (directory.value?.requiresPassword && !passwordSchema.safeParse(values.currentPassword).success) { setErrors({ currentPassword: t('oidcIdentityLink.invalidPassword') }); return }
  const owner = identity.scope.value
  const provider = selected.value
  if (!directory.value!.providers.some(row => row.key === provider && row.available && !row.linked)) return
  const request = ++sequence
  requestInput = directory.value?.requiresPassword ? { currentPassword: values.currentPassword } : {}
  const input = requestInput
  pending.value = true
  try {
    const result = await startOIDCIdentityLink(owner.userId, provider, input, owner.epoch)
    try {
      if (request !== sequence || !identity.isCurrent(owner) || !eligible.value || query.isError.value) {
        releaseCredentialOperation(result.operationClaim)
        return
      }
      navigationClaim = { claim: result.operationClaim, owner }
      closeConfirmation()
      try { navigateOIDCIdentityLink(result.authorizationUrl) }
      catch {
        if (releaseCredentialOperation(result.operationClaim)) navigationClaim = undefined
        toast.error(t('oidcIdentityLink.failed'))
        void query.refetch()
      }
    } finally { result.authorizationUrl = '' }
  } catch (error) {
    if (!identity.isCurrent(owner) || !eligible.value) return
    if (error instanceof ApiClientError && error.code === 401) { await expireSession(); return }
    if (hasOIDCIdentityUnknown(owner.userId)) { toast.error(t('oidcIdentityLink.failed')); closeConfirmation(); return }
    if (request !== sequence) return
    // The uncertain transport/decode path returns above with the owner unknown barrier.
    // Reaching this feedback mapping therefore means a trusted business API error.
    const code = (error as ApiClientError).code
    const messages: Record<number, string> = { 100001: 'invalid', 110101: 'wrongPassword', 110103: 'rateLimited', 110105: 'passwordRequired', 120001: 'notAllowed', 340101: 'unavailable', 340106: 'conflict', 340107: 'notAllowed', 340108: 'reauthenticationRequired', 340104: 'unavailable' }
    toast.error(t(`oidcIdentityLink.${messages[code] ?? 'failed'}`))
    closeConfirmation()
    void query.refetch()
  } finally {
    if (input.currentPassword !== undefined) input.currentPassword = ''
  }
}
async function submitUnlink() {
  if (locked.value || unknown.value || !unlinkSelected.value || !directory.value?.canUnlink) return
  if (!passwordSchema.safeParse(values.currentPassword).success) { setErrors({ currentPassword: t('oidcIdentityLink.invalidPassword') }); return }
  const owner = identity.scope.value
  const provider = unlinkSelected.value
  if (!directory.value.providers.some(row => row.key === provider && row.linked)) return
  const input: OIDCIdentityUnlinkInput = { currentPassword: values.currentPassword }
  requestInput = input; pending.value = true
  try {
    await unlinkOIDCIdentity(owner.userId, provider, input, owner.epoch)
    if (!identity.isCurrent(owner) || !eligible.value) return
    await expireSession()
  } catch (error) {
    if (error instanceof ApiClientError && error.code === 401) {
      if (identity.isCurrent(owner) && eligible.value) await expireSession()
    } else if (!hasOIDCIdentityUnknown(owner.userId)) {
      if (identity.isCurrent(owner) && eligible.value) { toast.error(t(`oidcIdentityLink.${error instanceof ApiClientError && error.code === 110101 ? 'wrongPassword' : error instanceof ApiClientError && error.code === 110103 ? 'rateLimited' : 'failed'}`)); closeUnlink(); void query.refetch() }
    } else {
      if (identity.isCurrent(owner) && eligible.value) {
        clearOIDCIdentityRecoveryStatus(owner.userId)
        closeUnlink()
      }
    }
  } finally { input.currentPassword = ''; pending.value = false }
}
async function recover() {
  if (!eligible.value || !isUnlinkUnknown.value || recovering.value) return
  const owner = identity.scope.value
  const claim = getCredentialOperationClaim(owner.userId)!
  recovering.value = true; setOIDCIdentityRecoveryStatus(owner.userId, claim, false, false)
  try {
    let id = operationId.value
    if (!id) {
      const prepared = await prepareOIDCIdentityUnlinkRecovery(owner.userId, claim)
      if (!identity.isCurrent(owner) || !eligible.value) return
      id = prepared.operationId
      return
    }
    await executeOIDCIdentityUnlinkRecovery(owner.userId, id, claim)
    if (!clearOIDCIdentityUnknown(owner.userId, claim)) return
    if (!identity.isCurrent(owner) || !eligible.value) return
    await expireSession()
  } catch (error) {
    if (identity.isCurrent(owner) && eligible.value) {
      if (error instanceof ApiClientError && error.code === 401) { await expireSession(); return }
      setOIDCIdentityRecoveryStatus(owner.userId, claim, true, error instanceof ApiClientError && error.code === 340106)
    }
  } finally { recovering.value = false }
}
function restartRecovery() {
  if (!eligible.value || !isUnlinkUnknown.value || recovering.value || !canRestartRecovery.value) return
  restartOIDCIdentityRecovery(props.userId)
}
</script>

<style scoped>
.oidc-identity-link { display: grid; min-width: 0; align-content: start; gap: 14px; padding: 22px; border: 1px solid var(--moeurl-outline); border-radius: var(--moeurl-radius-panel); background: var(--moeurl-surface-elevated); box-shadow: var(--moeurl-shadow); }
.oidc-identity-link h2 { margin: 0; font-size: 1.18rem; }
.oidc-identity-link p { margin: 0; color: rgb(var(--v-theme-on-surface-variant)); line-height: 1.7; overflow-wrap: anywhere; }
.oidc-identity-link__providers { display: grid; gap: 14px; padding: 0; margin: 0; list-style: none; }
.oidc-identity-link__providers li { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px; }
.oidc-identity-link__providers li > div { display: grid; gap: 4px; min-width: 0; overflow-wrap: anywhere; }
.oidc-identity-link__providers span { color: rgb(var(--v-theme-on-surface-variant)); }
.oidc-identity-link__form { display: grid; gap: 18px; }
.oidc-identity-link__dialog-title { white-space: normal; overflow-wrap: anywhere; }
.oidc-identity-link__actions { flex-wrap: wrap; }
@media (max-width: 620px) { .oidc-identity-link { padding: 18px; } }
</style>
