import { expect, test as base } from '@playwright/test'
import type { APIRequestContext } from '@playwright/test'

import { e2eAdminPassword, e2eAdminUsername } from './support'

interface Group { key: string; permissions: string[]; updatedAt: string }
interface MappingResources {
  userGroup: Group
  providerKeys: string[]
  linkIDs: string[]
  groupKeys: string[]
}

/** Keeps restoration alive on its own API session and timeout after the page or test body closes. */
export const test = base.extend<{ mappingResources: MappingResources }>({
  mappingResources: [async ({ request }, use) => {
    await post(request, '/api/v1/auth/login', { username: e2eAdminUsername, password: e2eAdminPassword })
    const userGroup = (await groups(request)).find(group => group.key === 'user')
    if (!userGroup) throw new Error('Built-in user group was not available for the disposable permission fixture')
    const resources: MappingResources = { userGroup, providerKeys: [], linkIDs: [], groupKeys: [] }
    const errors: unknown[] = []
    try {
      await use(resources)
    } catch (error) {
      errors.push(error)
    } finally {
      const attempt = async (action: () => Promise<void>) => {
        try { await action() } catch (error) { errors.push(error) }
      }
      // Restore shared state first. Failures in disposable-resource cleanup cannot prevent it.
      await attempt(async () => {
        const current = (await groups(request)).find(group => group.key === 'user')
        if (!current) throw new Error('Built-in user group disappeared before permission cleanup')
        await post(request, '/api/v1/admin/user-group/update-permissions', {
          groupKey: 'user', permissions: userGroup.permissions, expectedUpdatedAt: current.updatedAt,
        })
      })
      for (const key of resources.providerKeys) await attempt(async () => {
        const response = await request.get('/api/v1/admin/oidc/provider/list', { timeout: 5_000 })
        const payload = await response.json() as { code: number; data: { providers: Array<{ id: string; key: string; updatedAt: string }> } }
        expect(payload.code).toBe(0)
        const provider = payload.data.providers.find(provider => provider.key === key)
        if (provider) await post(request, '/api/v1/admin/oidc/provider/delete', { id: provider.id, expectedUpdatedAt: provider.updatedAt })
      })
      for (const id of resources.linkIDs) await attempt(async () => {
        await post(request, '/api/v1/admin/short-link/delete', { id })
      })
      for (const groupKey of resources.groupKeys) await attempt(async () => {
        const current = (await groups(request)).find(group => group.key === groupKey)
        if (current) await post(request, '/api/v1/admin/user-group/delete', { groupKey, expectedUpdatedAt: current.updatedAt })
      })
      await attempt(async () => { await post(request, '/api/v1/auth/logout', {}) })
    }
    if (errors.length) throw new AggregateError(errors, 'OIDC group mapping cleanup failed')
  }, { timeout: 45_000 }],
})

async function groups(request: APIRequestContext) {
  const response = await request.get('/api/v1/admin/user-group/list', { timeout: 5_000 })
  const payload = await response.json() as { code: number; data: { groups: Group[] } }
  expect(payload.code).toBe(0)
  return payload.data.groups
}

async function post(request: APIRequestContext, path: string, data: unknown) {
  const response = await request.post(path, { data, timeout: 5_000 })
  expect((await response.json() as { code: number }).code).toBe(0)
}
