import { z } from 'zod'

export interface OIDCGroupMappingRule {
  externalValue: string
  groupKey: string
}

export interface OIDCGroupMappingConfig {
  enabled: boolean
  claimName: string
  mappings: OIDCGroupMappingRule[]
}

// eslint-disable-next-line no-control-regex
const controlCharacters = /[\u0000-\u001f\u007f-\u009f]/u
const groupKeyPattern = /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/
const codePointLength = (value: string) => [...value].length

export function isCustomGroupKey(value: string): boolean {
  return groupKeyPattern.test(value) && value !== '00000000-0000-0000-0000-000000000000'
}

const ruleSchema: z.ZodType<OIDCGroupMappingRule> = z.strictObject({
  externalValue: z.string().min(1).refine(value => codePointLength(value) <= 256 && value.trim().length > 0 && !controlCharacters.test(value)),
  groupKey: z.string().refine(isCustomGroupKey),
})

export const groupMappingSchema: z.ZodType<OIDCGroupMappingConfig> = z.strictObject({
  enabled: z.boolean(),
  claimName: z.string().refine(value => codePointLength(value) <= 128 && !controlCharacters.test(value)),
  mappings: z.array(ruleSchema).max(100).refine(rows => new Set(rows.map(row => row.externalValue)).size === rows.length),
}).superRefine((config, context) => {
  if (config.enabled && config.claimName.trim().length === 0) {
    context.addIssue({ code: 'custom', path: ['claimName'], message: 'Enabled mapping requires a claim name' })
  }
})

export function copyGroupMapping(value?: OIDCGroupMappingConfig): OIDCGroupMappingConfig {
  return value ? { enabled: value.enabled, claimName: value.claimName, mappings: value.mappings.map(row => ({ ...row })) } : { enabled: false, claimName: '', mappings: [] }
}
