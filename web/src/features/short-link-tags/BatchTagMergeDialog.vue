<template>
  <v-dialog :model-value="state.targets.value !== null" :aria-label="t('batchTagMerge.title')" :persistent="locked" max-width="680" scrollable @update:model-value="state.close" @after-enter="focusInput" @after-leave="restoreFocus">
    <v-card class="tag-merge-card" data-testid="batch-tag-merge-dialog">
      <v-card-title>{{ t('batchTagMerge.title') }}</v-card-title>
      <v-alert v-if="state.recovery.value" class="tag-merge-feedback" type="warning" variant="tonal">{{ t(state.unknown.value ? 'batchTagMerge.unknown' : 'batchTagMerge.stale') }}</v-alert>
      <v-alert v-if="state.error.value" class="tag-merge-feedback" type="error" variant="tonal">{{ t(`batchTagMerge.${state.error.value}`) }}</v-alert>
      <v-card-text class="tag-merge-body">
        <v-alert type="info" variant="tonal">{{ t('batchTagMerge.scope') }}</v-alert>
        <v-textarea ref="fromInput" :model-value="state.draft.value.fromTags" :label="t('batchTagMerge.from')" :readonly="locked" variant="outlined" :error-messages="invalid ? t('batchTagMerge.invalid') : ''" rows="3" auto-grow :hint="t('batchTagMerge.sourceHint')" persistent-hint @update:model-value="state.setFromTags" />
        <v-text-field :model-value="state.draft.value.toTag" :label="t('batchTagMerge.to')" :readonly="locked" variant="outlined" :error-messages="invalid ? t('batchTagMerge.invalid') : ''" counter="32" :counter-value="codePoints" @update:model-value="state.setToTag" />
        <div v-if="state.preview.value" role="status" data-testid="batch-tag-merge-preview">
          <p>{{ t('batchTagMerge.changed', { count: state.preview.value.changedCount }, state.preview.value.changedCount) }}</p>
          <p>{{ t('batchTagMerge.unchanged', { count: state.preview.value.unchangedCount }, state.preview.value.unchangedCount) }}</p>
          <p v-if="state.preview.value.changedCount === 0">{{ t('batchTagMerge.noop') }}</p>
          <ol>
            <li v-for="item in state.preview.value.items" :key="item.id">
              <p>{{ item.url }}</p>
              <p>{{ t('batchTagMerge.before') }} <span v-for="tag in item.tags" :key="tag" class="tag-merge-chip">{{ tag }}</span></p>
              <p>{{ t('batchTagMerge.after') }} <span v-for="tag in item.after" :key="tag" class="tag-merge-chip">{{ tag }}</span></p>
            </li>
          </ol>
        </div>
      </v-card-text>
      <v-card-actions class="tag-merge-actions">
        <v-btn variant="text" :disabled="locked" @click="state.close">{{ t('batchTagMerge.cancel') }}</v-btn>
        <v-btn v-if="state.recovery.value" ref="reloadButton" data-testid="batch-tag-merge-reload" variant="tonal" :loading="state.loading.value" :disabled="state.saving.value" @click="state.reload">{{ t('batchTagMerge.reload') }}</v-btn>
        <v-btn v-else-if="!state.approved.value && !state.saving.value" data-testid="batch-tag-merge-approve" variant="tonal" :disabled="locked || !state.preview.value?.changedCount" v-on="{ click: state.approve }">{{ t('batchTagMerge.approve') }}</v-btn>
        <v-btn v-else data-testid="batch-tag-merge-confirm" color="primary" variant="tonal" :class="{ 'tag-merge-saving': state.saving.value }" :disabled="!state.canConfirm.value" :loading="state.saving.value" :aria-busy="state.saving.value" :aria-label="t(state.saving.value ? 'batchTagMerge.saving' : 'batchTagMerge.confirm')" v-on="{ click: state.confirm }">
          {{ t('batchTagMerge.confirm') }}
          <template #loader><v-progress-circular indeterminate size="16" width="2" class="mr-2" aria-hidden="true" />{{ t('batchTagMerge.saving') }}</template>
        </v-btn>
      </v-card-actions>
    </v-card>
  </v-dialog>
</template>
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { VProgressCircular } from 'vuetify/components/VProgressCircular'
import type { useBatchTagMerge } from './useBatchTagMerge'
const props = defineProps<{ state: ReturnType<typeof useBatchTagMerge>; fallbackFocus?: globalThis.HTMLElement | null }>()
const { t } = useI18n()
const fromInput = ref<{ $el: globalThis.HTMLElement } | null>(null), reloadButton = ref<{ $el: globalThis.HTMLElement } | null>(null)
const locked = computed(() => props.state.saving.value || props.state.loading.value || !!props.state.recovery.value)
const invalid = computed(() => !!props.state.draft.value.fromTags && !!props.state.draft.value.toTag && !props.state.preview.value)
let opener: globalThis.HTMLElement | null = null
watch(() => props.state.targets.value, value => { if (value) opener = document.activeElement instanceof globalThis.HTMLElement ? document.activeElement : null }, { flush: 'sync', immediate: true })
/** Counts scalar values without truncating emoji at a UTF-16 boundary. */
function codePoints(value: string) { return Array.from(value).length }
/** Enter in a field never approves or writes; focus remains inside the current opening. */
function focusInput() {
  if (!props.state.targets.value || !props.state.canRestoreFocus() || props.state.saving.value) return
  if (props.state.recovery.value) reloadButton.value?.$el.focus()
  else fromInput.value?.$el.querySelector('textarea')?.focus()
}
/** Never moves focus on behalf of an obsolete login or a previous closing transition. */
function restoreFocus() {
  if (props.state.targets.value !== null || !props.state.canRestoreFocus()) return
  if (opener?.isConnected) opener.focus()
  if (document.activeElement !== opener && props.state.canRestoreFocus() && props.fallbackFocus?.isConnected) props.fallbackFocus.focus()
  opener = null
}
</script>
<style scoped>
.tag-merge-card, .tag-merge-body { min-width: 0; }
.tag-merge-card :deep(.v-card-title) { white-space: normal; overflow-wrap: anywhere; }
.tag-merge-feedback { flex: 0 0 auto; margin: 0 24px 14px; }
.tag-merge-body { display: grid; grid-auto-rows: max-content; gap: 14px; overflow-y: auto; overflow-wrap: anywhere; }
.tag-merge-body p { margin: 8px 0; }
.tag-merge-body ol { padding-inline-start: 24px; }
.tag-merge-chip { display: inline-block; max-width: 100%; padding: 2px 6px; margin: 2px; border: 1px solid currentColor; border-radius: 4px; vertical-align: top; }
.tag-merge-actions { display: flex; flex-wrap: wrap; gap: 8px; padding: 16px; }
/* The saving status stays readable while the native disabled state still blocks interaction. */
.tag-merge-saving, .tag-merge-saving:hover { opacity: 1; }
@media (max-width: 480px) { .tag-merge-actions > * { flex: 1 1 100%; margin: 0; white-space: normal; height: auto; min-height: 40px; } }
</style>
