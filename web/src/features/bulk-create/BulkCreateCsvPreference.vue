<template>
  <section class="csv-preset" :aria-label="t('csvMappingPreference.title')" data-testid="csv-preset">
    <h3>{{ t('csvMappingPreference.title') }}</h3>
    <p>{{ t('csvMappingPreference.description') }}</p>
    <div class="csv-preset__actions">
      <template v-if="state.mappingHeaders.value">
        <v-btn data-testid="csv-preset-save" variant="tonal" :disabled="busy || writeBlocked" @click="prepare('save')">{{ t('csvMappingPreference.save') }}</v-btn>
        <v-btn data-testid="csv-preset-load" variant="tonal" :disabled="busy || recovering" @click="prepare('load')">{{ t('csvMappingPreference.load') }}</v-btn>
      </template>
      <v-btn data-testid="csv-preset-clear" variant="text" :disabled="busy || writeBlocked" @click="prepare('clear')">{{ t('csvMappingPreference.clear') }}</v-btn>
      <v-btn v-if="presetUnknown" data-testid="csv-preset-recover" variant="tonal" :disabled="busy || recovering || !state.allowed.value" @click="recover">{{ t('csvMappingPreference.recover') }}</v-btn>
    </div>
    <p v-if="busy || recovering" role="status">{{ t(recovering ? 'csvMappingPreference.recovering' : 'csvMappingPreference.loading') }}</p>
    <v-alert v-if="operation" type="warning" variant="tonal" data-testid="csv-preset-blocked">
      {{ t(operation.kind === 'create' ? 'csvMappingPreference.createBlocked' : state.mappingOperationStatus.value === 'inFlight' ? 'csvMappingPreference.pending' : 'csvMappingPreference.unknown') }}
    </v-alert>
    <div v-if="confirmation" ref="confirmationFeedback" tabindex="-1" role="group" :aria-label="t('csvMappingPreference.confirmTitle')" data-testid="csv-preset-confirmation">
      <h4>{{ t('csvMappingPreference.confirmTitle') }}</h4>
      <p>{{ t('csvMappingPreference.version', { version: confirmation.version ?? t('csvMappingPreference.neverSaved') }) }}</p>
      <p>{{ t('csvMappingPreference.' + (confirmation.kind === 'save' ? (confirmation.existing ? 'overwriteWarning' : 'saveWarning') : confirmation.kind === 'load' ? 'loadWarning' : 'clearWarning')) }}</p>
      <dl v-if="confirmation.config" class="csv-preset__columns">
        <template v-for="field in fields" :key="field.key">
          <dt>{{ t('bulkCreate.' + field.label) }}</dt>
          <dd>{{ describeColumn(confirmation.config.columns[field.key]) }}</dd>
        </template>
      </dl>
      <div class="csv-preset__actions">
        <v-btn data-testid="csv-preset-cancel" variant="text" @click="cancel">{{ t('csvMappingPreference.cancel') }}</v-btn>
        <v-btn data-testid="csv-preset-confirm" variant="tonal" :disabled="busy || (confirmation.kind !== 'load' && writeBlocked) || recovering" @click="confirm">{{ t('csvMappingPreference.confirm') }}</v-btn>
      </div>
    </div>
    <div v-if="notice" ref="feedback" tabindex="-1" data-testid="csv-preset-feedback">
      <v-alert :type="notice === 'saved' || notice === 'cleared' || notice === 'loaded' || notice === 'recovered' ? 'success' : 'warning'" variant="tonal">{{ t('csvMappingPreference.' + notice) }}</v-alert>
    </div>
  </section>
</template>
<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { toast } from 'vue-sonner'
import type { CsvMappingConfig } from '@/entities/user/csv-mapping-preference'
import type { useBulkCreate } from './useBulkCreate'

const props = defineProps<{ state: ReturnType<typeof useBulkCreate> }>()
const { t } = useI18n()
const preference = props.state.mappingPreference
const fields = [
  { key: 'target', label: 'csvMappingUrl' }, { key: 'title', label: 'csvMappingTitleColumn' },
  { key: 'tags', label: 'csvMappingTagsColumn' }, { key: 'customSlug', label: 'csvMappingCustomSlugColumn' },
  { key: 'redirectMode', label: 'csvMappingRedirectModeColumn' }, { key: 'expiresAt', label: 'csvMappingExpirationColumn' },
  { key: 'maxVisits', label: 'csvMappingVisitLimitColumn' }, { key: 'intermediateDelaySeconds', label: 'csvMappingCountdownColumn' },
] as const
type Kind = 'save' | 'load' | 'clear'
const confirmation = shallowRef<{ kind: Kind; config: CsvMappingConfig | null; version: string | null; existing: boolean; revision: number; key: readonly unknown[] } | null>(null)
const notice = ref(''), busy = ref(false)
const feedbackAttempt = ref(0)
const confirmationFeedback = ref<globalThis.HTMLDivElement | null>(null), feedback = ref<globalThis.HTMLDivElement | null>(null)
let alive = true, trigger: globalThis.HTMLElement | null = null
const operation = preference.operation
const recovering = computed(() => props.state.mappingRecoveryStatus.value === 'inFlight')
const presetUnknown = computed(() => operation.value?.kind === 'preset' && props.state.mappingOperationStatus.value === 'unknown')
const writeBlocked = computed(() => !props.state.allowed.value || !!operation.value || recovering.value)
function context() { return { revision: props.state.getMappingRevision(), key: preference.queryKey.value } }
function current(value: { revision: number; key: readonly unknown[] }) { return alive && props.state.opened.value && props.state.getMappingRevision() === value.revision && preference.queryKey.value === value.key }
/** Clears only UI approvals on every local intent; account write safety remains shared. */
function retire() { confirmation.value = null; notice.value = ''; busy.value = false }
watch([props.state.mappingRevision, props.state.opened], retire, { flush: 'sync' })
watch([confirmation, notice, feedbackAttempt], () => {
  if (!alive || !props.state.opened.value) return
  if (confirmation.value) confirmationFeedback.value?.focus()
  else if (notice.value) feedback.value?.focus()
}, { flush: 'post' })
/** Shows only cleaned, bounded local headers and column numbers, without cell previews. */
function describeColumn(index: number | null) {
  if (index === null) return t('csvMappingPreference.notImported')
  const points = Array.from(props.state.mappingHeaders.value![index]!.replace(/\p{C}/gu, '\uFFFD'))
  const name = points.slice(0, 60).join('') + (points.length > 60 ? '…' : '')
  return t('bulkCreate.csvMappingColumn', { column: index + 1, name: name || t('bulkCreate.csvMappingUnnamed') })
}
/** Reads a version for explicit review without changing controls or creating a batch. */
async function prepare(kind: Kind) {
  if (busy.value || recovering.value || (kind !== 'load' && writeBlocked.value)) return
  feedbackAttempt.value++
  const config = kind === 'save' ? props.state.currentMappingConfig() : null
  confirmation.value = null; notice.value = ''
  if (kind === 'save' && !config) { notice.value = 'invalidMapping'; return }
  if (config && !preference.canUseConfig(config)) { notice.value = 'forbidden'; return }
  trigger = document.activeElement as globalThis.HTMLElement
  const captured = context()
  busy.value = true
  const loaded = kind === 'load' ? await preference.load(props.state.mappingHeaders.value!.length) : await preference.read()
  if (!current(captured)) return
  busy.value = false
  if (kind === 'load') {
    if (!loaded) {
      notice.value = preference.error.value ?? (!preference.query.data.value?.config ? 'empty' : preference.query.data.value.config.columnCount !== props.state.mappingHeaders.value!.length ? 'columnMismatch' : 'forbidden')
      return
    }
    confirmation.value = { ...captured, kind, config: loaded as CsvMappingConfig, version: preference.query.data.value!.updatedAt, existing: true }
  } else {
    if (!loaded) { notice.value = preference.error.value ?? 'read'; return }
    const snapshot = loaded as { config: CsvMappingConfig | null; updatedAt: string | null }
    if (kind === 'clear' && !snapshot.config) { notice.value = 'empty'; return }
    confirmation.value = { ...captured, kind, config, version: snapshot.updatedAt, existing: snapshot.config !== null }
  }
}
function cancel() {
  props.state.mappingIntent()
  if (trigger?.isConnected) trigger.focus()
}
/** Consumes the exact reviewed version and checks live context before every side effect. */
async function confirm() {
  const approved = confirmation.value
  if (!approved || !current(approved) || busy.value || recovering.value || (approved.kind !== 'load' && writeBlocked.value)) return
  confirmation.value = null
  if (approved.kind === 'load') {
    const config = preference.confirmLoad()
    if (config && current(approved) && props.state.replaceMapping(config, approved.revision)) notice.value = 'loaded'
    return
  }
  busy.value = true
  const result = await (approved.kind === 'save' ? preference.save(approved.config, approved.version) : preference.clear(approved.version))
  if (!current(approved)) return
  busy.value = false
  notice.value = result ? approved.kind === 'save' ? 'saved' : 'cleared' : preference.error.value ?? 'blocked'
  if (result) toast.success(t('csvMappingPreference.' + notice.value))
}
/** Recovery is always an explicit barrier and never applies or resends a mapping. */
async function recover() {
  if (busy.value || recovering.value || !presetUnknown.value || !props.state.allowed.value) return
  confirmation.value = null; notice.value = ''
  const captured = context()
  busy.value = true
  const result = await preference.recover()
  if (!current(captured)) return
  busy.value = false
  notice.value = result ? 'recovered' : preference.error.value ?? 'unknown'
}
onBeforeUnmount(() => { alive = false; retire() })
</script>
<style scoped>
.csv-preset { display: grid; gap: 12px; min-width: 0; overflow-wrap: anywhere; }
.csv-preset__actions { display: flex; flex-wrap: wrap; gap: 8px; }
.csv-preset__actions :deep(.v-btn) { max-width: 100%; height: auto; min-height: 44px; white-space: normal; }
.csv-preset__actions :deep(.v-btn__content) { white-space: normal; }
.csv-preset__columns { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 8px 12px; }
.csv-preset__columns dd { margin: 0; }
.csv-preset [data-testid="csv-preset-confirmation"] { display: grid; gap: 12px; }
@media (max-width: 420px) { .csv-preset__columns { grid-template-columns: minmax(0, 1fr); } }
</style>
