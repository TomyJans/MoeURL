import { csvMappingConfigSchema, type CsvMappingConfig } from '@/entities/user/csv-mapping-preference'
import type { CsvHeaderSelection } from './csv-header-aliases'

/** Copies only the eight fixed positions, validating the complete narrow preference schema. */
export function mappingToPreference(columnCount: number, mapping: CsvHeaderSelection): CsvMappingConfig | null {
  const result = csvMappingConfigSchema.safeParse({ schemaVersion: 1, columnCount, columns: {
    target: mapping.target, title: mapping.title, tags: mapping.tags, customSlug: mapping.customSlug,
    redirectMode: mapping.redirectMode, expiresAt: mapping.expiration, maxVisits: mapping.visitLimit,
    intermediateDelaySeconds: mapping.countdown,
  } })
  return result.success ? result.data : null
}

/** Restores every control, preserving null as an explicit no-import choice. */
export function preferenceToMapping(config: CsvMappingConfig): CsvHeaderSelection {
  const columns = config.columns
  return { target: columns.target, title: columns.title, tags: columns.tags, customSlug: columns.customSlug,
    redirectMode: columns.redirectMode, expiration: columns.expiresAt, visitLimit: columns.maxVisits,
    countdown: columns.intermediateDelaySeconds }
}
