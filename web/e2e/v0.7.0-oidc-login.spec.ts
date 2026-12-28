import { randomBytes } from 'node:crypto'

import { expect, test } from '@playwright/test'
import type { Page } from '@playwright/test'

import {
  e2eAdminPassword,
  e2eAdminUsername,
  e2eOIDCPort,
  expectNoHorizontalOverflow,
  serializedPayloadIncludesSecret,
} from './support'

const clientSecret = 'e2e-client-secret'
const issuerURL = `http://127.0.0.1:${e2eOIDCPort}`

test('test identity provider requires the openid authorization scope', async ({ request }) => {
  const params = new URLSearchParams({
    client_id: 'moeurl-allowed', redirect_uri: 'http://127.0.0.1/callback',
    response_type: 'code', state: 'state', nonce: 'nonce', code_challenge: 'challenge', code_challenge_method: 'S256',
  })
  const invalid = await request.get(`${issuerURL}/authorize?${params}`)
  expect(invalid.status()).toBe(400)
  params.set('scope', 'email openid profile')
  const valid = await request.get(`${issuerURL}/authorize?${params}`, { maxRedirects: 0 })
  expect(valid.status()).toBe(302)
})

test('configures multiple OIDC providers from the authentication page', async ({ page }) => {
  const allowedProviderKey = uniqueProviderKey('company')
  const deniedProviderKey = uniqueProviderKey('outside')
  try {
    await expect.poll(async () => (await page.request.get(`${issuerURL}/.well-known/openid-configuration`)).status()).toBe(200)
    await localLogin(page)
    await page.goto('/admin/setting')
    await expect(page.getByTestId('admin-authentication-page')).toBeVisible()

    await page.getByRole('button', { name: '新增提供商' }).click()
    await page.getByLabel('提供商标识').fill(allowedProviderKey)
    await page.getByLabel('显示名称').fill('Company SSO')
    await page.getByLabel('Issuer URL').fill(issuerURL)
    await page.getByLabel('Client ID').fill('moeurl-allowed')
    await page.getByLabel('Client Secret').fill(clientSecret)
    await page.getByLabel('允许的邮箱域名').fill('example.com')
    await page.getByTestId('admin-authentication-page').getByRole('button', { name: '保存', exact: true }).click()
    await expect(page.getByText('身份认证配置已保存。')).toBeVisible()
    await expectNoHorizontalOverflow(page)

    const denied = await createProvider(page, {
      key: deniedProviderKey,
      displayName: 'Outside SSO',
      clientId: 'moeurl-denied',
    })
    expect(denied.code).toBe(0)
    expect(serializedPayloadIncludesSecret(denied, clientSecret)).toBe(false)

    await page.setViewportSize({ width: 390, height: 844 })
    await page.reload()
    await expect(page.getByRole('button', { name: /^Company SSO/ })).toBeVisible()
    await expect(page.getByRole('button', { name: /^Outside SSO/ })).toBeVisible()
    await expectNoHorizontalOverflow(page)
  } finally {
    await cleanupProviders(page, [allowedProviderKey, deniedProviderKey])
  }
})

test('creates and reuses one local identity for repeated OIDC login', async ({ page }) => {
  const providerKey = uniqueProviderKey('repeat')
  const displayName = `Repeat SSO ${providerKey}`
  try {
    await localLogin(page)
    expect((await createProvider(page, { key: providerKey, displayName, clientId: 'moeurl-allowed' })).code).toBe(0)
    await logout(page)

    await page.goto('/login?redirect=/console')
    await page.getByText(displayName, { exact: true }).click()
    await expect(page).toHaveURL(/\/console$/)

    const firstLogin = await currentUser(page)
    expect(firstLogin.group).toBe('user')
    expect(firstLogin.nickname).toBe('OIDC Person')
    expect(firstLogin.username).toMatch(new RegExp(`^oidc-${providerKey}-[a-z2-7]{20}$`))

    await logout(page)
    await page.goto('/login?redirect=/console')
    await page.getByText(displayName, { exact: true }).click()
    await expect(page).toHaveURL(/\/console$/)
    expect((await currentUser(page)).id).toBe(firstLogin.id)
  } finally {
    await cleanupProviders(page, [providerKey])
  }
})

test('maps a verified OIDC group claim through the administration UI into current permissions', async ({ page }) => {
  test.setTimeout(180_000)
  const providerKey = uniqueProviderKey('mapped')
  const displayName = `Mapped SSO ${providerKey}`
  const groupName = `Mapped permission ${providerKey}`
  const suffix = randomBytes(6).toString('hex')
  const desktopViewport = page.viewportSize() ?? { width: 1280, height: 720 }
  let userPermissions: string[] | undefined
  let groupKey: string | undefined
  const createdLinkIDs: string[] = []
  let providerCreated = false
  const scenarioErrors: unknown[] = []

  try {
    await localLogin(page)

    const listedGroupsResponse = await page.request.get('/api/v1/admin/user-group/list')
    const listedGroupsPayload = await listedGroupsResponse.json() as {
      code: number
      data: { groups: Array<{ key: string; permissions: string[]; updatedAt: string }> }
    }
    expect(listedGroupsPayload.code).toBe(0)
    const userGroup = listedGroupsPayload.data.groups.find(({ key }) => key === 'user')
    if (!userGroup) throw new Error('Built-in user group was not available for the disposable permission fixture')
    userPermissions = userGroup.permissions

    const reducedUserPermissionsResponse = await page.request.post('/api/v1/admin/user-group/update-permissions', {
      data: {
        groupKey: 'user',
        permissions: userPermissions.filter(permission => permission !== 'short_link:create'),
        expectedUpdatedAt: userGroup.updatedAt,
      },
    })
    expect((await reducedUserPermissionsResponse.json() as { code: number }).code).toBe(0)

    const createdGroupResponse = await page.request.post('/api/v1/admin/user-group/create', {
      data: { name: groupName, description: 'OIDC automatic group mapping browser fixture' },
    })
    const createdGroupPayload = await createdGroupResponse.json() as {
      code: number
      data: { group: { key: string; updatedAt: string } }
    }
    expect(createdGroupPayload.code).toBe(0)
    groupKey = createdGroupPayload.data.group.key

    const grantedGroupPermissionResponse = await page.request.post('/api/v1/admin/user-group/update-custom-permissions', {
      data: {
        groupKey,
        permissions: ['short_link:create'],
        expectedUpdatedAt: createdGroupPayload.data.group.updatedAt,
      },
    })
    const grantedGroupPermissionPayload = await grantedGroupPermissionResponse.json() as {
      code: number
      data: { group: { updatedAt: string } }
    }
    expect(grantedGroupPermissionPayload.code).toBe(0)

    const providerResult = await createProvider(page, {
      key: providerKey,
      displayName,
      clientId: 'moeurl-group-mapped',
    })
    expect(providerResult.code).toBe(0)
    providerCreated = true

    await page.goto('/admin/setting')
    await page.getByRole('button', { name: new RegExp(`^${displayName}`) }).click()
    await page.getByRole('checkbox', { name: '启用自动补充组映射', exact: true }).check()
    await page.getByTestId('oidc-group-mapping-claim').locator('input').fill('groups')
    await page.getByTestId('oidc-group-mapping-add').click()
    await page.getByTestId('oidc-group-mapping-external').locator('input').fill('e2e-support')
    const targetGroup = page.getByTestId('oidc-group-mapping-target').locator('input[role="combobox"]')
    await expect(targetGroup).toBeEnabled()
    await targetGroup.press('Enter')
    await page.getByRole('option', { name: groupName, exact: true }).click()
    await page.getByTestId('oidc-group-mapping-add').click()
    await expect(page.getByTestId('oidc-group-mapping-row')).toHaveCount(2)
    await page.getByTestId('oidc-group-mapping-remove').last().click()
    await expect(page.getByTestId('oidc-group-mapping-row')).toHaveCount(1)

    await page.setViewportSize({ width: 390, height: 844 })
    await expect(page.getByTestId('oidc-group-mapping')).toBeVisible()
    await expect(page.getByRole('checkbox', { name: '启用自动补充组映射', exact: true })).toBeChecked()
    await expect(page.getByTestId('oidc-group-mapping-claim').locator('input')).toHaveValue('groups')
    await expect(page.getByTestId('oidc-group-mapping-external').locator('input')).toHaveValue('e2e-support')
    await expect(targetGroup).toHaveValue(groupName)
    await targetGroup.scrollIntoViewIfNeeded()
    await expect(targetGroup).toBeInViewport()
    await expectNoHorizontalOverflow(page)
    await page.setViewportSize(desktopViewport)

    const updateResponsePromise = page.waitForResponse(response =>
      new URL(response.url()).pathname === '/api/v1/admin/oidc/provider/update' && response.request().method() === 'POST',
    )
    await page.getByTestId('admin-authentication-page').getByRole('button', { name: '保存', exact: true }).click()
    const updateResponse = await updateResponsePromise
    const updatePayload = await updateResponse.json() as {
      code: number
      data: { provider: { groupMapping: { enabled: boolean; claimName: string; mappings: Array<{ externalValue: string; groupKey: string }> } } }
    }
    expect(updatePayload.code).toBe(0)
    expect(updatePayload.data.provider.groupMapping).toEqual({
      enabled: true,
      claimName: 'groups',
      mappings: [{ externalValue: 'e2e-support', groupKey }],
    })
    expect(serializedPayloadIncludesSecret(updatePayload, clientSecret)).toBe(false)
    await page.reload()
    await page.getByRole('button', { name: new RegExp(`^${displayName}`) }).click()
    await expect(page.getByRole('checkbox', { name: '启用自动补充组映射', exact: true })).toBeChecked()
    await expect(page.getByTestId('oidc-group-mapping-claim').locator('input')).toHaveValue('groups')
    await expect(page.getByTestId('oidc-group-mapping-row')).toHaveCount(1)
    await expect(page.getByTestId('oidc-group-mapping-external').locator('input')).toHaveValue('e2e-support')
    await expect(targetGroup).toHaveValue(groupName)
    await expectNoHorizontalOverflow(page)

    await logout(page)
    await page.goto('/login?redirect=/console')
    await page.getByText(displayName, { exact: true }).click()
    await expect(page).toHaveURL(/\/console$/)

    const mappedUser = await currentUser(page)
    expect(mappedUser.group).toBe('user')
    expect(mappedUser.permissions).toContain('short_link:create')

    const createdLinkResponse = await page.request.post('/api/v1/short-link/create', {
      data: { targetUrl: `https://example.com/oidc-group-mapping-${suffix}` },
    })
    const createdLinkPayload = await createdLinkResponse.json() as {
      code: number
      data: { shortLink: { id: string } }
    }
    expect(createdLinkPayload.code).toBe(0)
    createdLinkIDs.push(createdLinkPayload.data.shortLink.id)

    await logout(page)
    await page.setViewportSize({ width: 390, height: 844 })
    await loginWithGroupClaim(page, displayName, 'unknown')
    await expect(page).toHaveURL(/\/console$/)

    const unmappedUser = await currentUser(page)
    expect(unmappedUser.id).toBe(mappedUser.id)
    expect(unmappedUser.group).toBe('user')
    expect(unmappedUser.permissions).not.toContain('short_link:create')
    const deniedLinkResponse = await page.request.post('/api/v1/short-link/create', {
      data: { targetUrl: `https://example.com/oidc-group-mapping-revoked-${suffix}` },
    })
    const deniedLinkPayload = await deniedLinkResponse.json() as {
      code: number
      data?: { shortLink?: { id: string } }
    }
    if (deniedLinkPayload.data?.shortLink?.id) createdLinkIDs.push(deniedLinkPayload.data.shortLink.id)
    expect(deniedLinkResponse.status()).toBe(200)
    expect(deniedLinkPayload.code).toBe(120001)
    await expectNoHorizontalOverflow(page)

    await logout(page)
    await loginWithGroupClaim(page, displayName, 'missing')
    await expect(page).toHaveURL(/\/login\?oidcError=login_failed$/)
    await expect(page.getByText('单点登录未完成，请重新尝试。', { exact: true })).toBeVisible()
    expect((await currentUser(page)).group).toBe('guest')
    expect((await page.context().cookies()).some(cookie => cookie.name === 'moeurl_session')).toBe(false)
    await expectNoHorizontalOverflow(page)
  } catch (error) {
    scenarioErrors.push(error)
  } finally {
    if (providerCreated) {
      try {
        await cleanupProviders(page, [providerKey])
      } catch (error) {
        scenarioErrors.push(error)
      }
    } else {
      try {
        await page.request.post('/api/v1/auth/logout', { data: {} })
        await localLogin(page)
      } catch (error) {
        scenarioErrors.push(error)
      }
    }

    for (const createdLinkID of createdLinkIDs) {
      try {
        const deletedLinkResponse = await page.request.post('/api/v1/admin/short-link/delete', { data: { id: createdLinkID } })
        expect((await deletedLinkResponse.json() as { code: number }).code).toBe(0)
      } catch (error) {
        scenarioErrors.push(error)
      }
    }

    if (userPermissions) {
      try {
        const refreshedGroupsResponse = await page.request.get('/api/v1/admin/user-group/list')
        const refreshedGroupsPayload = await refreshedGroupsResponse.json() as {
          code: number
          data: { groups: Array<{ key: string; updatedAt: string }> }
        }
        expect(refreshedGroupsPayload.code).toBe(0)
        const currentUserGroup = refreshedGroupsPayload.data.groups.find(({ key }) => key === 'user')
        if (currentUserGroup) {
          const restoreResponse = await page.request.post('/api/v1/admin/user-group/update-permissions', {
            data: { groupKey: 'user', permissions: userPermissions, expectedUpdatedAt: currentUserGroup.updatedAt },
          })
          expect((await restoreResponse.json() as { code: number }).code).toBe(0)
        } else {
          scenarioErrors.push(new Error('Built-in user group disappeared before permission cleanup'))
        }
      } catch (error) {
        scenarioErrors.push(error)
      }
    }

    if (groupKey) {
      try {
        const refreshedGroupsResponse = await page.request.get('/api/v1/admin/user-group/list')
        const refreshedGroupsPayload = await refreshedGroupsResponse.json() as {
          code: number
          data: { groups: Array<{ key: string; updatedAt: string }> }
        }
        expect(refreshedGroupsPayload.code).toBe(0)
        const currentGroup = refreshedGroupsPayload.data.groups.find(({ key }) => key === groupKey)
        if (currentGroup) {
          const deleteGroupResponse = await page.request.post('/api/v1/admin/user-group/delete', {
            data: { groupKey, expectedUpdatedAt: currentGroup.updatedAt },
          })
          expect((await deleteGroupResponse.json() as { code: number }).code).toBe(0)
        }
      } catch (error) {
        scenarioErrors.push(error)
      }
    }
  }
  if (scenarioErrors.length > 0) {
    throw new AggregateError(scenarioErrors, 'OIDC group mapping scenario or cleanup failed')
  }
})

test('rejects a verified identity outside the provider domain allowlist', async ({ page }) => {
  const providerKey = uniqueProviderKey('denied')
  const displayName = `Outside SSO ${providerKey}`
  try {
    await localLogin(page)
    expect((await createProvider(page, { key: providerKey, displayName, clientId: 'moeurl-denied' })).code).toBe(0)
    await logout(page)

    await page.goto('/login')
    await page.getByText(displayName, { exact: true }).click()
    await expect(page).toHaveURL(/\/login\?oidcError=identity_not_allowed$/)
    await expect(page.getByText('当前身份不符合该登录方式的访问规则。')).toBeVisible()

    await localLogin(page)
    expect(await userNicknames(page)).not.toContain('Denied Person')
  } finally {
    await cleanupProviders(page, [providerKey])
  }
})

test('removes a disabled provider from login and rejects direct start attempts', async ({ page }) => {
  const providerKey = uniqueProviderKey('disabled')
  const displayName = `Disabled SSO ${providerKey}`
  try {
    await localLogin(page)
    expect((await createProvider(page, { key: providerKey, displayName, clientId: 'moeurl-allowed' })).code).toBe(0)
    const listed = await providerList(page)
    const provider = listed.providers.find(({ key }) => key === providerKey)
    expect(provider).toBeTruthy()
    if (!provider) return

    const response = await page.request.post('/api/v1/admin/oidc/provider/update', {
      data: {
        id: provider.id,
        displayName: provider.displayName,
        issuerUrl: provider.issuerUrl,
        clientId: provider.clientId,
        clientSecret: { mode: 'preserve' },
        allowedEmailDomains: provider.allowedEmailDomains,
        enabled: false,
        expectedUpdatedAt: provider.updatedAt,
      },
    })
    expect((await response.json() as { code: number }).code).toBe(0)
    await logout(page)
    await page.goto('/login')
    await expect(page.getByText(displayName, { exact: true })).toHaveCount(0)

    const rejected = await page.request.get(`/api/v1/auth/oidc/${providerKey}/start`, { maxRedirects: 0 })
    expect(rejected.status()).toBe(303)
    expect(rejected.headers().location).toBe('/login?oidcError=provider_unavailable')
  } finally {
    await cleanupProviders(page, [providerKey])
  }
})

test('keeps local account login available after OIDC is configured', async ({ page }) => {
  const providerKey = uniqueProviderKey('local')
  try {
    await localLogin(page)
    expect((await createProvider(page, { key: providerKey, displayName: 'Local Login SSO', clientId: 'moeurl-allowed' })).code).toBe(0)
    await logout(page)

    await localLogin(page)
    await expect(page).toHaveURL(/\/$/)
    expect((await currentUser(page)).username).toBe(e2eAdminUsername)
  } finally {
    await cleanupProviders(page, [providerKey])
  }
})

async function localLogin(page: Page) {
  await page.goto('/login')
  await page.getByLabel('账号').fill(e2eAdminUsername)
  await page.getByLabel('密码').fill(e2eAdminPassword)
  await page.getByRole('button', { name: '登录' }).click()
  await expect(page).not.toHaveURL(/\/login/)
}

async function logout(page: Page) {
  const response = await page.request.post('/api/v1/auth/logout', { data: {} })
  expect((await response.json() as { code: number }).code).toBe(0)
}

async function loginWithGroupClaim(page: Page, displayName: string, claim: 'unknown' | 'missing') {
  const cookie = { name: 'moeurl_e2e_group_claim', domain: new URL(issuerURL).hostname, path: '/authorize' }
  await page.context().addCookies([{ ...cookie, value: claim, httpOnly: true, sameSite: 'Lax' }])
  try {
    await page.goto('/login?redirect=/console')
    await page.getByText(displayName, { exact: true }).click()
    await expect(page).toHaveURL(claim === 'missing' ? /\/login\?oidcError=/ : /\/console$/)
  } finally {
    await page.context().clearCookies(cookie)
  }
}

async function currentUser(page: Page) {
  const response = await page.request.get('/api/v1/auth/me')
  const payload = await response.json() as {
    code: number
    data: { user: { id: string; username: string; nickname: string; group: string; permissions: string[] } }
  }
  expect(payload.code).toBe(0)
  return payload.data.user
}

async function userNicknames(page: Page) {
  const response = await page.request.get('/api/v1/admin/user/list?page=1&pageSize=100')
  const payload = await response.json() as { code: number; data: { items: Array<{ nickname: string }> } }
  expect(payload.code).toBe(0)
  return payload.data.items.map(({ nickname }) => nickname)
}

async function providerList(page: Page) {
  const response = await page.request.get('/api/v1/admin/oidc/provider/list')
  const payload = await response.json() as {
    code: number
    data: { providers: Array<{ id: string; key: string; displayName: string; issuerUrl: string; clientId: string; allowedEmailDomains: string[]; updatedAt: string }> }
  }
  expect(payload.code).toBe(0)
  return payload.data
}

async function createProvider(page: Page, input: { key: string; displayName: string; clientId: string }) {
  const response = await page.request.post('/api/v1/admin/oidc/provider/create', {
    data: {
      ...input,
      issuerUrl: issuerURL,
      clientSecret,
      allowedEmailDomains: ['example.com'],
      enabled: true,
    },
  })
  return response.json() as Promise<{ code: number; data: unknown }>
}

async function cleanupProviders(page: Page, providerKeys: string[]) {
  await page.request.post('/api/v1/auth/logout', { data: {} })
  await localLogin(page)
  const listed = await providerList(page)
  for (const providerKey of providerKeys) {
    const provider = listed.providers.find(({ key }) => key === providerKey)
    if (!provider) continue
    const response = await page.request.post('/api/v1/admin/oidc/provider/delete', {
      data: { id: provider.id, expectedUpdatedAt: provider.updatedAt },
    })
    expect((await response.json() as { code: number }).code).toBe(0)
  }
}

function uniqueProviderKey(prefix: string): string {
  return `${prefix}-${randomBytes(4).toString('hex')}`
}
