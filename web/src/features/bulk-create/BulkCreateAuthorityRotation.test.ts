import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/vue'
import { QueryClient, VueQueryPlugin } from '@tanstack/vue-query'
import { afterEach, expect, it, vi } from 'vitest'
import { componentStubs } from '@/test/component-stubs'
import { getBulkWriteCoordinator } from '@/shared/preferences/csvMappingCoordinator'
import BulkCreateDialog from './BulkCreateDialog.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('vue-sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))
const clients: QueryClient[] = []
const actor = { id: '00000000-0000-0000-0000-000000009991', username: 'authority-ui', nickname: '', group: 'user', permissions: ['short_link:create', 'domain:use_default', 'short_link:set_metadata', 'short_link:custom_slug', 'short_link:use_intermediate', 'short_link:set_max_visits'] }
const response = (data: unknown, code = 0) => new Response(JSON.stringify({ code, message: '', data, meta: {} }))

afterEach(() => { cleanup(); clients.splice(0).forEach(client => client.clear()); vi.unstubAllGlobals(); vi.restoreAllMocks() })

it.each(['visit-limits', 'countdowns'] as const)('renders the original unknown %s after denied retry and grant restoration', async mode => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  clients.push(client); client.setQueryData(['auth', 'me'], { user: actor })
  const revoked = { ...actor, permissions: actor.permissions.filter(permission => permission !== 'short_link:set_max_visits') }
  let calls = 0
  const fetcher = vi.fn<typeof fetch>(async url => {
    if (String(url).endsWith('/auth/me')) return response({ user: revoked })
    calls++
    if (calls === 1) throw new Error('lost acknowledgement')
    return response(null, 120001)
  })
  vi.stubGlobal('fetch', fetcher)
  render(BulkCreateDialog, { global: { plugins: [[VueQueryPlugin, { queryClient: client }]], stubs: componentStubs } })
  await fireEvent.click(screen.getByTestId('bulk-create-open'))
  const suffix = mode === 'countdowns' ? ',intermediate_delay_seconds' : ''
  const text = 'target_url,title,tags,custom_slug,redirect_mode,expires_at,max_visits' + suffix + '\nhttps://example.com/rotation,original,[],Rotation99,intermediate,,1' + (mode === 'countdowns' ? ',3' : '')
  const file = new File([text], 'authority.csv', { type: 'text/csv' })
  Object.defineProperty(file, 'arrayBuffer', { value: async () => new TextEncoder().encode(text).buffer })
  await fireEvent.change(screen.getByTestId('bulk-create-standard-file'), { target: { files: [file] } })
  await waitFor(() => expect(screen.getByTestId('bulk-create-imported-list').textContent).toContain('original'))
  await fireEvent.click(screen.getByTestId('bulk-create-preview'))
  const requestId = screen.getByTestId('bulk-create-request-id').textContent
  const preview = screen.getByTestId('bulk-create-preview-list').textContent
  await fireEvent.click(screen.getByTestId('bulk-create-submit'))
  await waitFor(() => expect(screen.getByTestId('bulk-create-error').textContent).toContain('bulkCreate.unknown'))
  const coordinator = getBulkWriteCoordinator(client), original = coordinator.entry(actor.id).value!
  expect(original.status).toBe('unknown')
  const frozen = JSON.stringify(original.input)
  expect(Object.isFrozen(original.input)).toBe(true)
  // The next server response denies current authority, while the browser still has its old cache.
  await fireEvent.click(screen.getByTestId('bulk-create-submit'))
  await waitFor(() => expect(client.getQueryData(['auth', 'me'])).toEqual({ user: revoked }))
  await waitFor(() => expect(screen.queryByTestId('bulk-create-dialog')).toBeNull())
  expect(coordinator.entry(actor.id).value).toBe(original)
  expect(original.status).toBe('unknown')
  client.setQueryData(['auth', 'me'], { user: actor })
  await fireEvent.click(await screen.findByTestId('bulk-create-open'))
  expect(screen.getByTestId('bulk-create-request-id').textContent).toBe(requestId)
  expect(screen.getByTestId('bulk-create-preview-list').textContent).toBe(preview)
  expect(screen.getByTestId('bulk-create-error').textContent).toContain('bulkCreate.unknown')
  expect(screen.queryByRole('textbox')).toBeNull()
  expect((screen.getByTestId('bulk-create-edit') as HTMLButtonElement).disabled).toBe(true)
  expect(JSON.stringify(original.input)).toBe(frozen)
  const writes = fetcher.mock.calls.filter(([url]) => !String(url).endsWith('/auth/me'))
  expect(writes).toHaveLength(2)
  expect(writes.map(([url]) => url)).toEqual(Array(2).fill('/api/v1/short-link/batch-create-with-' + mode))
  expect(writes[0]![1]!.body).toBe(writes[1]![1]!.body)
  await fireEvent.click(screen.getByTestId('bulk-create-close'))
  expect(screen.getByTestId('bulk-create-close-warning')).toBeTruthy()
  expect(coordinator.entry(actor.id).value).toBe(original)
  await fireEvent.click(screen.getByTestId('bulk-create-keep'))
  expect(screen.queryByTestId('bulk-create-close-warning')).toBeNull()
  expect(coordinator.entry(actor.id).value).toBe(original)
  expect(calls).toBe(2)
  await fireEvent.click(screen.getByTestId('bulk-create-close'))
  await fireEvent.click(screen.getByTestId('bulk-create-discard'))
  expect(screen.queryByTestId('bulk-create-dialog')).toBeNull()
  expect(coordinator.entry(actor.id).value).toBeNull()
  await fireEvent.click(screen.getByTestId('bulk-create-open'))
  expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('')
  expect(screen.queryByTestId('bulk-create-request-id')).toBeNull()
  expect(calls).toBe(2)
})
