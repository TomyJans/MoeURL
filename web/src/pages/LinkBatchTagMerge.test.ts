import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/vue'
import { QueryClient, VueQueryPlugin } from '@tanstack/vue-query'
import { createI18n } from 'vue-i18n'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { componentStubs } from '@/test/component-stubs'
import { messages } from '@/app/i18n'
import MyLinksPage from './MyLinksPage.vue'
import AdminLinksPage from './AdminLinksPage.vue'
import { nextTick, watch, type Component, type SetupContext } from 'vue'
import type { useBatchTagMerge } from '@/features/short-link-tags/useBatchTagMerge'
import type { useShortLinkBatch } from '@/features/short-link-batch/useShortLinkBatch'
import { createDeferred } from '@/test/deferred'
import PersonalTagBrowser from '@/features/short-link-tags/PersonalTagBrowser.vue'
import AdminTagBrowser from '@/features/short-link-tags/AdminTagBrowser.vue'

vi.mock('vue-sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))
const actor = { id: '00000000-0000-0000-0000-000000000001', username: 'rename-owner', nickname: '', group: 'admin' }
const version = '2026-11-05T06:00:00.123456789Z'
const row = { id: '00000000-0000-0000-0000-000000000020', slug: 'rename', url: 'https://short.example/rename', targetUrl: 'https://example.com', title: '', tags: ['old', 'other'], updatedAt: version, createdAt: '2026-11-05T00:00:00Z', status: 'active', redirectMode: 'direct', intermediateDelaySeconds: 5, expiresAt: null, expired: false, passwordEnabled: false, maxVisits: null, visitsUsed: 0, visitsRemaining: null, exhausted: false }
const clients: QueryClient[] = []

/** Keeps pages, authority, selection and confirmation real; only the HTTP boundary is controlled. */
function mount(context: 'own' | 'admin', stubs: Record<string, Component> = {}) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  clients.push(client)
  const suffix = context === 'own' ? 'own' : 'all'
  const user = { ...actor, permissions: ['admin:access', `short_link:read_${suffix}`, `short_link:update_${suffix}`, `short_link:delete_${suffix}`, 'short_link:set_metadata'] }
  client.setQueryData(['auth', 'me'], { user })
  const fetcher = vi.fn<typeof fetch>(async input => new Response(JSON.stringify({ code: 0, message: 'OK', data: String(input).endsWith('/auth/me') ? { user } : String(input).endsWith('/batch-tag-merge') ? { changedCount: 1, unchangedCount: 0 } : { items: [context === 'admin' ? { ...row, owner: { id: actor.id, username: actor.username, nickname: actor.nickname } } : row] }, meta: { total: 1 } })))
  vi.stubGlobal('fetch', fetcher)
  const view = render(context === 'own' ? MyLinksPage : AdminLinksPage, { global: {
    plugins: [[VueQueryPlugin, { queryClient: client }], createI18n({ legacy: false, locale: 'en', messages })],
    stubs: { ...componentStubs, BulkCreateDialog: true, ShortLinkListExportButton: true, PersonalTagBrowser: true, AdminTagBrowser: true, ...stubs },
  } })
  return { ...view, client, fetcher }
}
/** Delivers queued events before disabled child props can rerender. */
async function queuedPage(context: 'own' | 'admin', stubs: Record<string, Component> = {}) {
  let rowEvent!: (event: string, payload: unknown) => void, toolbarEvent!: (event: string) => void
  let pageEvent!: (event: string, payload?: unknown) => void, exportEvent!: (pending: boolean) => void, createEvent!: (open: boolean) => void
  let canExport!: () => boolean, canCreate!: () => boolean, batch!: ReturnType<typeof useShortLinkBatch>
  const view = mount(context, {
    ConsoleLinkList: { emits: ['note', 'configure', 'qr', 'remove', 'toggle-status', 'transfer', 'copy'], setup(_props: Record<string, unknown>, ctx: SetupContext) {
      rowEvent = (event, payload) => ctx.emit(event, payload); return {}
    }, template: '<div data-testid="queued-rows" />' },
    ShortLinkBatchToolbar: { props: ['state'], emits: ['replace-notes', 'clear-notes', 'append-notes', 'rename-tag', 'tags', 'transfer', 'merge-tags'], setup(props: Record<string, unknown>, ctx: SetupContext) {
      batch = props.state as ReturnType<typeof useShortLinkBatch>; toolbarEvent = event => ctx.emit(event); return {}
    }, template: '<div />' },
    ShortLinkPagination: { emits: ['change', 'size', 'retry'], setup(_props: Record<string, unknown>, ctx: SetupContext) { pageEvent = (event, payload) => ctx.emit(event, payload); return {} }, template: '<div />' },
    ShortLinkListExportButton: { props: ['canStart'], emits: ['pending'], setup(props: Record<string, unknown>, ctx: SetupContext) { exportEvent = pending => ctx.emit('pending', pending); canExport = () => (props.canStart as () => boolean)(); return {} }, template: '<div />' },
    BulkCreateDialog: { props: ['canOpen'], emits: ['open'], setup(props: Record<string, unknown>, ctx: SetupContext) { createEvent = open => ctx.emit('open', open); canCreate = () => (props.canOpen as () => boolean)(); return {} }, template: '<div />' },
    ...stubs,
  })
  await screen.findByTestId('queued-rows'); await waitFor(() => expect(view.client.isFetching()).toBe(0)); batch.toggle(row.id, true)
  return { ...view, rowEvent, toolbarEvent, pageEvent, exportEvent, createEvent, canExport, canCreate, batch }
}
async function approve() {
  await fireEvent.update(screen.getByRole('textbox', { name: 'Source tags, one per line' }), 'old\nlegacy')
  await fireEvent.update(screen.getByRole('textbox', { name: 'Target tag' }), 'new')
  await fireEvent.click(screen.getByTestId('batch-tag-merge-approve'))
}
afterEach(() => { cleanup(); clients.splice(0).forEach(client => client.clear()); vi.unstubAllGlobals() })

describe('batch tag merge page entry', () => {
  for (const context of ['own', 'admin'] as const) {
    it(`sends every one of 100 manually selected cross-page targets with its own complete version (${context})`, async () => {
      let state!: ReturnType<typeof useBatchTagMerge>
      const view = await queuedPage(context, { BatchTagMergeDialog: { props: ['state'], setup(props: Record<string, unknown>) { state = props.state as ReturnType<typeof useBatchTagMerge>; return {} }, template: '<div />' } })
      const rows = Array.from({ length: 100 }, (_, i) => ({ ...row, id: `00000000-0000-0000-0000-${String(i + 100).padStart(12, '0')}`, slug: `manual-${i}`, url: `https://short.example/manual-${i}`, tags: ['Work', 'other', '工作'], updatedAt: `2026-12-30T00:00:00.${String(i + 1).padStart(9, '0')}Z`, ...(context === 'admin' ? { owner: { id: actor.id, username: actor.username, nickname: actor.nickname } } : {}) }))
      view.fetcher.mockImplementation(async (input, init) => {
        const url = new URL(String(input), 'http://localhost'), page = Number(url.searchParams.get('page') ?? 1)
        return new Response(JSON.stringify({ code: 0, message: 'OK', data: init?.method === 'POST' ? { changedCount: 100, unchangedCount: 0 } : url.pathname.endsWith('/auth/me') ? view.client.getQueryData(['auth', 'me']) : { items: rows.slice((page - 1) * 20, page * 20) }, meta: { total: 100 } }))
      })
      await view.client.refetchQueries({ queryKey: [context === 'own' ? 'short-link' : 'admin-short-link'] }); await nextTick()
      for (let page = 1; page <= 5; page++) {
        if (page > 1) {
          view.pageEvent('change', page); await nextTick()
          await waitFor(() => expect(view.fetcher.mock.calls.some(([input]) => new URL(String(input), 'http://localhost').searchParams.get('page') === String(page))).toBe(true))
          await waitFor(() => expect(view.client.isFetching()).toBe(0)); await nextTick()
        }
        view.batch.toggleAll(true)
        expect(view.batch.selected.value).toHaveLength(page * 20)
      }
      expect(view.batch.selected.value).toHaveLength(100)
      view.toolbarEvent('merge-tags'); expect(state.targets.value).toHaveLength(100)
      state.setFromTags('工作\nWork'); state.setToTag('工作'); state.approve(); await state.confirm()
      const posts = view.fetcher.mock.calls.filter(([, init]) => init?.method === 'POST')
      expect(posts).toHaveLength(1)
      expect(JSON.parse(posts[0]![1]!.body as string).items).toEqual(rows.map(item => ({ id: item.id, expectedUpdatedAt: item.updatedAt })))
    })
    it(`consumes all 100 minimum imported v2 snapshots over cached v1 and freezes them after opening (${context})`, async () => {
      let state!: ReturnType<typeof useBatchTagMerge>
      const view = await queuedPage(context, { BatchTagMergeDialog: { props: ['state'], setup(props: Record<string, unknown>) { state = props.state as ReturnType<typeof useBatchTagMerge>; return {} }, template: '<div />' } })
      const snapshots = Array.from({ length: 100 }, (_, i) => ({ id: i ? `00000000-0000-0000-0000-${String(i + 100).padStart(12, '0')}` : row.id, updatedAt: '2026-12-30T00:00:00.123456789Z', url: `https://short.example/selected-${i}`, title: '', tags: ['Work', 'other', '工作'] }))
      expect(view.batch.replaceSelection(snapshots)).toBe(true)
      await nextTick()
      view.toolbarEvent('merge-tags')
      expect(state.targets.value).toHaveLength(100)
      expect(state.targets.value?.[0]).toEqual({ id: row.id, expectedUpdatedAt: snapshots[0]!.updatedAt, url: snapshots[0]!.url, tags: ['Work', 'other', '工作'] })
      const key = view.client.getQueryCache().find({ queryKey: [context === 'own' ? 'short-link' : 'admin-short-link'], exact: false })!.queryKey
      const data = view.client.getQueryData<{ items: (typeof row)[]; meta: unknown }>(key)!
      view.client.setQueryData(key, { ...data, items: data.items.map(item => ({ ...item, updatedAt: '2026-12-30T01:00:00Z', tags: ['later'] })) })
      await nextTick()
      expect(state.targets.value?.[0]?.tags).toEqual(['Work', 'other', '工作'])
      snapshots[0]!.tags.splice(0); snapshots[0]!.url = 'https://changed.example/'
      expect(state.targets.value?.[0]?.url).toBe('https://short.example/selected-0')
      state.setFromTags('工作\nWork'); state.setToTag('工作'); state.approve()
      view.fetcher.mockResolvedValueOnce(new Response(JSON.stringify({ code: 0, message: 'OK', data: { changedCount: 100, unchangedCount: 0 }, meta: {} })))
      await state.confirm()
      const post = view.fetcher.mock.calls.find(([, init]) => init?.method === 'POST')!
      const payload = JSON.parse(post[1]!.body as string)
      expect(payload.items).toHaveLength(100)
      expect(payload.items[0].expectedUpdatedAt).toBe('2026-12-30T00:00:00.123456789Z')
      expect(payload.fromTags).toEqual(['工作', 'Work'])
      expect(payload.toTag).toBe('工作')
      expect(view.batch.selected.value).toEqual([])
    })
    it(`uses a real successful v3 read before opening and never auto-selects new rows (${context})`, async () => {
      let state!: ReturnType<typeof useBatchTagMerge>
      const view = await queuedPage(context, { BatchTagMergeDialog: { props: ['state'], setup(props: Record<string, unknown>) { state = props.state as ReturnType<typeof useBatchTagMerge>; return {} }, template: '<div />' } })
      view.batch.replaceSelection([{ id: row.id, updatedAt: '2026-12-30T00:00:00Z', url: row.url, title: '', tags: ['v2', 'old'] }])
      const key = view.client.getQueryCache().find({ queryKey: [context === 'own' ? 'short-link' : 'admin-short-link'], exact: false })!.queryKey
      const fresh = { ...row, updatedAt: '2026-12-30T03:00:00Z', tags: ['v3', 'old'], ...(context === 'admin' ? { owner: { id: actor.id, username: actor.username, nickname: actor.nickname } } : {}) }
      view.fetcher.mockResolvedValueOnce(new Response(JSON.stringify({ code: 0, message: 'OK', data: { items: [fresh, { ...fresh, id: '00000000-0000-0000-0000-000000009999' }] }, meta: { total: 2 } })))
      await view.client.refetchQueries({ queryKey: key, exact: true }); await nextTick()
      view.toolbarEvent('merge-tags')
      expect(state.targets.value).toHaveLength(1)
      expect(state.targets.value?.[0]?.expectedUpdatedAt).toBe('2026-12-30T03:00:00Z')
      expect(state.targets.value?.[0]?.tags).toEqual(['v3', 'old'])
    })
    it(`rejects a queued merge while a filter-wide selection request is pending (${context})`, async () => {
      let state!: ReturnType<typeof useBatchTagMerge>
      const view = await queuedPage(context, { BatchTagMergeDialog: { props: ['state'], setup(props: Record<string, unknown>) { state = props.state as ReturnType<typeof useBatchTagMerge>; return {} }, template: '<div />' } })
      const response = createDeferred<Response>(); view.fetcher.mockReturnValueOnce(response.promise)
      const selecting = view.batch.selectFiltered({ status: '', q: '', tag: '', noteStatus: '', noteQuery: '' })
      expect(view.batch.selectionPending.value).toBe(true)
      view.toolbarEvent('merge-tags'); expect(state.targets.value).toBeNull()
      response.resolve(new Response(JSON.stringify({ code: 0, message: 'OK', data: { items: [] }, meta: {} })))
      await selecting; expect(state.targets.value).toBeNull()
    })
  }
  it.each(['own', 'admin'] as const)('blocks a queued public row copy while the merge owns the page (%s)', async context => {
    const writeText = vi.fn(); vi.stubGlobal('navigator', { clipboard: { writeText } })
    const view = await queuedPage(context); view.toolbarEvent('merge-tags')
    view.rowEvent('copy', row.url)
    expect(writeText).not.toHaveBeenCalled()
  })
  it.each(['own', 'admin'] as const)('blocks all queued competing operations while rename owns the page (%s)', async context => {
    const view = await queuedPage(context); view.toolbarEvent('merge-tags'); await nextTick()
    expect(view.canExport()).toBe(false); if (context === 'own') expect(view.canCreate()).toBe(false)
    for (const label of ['Status', 'Keyword', 'Tag', 'Note status', 'Note keyword']) expect(screen.getByLabelText(label)).toHaveProperty('disabled', true)
    for (const event of ['configure', 'note', 'qr', 'toggle-status', 'transfer']) view.rowEvent(event, row)
    view.rowEvent('remove', row.id)
    for (const event of ['clear-notes', 'replace-notes', 'append-notes', 'rename-tag', 'tags', 'transfer', 'merge-tags']) view.toolbarEvent(event)
    view.batch.openDelete(); await view.batch.submit('disable'); view.batch.toggle(row.id, false)
    view.pageEvent('change', 2); view.pageEvent('size', 100); view.pageEvent('retry')
    for (const [label, value] of [['Status', 'disabled'], ['Keyword', 'changed'], ['Tag', 'changed'], ['Note status', 'absent'], ['Note keyword', 'changed']]) await fireEvent.update(screen.getByLabelText(label!), value!)
    await nextTick()
    expect(screen.getAllByRole('dialog')).toHaveLength(1); expect(view.batch.selected.value).toEqual([row.id])
    expect(view.fetcher.mock.calls.filter(([, init]) => init?.method === 'POST')).toHaveLength(0)
    expect(view.fetcher.mock.calls.filter(([url]) => String(url).includes('/list?'))).toHaveLength(1)
  })
  for (const context of ['own', 'admin'] as const) {
    it(`refreshes the already open tag directory after committed lost-response readback (${context})`, async () => {
      const view = await queuedPage(context, { PersonalTagBrowser, AdminTagBrowser })
      let committed = false
      view.fetcher.mockImplementation(async (input, init) => {
        const url = String(input)
        if (url.endsWith('/batch-tag-merge') && init?.method === 'POST') { committed = true; throw new Error('reply lost after commit') }
        const data = url.includes('/tags?')
          ? { items: [{ tag: committed ? 'new' : 'old', linkCount: 1 }], hasMore: false }
          : url.endsWith('/auth/me') ? view.client.getQueryData(['auth', 'me'])
            : { items: [{ ...row, tags: committed ? ['new', 'other'] : row.tags, ...(context === 'admin' ? { owner: { id: actor.id, username: actor.username, nickname: actor.nickname } } : {}) }] }
        return new Response(JSON.stringify({ code: 0, message: 'OK', data, meta: { total: 1 } }))
      })
      await fireEvent.click(screen.getByRole('button', { name: context === 'own' ? 'My tags' : 'All-site tags' }))
      await screen.findByRole('button', { name: 'old · 1' })
      view.toolbarEvent('merge-tags'); await nextTick(); await approve()
      await fireEvent.click(screen.getByTestId('batch-tag-merge-confirm'))
      await screen.findByText(/The save result is unknown/)
      await fireEvent.click(screen.getByTestId('batch-tag-merge-reload'))
      await waitFor(() => expect(view.client.isFetching()).toBe(0))
      for (const query of view.client.getQueryCache().findAll({ queryKey: [context === 'own' ? 'short-link' : 'admin-short-link'] })) {
        if (query.state.error) throw query.state.error
      }
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
      await screen.findByRole('button', { name: 'new · 1' })
      expect(screen.queryByRole('button', { name: 'old · 1' })).toBeNull()
      expect(view.batch.selected.value).toEqual([])
      expect(view.fetcher.mock.calls.filter(([, init]) => init?.method === 'POST')).toHaveLength(1)
    })
    it.each(['start', 'cancel', 'response'] as const)(`retires list recovery after identity changes during %s (${context})`, async phase => {
      let state!: ReturnType<typeof useBatchTagMerge>
      const view = await queuedPage(context, { BatchTagMergeDialog: { props: ['state'], setup(props: Record<string, unknown>) { state = props.state as ReturnType<typeof useBatchTagMerge>; return {} }, template: '<div />' } })
      view.toolbarEvent('merge-tags'); state.setFromTags('old\nlegacy'); state.setToTag('new'); state.approve()
      view.fetcher.mockRejectedValueOnce(new Error('lost')); await state.confirm(); expect(state.unknown.value).toBe(true)
      const revoke = () => view.client.setQueryData(['auth', 'me'], { user: { ...actor, permissions: [] } })
      let stop = () => {}
      if (phase === 'start') stop = watch(state.loading, value => { if (value) revoke() }, { flush: 'sync' })
      else if (phase === 'cancel') vi.spyOn(view.client, 'cancelQueries').mockImplementationOnce(async () => { revoke() })
      else stop = view.client.getQueryCache().subscribe(event => { if (event.type === 'updated' && event.action.type === 'success' && event.query.queryKey[0] === (context === 'own' ? 'short-link' : 'admin-short-link')) revoke() })
      await state.reload(); stop(); expect(state.targets.value).toBeNull(); expect(state.loading.value).toBe(false)
      expect(view.fetcher.mock.calls.filter(([, init]) => init?.method === 'POST')).toHaveLength(1)
    })
    it.each(['clear', 'replace', 'rename', 'append', 'settings', 'note', 'qr', 'tags', 'delete', 'batch', 'export', ...(context === 'own' ? ['create'] : ['transfer', 'batch-transfer'])])(`rejects queued rename during a competing ${context} operation: %s`, async operation => {
      const view = await queuedPage(context), pending = createDeferred<Response>(); let running: Promise<void> | undefined
      if (operation === 'rename') view.toolbarEvent('rename-tag')
      else if (operation === 'append') view.toolbarEvent('append-notes')
      else if (operation === 'clear') view.toolbarEvent('clear-notes')
      else if (operation === 'replace') view.toolbarEvent('replace-notes')
      else if (operation === 'settings') view.rowEvent('configure', row)
      else if (operation === 'note') view.rowEvent('note', row)
      else if (operation === 'qr') view.rowEvent('qr', row)
      else if (operation === 'tags') view.toolbarEvent('tags')
      else if (operation === 'delete') view.batch.openDelete()
      else if (operation === 'batch') { view.fetcher.mockReturnValueOnce(pending.promise); running = view.batch.submit('disable') }
      else if (operation === 'export') view.exportEvent(true)
      else if (operation === 'create') view.createEvent(true)
      else if (operation === 'transfer') view.rowEvent('transfer', row)
      else view.toolbarEvent('transfer')
      view.toolbarEvent('merge-tags'); await nextTick(); expect(screen.queryByTestId('batch-tag-merge-dialog')).toBeNull()
      pending.resolve(new Response(JSON.stringify({ code: 0, message: 'OK', data: { affectedCount: 1 }, meta: {} }))); await running
    })
    it(`preserves filters and size on success and clears only after an explicit write (${context})`, async () => {
      const view = await queuedPage(context); await fireEvent.update(screen.getByLabelText('Status'), 'active'); view.pageEvent('size', 50)
      await waitFor(() => expect(view.client.isFetching()).toBe(0)); await nextTick(); view.batch.toggle(row.id, true)
      view.toolbarEvent('merge-tags'); await nextTick(); await approve()
      await fireEvent.click(screen.getByTestId('batch-tag-merge-confirm'))
      await waitFor(() => expect(view.batch.selected.value).toEqual([])); await waitFor(() => expect(view.client.isFetching()).toBe(0))
      const posts = view.fetcher.mock.calls.filter(([, init]) => init?.method === 'POST'); expect(posts).toHaveLength(1)
      expect(JSON.parse(posts[0]![1]!.body as string)).toEqual({ items: [{ id: row.id, expectedUpdatedAt: version }], fromTags: ['old', 'legacy'], toTag: 'new' })
      expect(screen.queryByRole('dialog')).toBeNull(); expect(screen.getByLabelText('Status')).toHaveProperty('value', 'active')
      expect(String(view.fetcher.mock.calls.filter(([url]) => String(url).includes('/list?')).at(-1)![0])).toContain('pageSize=50')
    })
    it(`keeps uncertain writes locked through failed readback and closes only after a new successful idle list (${context})`, async () => {
      const view = await queuedPage(context); view.toolbarEvent('merge-tags'); await nextTick(); await approve()
      view.fetcher.mockRejectedValueOnce(new Error('lost reply')); await fireEvent.click(screen.getByTestId('batch-tag-merge-confirm'))
      await screen.findByText(/The save result is unknown/)
      view.fetcher.mockRejectedValueOnce(new Error('read failed')); await fireEvent.click(screen.getByTestId('batch-tag-merge-reload'))
      await screen.findByText(/Could not reload the list/); expect(view.batch.selected.value).toEqual([row.id])
      const pending = createDeferred<Response>(); view.fetcher.mockReturnValueOnce(pending.promise)
      await fireEvent.click(screen.getByTestId('batch-tag-merge-reload')); await waitFor(() => expect(view.client.isFetching()).toBe(1))
      expect(screen.getByRole('dialog')).toBeTruthy(); view.toolbarEvent('merge-tags'); expect(view.batch.selected.value).toEqual([row.id])
      pending.resolve(new Response(JSON.stringify({ code: 0, message: 'OK', data: { items: [] }, meta: { total: 0 } })))
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull()); expect(view.batch.selected.value).toEqual([])
      expect(view.fetcher.mock.calls.filter(([, init]) => init?.method === 'POST')).toHaveLength(1)
    })
    it(`rejects stale cache and bad versions, and erases preview immediately on permission loss (${context})`, async () => {
      const view = await queuedPage(context), key = view.client.getQueryCache().find({ queryKey: [context === 'own' ? 'short-link' : 'admin-short-link'], exact: false })!.queryKey
      await view.client.invalidateQueries({ queryKey: key, refetchType: 'none' }); view.toolbarEvent('merge-tags'); expect(screen.queryByRole('dialog')).toBeNull()
      const data = view.client.getQueryData<{ items: (typeof row)[]; meta: unknown }>(key)!
      view.client.setQueryData(key, { ...data, items: data.items.map(item => ({ ...item, updatedAt: 'bad' })) }); view.toolbarEvent('merge-tags'); expect(screen.queryByRole('dialog')).toBeNull()
      view.client.setQueryData(key, data); view.toolbarEvent('merge-tags'); await nextTick(); await approve()
      view.client.setQueryData(['auth', 'me'], { user: { ...actor, permissions: [] } }); await nextTick()
      expect(screen.queryByRole('dialog')).toBeNull(); view.toolbarEvent('merge-tags'); expect(screen.queryByRole('dialog')).toBeNull()
    })
  }
  it.each(['own', 'admin'] as const)('opens a fixed editable rename without an automatic request (%s)', async context => {
    const view = mount(context)
    await screen.findByTestId('console-link-list')
    await waitFor(() => expect((screen.getAllByRole('checkbox')[1] as HTMLInputElement).disabled).toBe(false))
    await fireEvent.click(screen.getAllByRole('checkbox')[1]!)
    await fireEvent.click(screen.getByRole('button', { name: 'Merge tags' }))
    expect(screen.getByRole('dialog', { name: 'Merge tags on selected links' })).toBeTruthy()
    expect(screen.getByRole('textbox', { name: 'Source tags, one per line' })).toBeTruthy()
    expect(screen.getByRole('textbox', { name: 'Target tag' })).toBeTruthy()
    expect(view.fetcher.mock.calls.filter(([, init]) => init?.method === 'POST')).toHaveLength(0)
  })
})
