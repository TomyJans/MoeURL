<template>
  <section class="mapping-editor" data-testid="oidc-group-mapping" :aria-label="t('oidc.groupMapping.title')">
    <p class="mapping-editor__description">{{ t('oidc.groupMapping.description') }}</p>
    <v-text-field data-testid="oidc-group-mapping-claim" :model-value="modelValue.claimName" :label="t('oidc.groupMapping.claim')" :disabled="disabled" :error-messages="claimInvalid ? t('oidc.groupMapping.invalid') : undefined" variant="outlined" @update:model-value="updateClaim" />
    <v-progress-linear v-if="groupsQuery.isPending.value" indeterminate />
    <v-alert v-else-if="groupsQuery.isError.value" type="error" variant="tonal">
      {{ t('oidc.groupMapping.loadFailed') }}
      <template #append><v-btn type="button" variant="text" @click="groupsQuery.refetch()">{{ t('oidc.groupMapping.retry') }}</v-btn></template>
    </v-alert>
    <p v-else-if="groupItems.length === 0" class="mapping-editor__empty">{{ t('oidc.groupMapping.empty') }}</p>
    <div v-for="(row, index) in modelValue.mappings" :key="index" class="mapping-editor__row" data-testid="oidc-group-mapping-row">
      <v-text-field data-testid="oidc-group-mapping-external" :model-value="row.externalValue" :label="t('oidc.groupMapping.externalValue', { index: index + 1 })" :disabled="disabled" :error-messages="rowInvalid(index) ? t('oidc.groupMapping.invalid') : undefined" variant="outlined" @update:model-value="updateRow(index, 'externalValue', $event)" />
      <v-select data-testid="oidc-group-mapping-target" :model-value="row.groupKey" :items="groupItems" :label="t('oidc.groupMapping.target', { index: index + 1 })" :disabled="disabled || groupsQuery.isPending.value || groupsQuery.isError.value" :error-messages="rowInvalid(index) ? t('oidc.groupMapping.invalid') : undefined" variant="outlined" @update:model-value="updateRow(index, 'groupKey', $event)" />
      <v-btn data-testid="oidc-group-mapping-remove" type="button" variant="text" :disabled="disabled" :aria-label="t('oidc.groupMapping.remove', { index: index + 1 })" @click="removeRow(index)">{{ t('oidc.groupMapping.remove', { index: index + 1 }) }}</v-btn>
    </div>
    <v-btn data-testid="oidc-group-mapping-add" type="button" variant="outlined" :disabled="disabled || modelValue.mappings.length >= 100" @click="addRow">{{ t('oidc.groupMapping.add') }}</v-btn>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useQuery } from '@tanstack/vue-query'

import { copyGroupMapping, groupMappingSchema, type OIDCGroupMappingConfig } from '@/entities/oidc/group-mapping'
import { listUserGroups } from '@/entities/user-group/api'

const props = defineProps<{ modelValue: OIDCGroupMappingConfig; disabled?: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [value: OIDCGroupMappingConfig] }>()
const { t } = useI18n()
const groupsQuery = useQuery({ queryKey: ['admin-user-groups'], queryFn: listUserGroups, retry: false })
const groupItems = computed(() => (groupsQuery.data.value?.groups ?? []).filter(group => !group.builtin).map(group => ({ title: group.name, value: group.key })))
const claimInvalid = computed(() => {
  const parsed = groupMappingSchema.safeParse(props.modelValue)
  return !parsed.success && parsed.error.issues.some(issue => issue.path[0] === 'claimName')
})

function rowInvalid(index: number) {
  const parsed = groupMappingSchema.safeParse(props.modelValue)
  return !parsed.success && parsed.error.issues.some(issue => issue.path[0] === 'mappings' && issue.path[1] === index)
}

function updateClaim(value: string) { emit('update:modelValue', { ...copyGroupMapping(props.modelValue), claimName: value }) }
function updateRow(index: number, field: 'externalValue' | 'groupKey', value: string) {
  const next = copyGroupMapping(props.modelValue)
  next.mappings[index]![field] = value
  emit('update:modelValue', next)
}
function addRow() {
  if (props.disabled || props.modelValue.mappings.length >= 100) return
  emit('update:modelValue', { ...copyGroupMapping(props.modelValue), mappings: [...props.modelValue.mappings.map(row => ({ ...row })), { externalValue: '', groupKey: '' }] })
}
function removeRow(index: number) {
  if (props.disabled) return
  const next = copyGroupMapping(props.modelValue)
  next.mappings.splice(index, 1)
  emit('update:modelValue', next)
}
</script>

<style scoped>
.mapping-editor { display: grid; gap: 8px; min-width: 0; }
.mapping-editor__description, .mapping-editor__empty { margin: 0; color: rgb(var(--v-theme-on-surface-variant)); }
.mapping-editor__row { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr) auto; gap: 12px; align-items: start; }
@media (max-width: 760px) { .mapping-editor__row { grid-template-columns: 1fr; gap: 0; } }
</style>
