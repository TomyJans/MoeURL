import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/vue'
import { QueryClient, VueQueryPlugin } from '@tanstack/vue-query'
import { afterEach, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import ProfilePage from './ProfilePage.vue'
import { componentStubs } from '@/test/component-stubs'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key, locale: { value: 'en' } }) }))
vi.mock('vue-router', () => ({ useRoute: () => ({ query: {} }), useRouter: () => ({ replace: () => new Promise(() => {}) }) }))
vi.mock('vue-sonner', () => ({ toast: { error: vi.fn() } }))
const clients: QueryClient[] = []
afterEach(() => { cleanup(); clients.splice(0).forEach(client => client.clear()); vi.unstubAllGlobals() })

// A binding 401 must revoke this mounted page before a pending nickname mutation returns.
it.each(['read', 'start'] as const)('keeps guest identity after a late nickname response during binding %s revocation', async stage => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity, gcTime: Infinity } } })
  clients.push(client)
  const user = { id: '00000000-0000-4000-8000-000000000096', username: 'alice', nickname: 'Alice', group: 'user', permissions: [] }
  client.setQueryData(['auth', 'me'], { user })
  let finishSave!: (response: Response) => void
  let saveStarted = false
  let expired = false
  const response = (data: unknown, status = 200) => new Response(JSON.stringify({ code: status === 200 ? 0 : status, message: '', data }), { status })
  vi.stubGlobal('fetch', vi.fn(async (path: string) => {
    if (path === '/api/v1/user/profile/update') { saveStarted = true; return new Promise<Response>(resolve => { finishSave = resolve }) }
    if (path === '/api/v1/account/oidc/identities') return expired ? response(null, 401) : response({ canLink: true, canUnlink: true, requiresPassword: true, reauthenticationRequired: false, providers: [{ key: 'company', displayName: 'Company', available: true, linked: false }] })
    if (path === '/api/v1/account/oidc/company/link/start') return response(null, 401)
    if (path === '/api/v1/auth/me') return response({ user: expired ? { id: '', username: 'guest', nickname: '', group: 'guest', permissions: [] } : user })
    throw new Error('Unexpected request ' + path)
  }))
  render(ProfilePage, { global: { plugins: [[VueQueryPlugin, { queryClient: client }]], stubs: { ...componentStubs, PasswordChangePanel: true, AccountPreferencesPanel: true, DomainPreferencePanel: true, TimeZonePreferencePanel: true, RedirectPreferencePanel: true, ListPreferencePanel: true, PreferenceSwitcher: true } } })
  await screen.findByText('Company')
  await fireEvent.update(screen.getByLabelText('profile.nicknameLabel'), 'Updated Alice')
  await fireEvent.click(screen.getByText('profile.saveNickname'))
  await waitFor(() => expect(saveStarted).toBe(true))
  expired = true
  if (stage === 'read') await client.refetchQueries({ queryKey: ['account', 'oidc-identities'] })
  else {
    await fireEvent.click(screen.getByText('oidcIdentityLink.link'))
    await fireEvent.update(screen.getByLabelText('oidcIdentityLink.currentPassword'), 'current password')
    await fireEvent.submit(screen.getByTestId('oidc-identity-link-form'))
  }
  await waitFor(() => expect(client.getQueryData(['auth', 'me'])).toMatchObject({ user: { group: 'guest' } }))
  finishSave(response({ user: { ...user, nickname: 'Updated Alice' } }))
  await waitFor(() => expect(client.getMutationCache().getAll()[0]!.state.status).toBe('success'))
  await nextTick()
  expect(client.getQueryData(['auth', 'me'])).toMatchObject({ user: { group: 'guest' } })
  expect(screen.queryByText('profile.saveSuccess')).toBeNull()
})
