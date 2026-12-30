import { z } from 'zod'
import { ApiClientError, apiPost } from '@/shared/api/client'
import { renameTagSchema } from './batch-tag-rename'
import { noteIdSchema, noteVersionSchema } from './note'

export const mergeTagSchema = renameTagSchema
const itemSchema = z.strictObject({ id: noteIdSchema, expectedUpdatedAt: noteVersionSchema })
const inputSchema = z.strictObject({
  items: z.array(itemSchema).min(1).max(100).refine(items => new Set(items.map(item => item.id)).size === items.length),
  fromTags: z.array(mergeTagSchema).min(2).max(10).refine(tags => new Set(tags).size === tags.length),
  toTag: mergeTagSchema,
})
const countSchema = z.int().min(0).max(100)
const resultSchema = z.strictObject({ changedCount: countSchema, unchangedCount: countSchema })
export type BatchTagMergeInput = z.infer<typeof inputSchema>
export type BatchTagMergeResult = z.infer<typeof resultSchema>

/** Sends one identity-pinned merge and discards sensitive failure details. */
async function merge(path: string, input: BatchTagMergeInput, userId: string): Promise<BatchTagMergeResult> {
  const parsed = inputSchema.safeParse(input)
  if (!parsed.success || !noteIdSchema.safeParse(userId).success) throw new ApiClientError(100001, 'Invalid tag merge request')
  let data: unknown
  try {
    data = (await apiPost<unknown>(path, parsed.data, undefined, { 'X-MoeURL-Expected-User-ID': userId })).data
  } catch (cause) {
    if (cause instanceof ApiClientError) {
      const status = cause.meta.status
      throw new ApiClientError(cause.code, 'Tag merge failed', typeof status === 'number' ? { status } : {})
    }
    throw new ApiClientError(900000, 'Tag merge result unavailable')
  }
  const result = resultSchema.safeParse(data)
  if (!result.success || result.data.changedCount + result.data.unchangedCount !== parsed.data.items.length) {
    throw new ApiClientError(100001, 'Invalid tag merge response', { invalidBatchTagMergeResponse: true })
  }
  return result.data
}
/** Uses current personal ownership authorization. */
export const mergeOwnTags = (input: BatchTagMergeInput, userId: string) => merge('/short-link/batch-tag-merge', input, userId)
/** Uses the independent administrative authorization boundary. */
export const mergeAdminTags = (input: BatchTagMergeInput, userId: string) => merge('/admin/short-link/batch-tag-merge', input, userId)
