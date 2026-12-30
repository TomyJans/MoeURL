import { mergeTagSchema } from '@/entities/short-link/batch-tag-merge'

/** Parses LF and CRLF containers, then validates each raw label before normalization. */
export function parseMergeSources(text: string): string[] | null {
  const lines = text.split(/\r?\n/u)
  if (lines.length < 2 || lines.length > 10) return null
  const tags: string[] = []
  for (const line of lines) {
    const parsed = mergeTagSchema.safeParse(line)
    if (!parsed.success || tags.includes(parsed.data)) return null
    tags.push(parsed.data)
  }
  return tags
}

/** Preserves an existing destination in place or replaces the first actual source. */
export function mergeBatchTags(existing: readonly string[], from: readonly string[], to: string): string[] {
  let hasDestination = existing.includes(to)
  const result: string[] = []
  for (const tag of existing) {
    if (tag === to || !from.includes(tag)) result.push(tag)
    else if (!hasDestination) { result.push(to); hasDestination = true }
  }
  return result
}
