import { randomBytes } from 'node:crypto'
import { execFileSync } from 'node:child_process'
import { expect, test as base } from '@playwright/test'
import type { APIRequestContext, Page, TestInfo } from '@playwright/test'
import { e2eAdminPassword, e2eAdminUsername, e2eHost, e2eOIDCPort, expectNoHorizontalOverflow, shouldSkipDockerCompose } from './support'

interface Account { id: string; username: string; nickname: string; group: string; supplementalGroups?: string[] }
interface Provider { id: string; key: string; displayName: string; issuerUrl: string; clientId: string; allowedEmailDomains: string[]; enabled: boolean; updatedAt: string; callbackUrl: string; linkCallbackUrl: string; groupMapping: { enabled: boolean; claimName: string; mappings: Array<{ externalValue: string; groupKey: string }> } }
interface Scenario { admin: APIRequestContext; account: () => Promise<Account>; provider: (mapped?: boolean) => Promise<Provider>; accounts: Account[]; groupKeys: string[] }
const password = ' identity-link local password '
const issuer = `http://127.0.0.1:${e2eOIDCPort}`
const authorizationEndpoint = `https://127.0.0.1:${Number(e2eOIDCPort) + 1000}/authorize`
const panel = (page: Page) => page.getByTestId('oidc-identity-link-panel')
const row = (page: Page, key: string) => panel(page).locator(`[data-provider-key="${key}"]`)

const test = base.extend<{ scenario: Scenario }>({
  scenario: [async ({ request }, use) => {
    await post(request, '/api/v1/auth/login', { username: e2eAdminUsername, password: e2eAdminPassword })
    const accounts: Account[] = [], providerKeys: string[] = [], groupKeys: string[] = []
    const errors: unknown[] = []
    try {
      await use({ admin: request, accounts, groupKeys,
        async account() {
          const result = await post<{ user: Account }>(request, '/api/v1/admin/user/create', { username: `identity-${randomBytes(6).toString('hex')}`, password, nickname: 'Binding fixture', groupKey: 'user', status: 'active' })
          accounts.push(result.user)
          return result.user
        },
        async provider(mapped = false) {
          const key = `bind-${randomBytes(6).toString('hex')}`
          const mappings = []
          if (mapped) {
            const result = await post<{ group: { key: string } }>(request, '/api/v1/admin/user-group/create', { name: `Binding ${key}`, description: 'Isolated identity binding fixture' })
            groupKeys.push(result.group.key)
            mappings.push({ externalValue: 'e2e-support', groupKey: result.group.key })
          }
          const result = await post<{ provider: Provider }>(request, '/api/v1/admin/oidc/provider/create', { key, displayName: `SSO ${key}`, issuerUrl: issuer, clientId: mapped ? 'moeurl-group-mapped' : 'moeurl-allowed', clientSecret: 'e2e-client-secret', allowedEmailDomains: ['example.com'], enabled: true, groupMapping: { enabled: mapped, claimName: mapped ? 'groups' : '', mappings } })
          providerKeys.push(key)
          return result.provider
        },
      })
    } catch (error) { errors.push(error) } finally {
      const attempt = async (action: () => Promise<unknown>) => { try { await action() } catch (error) { errors.push(error) } }
      for (const account of accounts) await attempt(() => post(request, '/api/v1/admin/user/update', { id: account.id, nickname: 'Binding fixture', status: 'disabled' }))
      for (const key of providerKeys) await attempt(async () => {
        const { providers } = await get<{ providers: Provider[] }>(request, '/api/v1/admin/oidc/provider/list')
        const provider = providers.find(item => item.key === key)
        if (provider) await post(request, '/api/v1/admin/oidc/provider/delete', { id: provider.id, expectedUpdatedAt: provider.updatedAt })
      })
      for (const groupKey of groupKeys) await attempt(async () => {
        const { groups } = await get<{ groups: Array<{ key: string; updatedAt: string }> }>(request, '/api/v1/admin/user-group/list')
        const group = groups.find(item => item.key === groupKey)
        if (group) await post(request, '/api/v1/admin/user-group/delete', { groupKey, expectedUpdatedAt: group.updatedAt })
      })
    }
    if (errors.length) throw new AggregateError(errors, 'Identity binding scenario or cleanup failed')
  }, { timeout: 45_000 }],
})
test.describe.configure({ mode: 'parallel' })
// Only this isolated suite trusts the deliberately public test IdP certificate.
test.use({ serviceWorkers: 'block', ignoreHTTPSErrors: true })

for (const width of [1440, 390]) for (const locale of ['zh-CN', 'en']) {
test(`recovers one explicit unlink operation after a lost unlink response ${locale} ${width}`, async ({ page, scenario }) => {
  const account = await scenario.account(), provider = await scenario.provider()
  await page.setViewportSize({ width, height: 900 })
  await page.addInitScript(value => localStorage.setItem('moeurl.language', value), locale)
  await login(page, account)
  await begin(page, provider.key); await confirm(page)
  await expect(row(page, provider.key)).toContainText(locale === 'en' ? 'Linked' : '已绑定')
  let unlinkRequests = 0
  await page.route(`**/api/v1/account/oidc/${provider.key}/unlink`, async route => {
    unlinkRequests += 1
    await route.abort('connectionreset')
  })
  await beginUnlink(page, provider.key)
  await page.getByRole('dialog').getByLabel(/^(当前密码|Current password)$/, { exact: true }).fill(password)
  await page.getByRole('dialog').getByRole('button', { name: /^(验证并解绑|Verify and unlink)$/ }).click()
  await expect(panel(page)).toContainText(locale === 'en' ? 'The unlink result is unknown' : '解绑结果尚未确认')
  expect(unlinkRequests).toBe(1)
  await page.getByRole('link', { name: locale === 'en' ? 'Back to console' : '返回控制台', exact: true }).click()
  await expect(page).toHaveURL(/\/console$/)
  await page.goBack()
  await expect(panel(page)).toContainText(locale === 'en' ? 'The unlink result is unknown' : '解绑结果尚未确认')
  await expect(row(page, provider.key)).toHaveCount(0)
  await page.unroute(`**/api/v1/account/oidc/${provider.key}/unlink`)
  const prepare = page.waitForResponse(response => new URL(response.url()).pathname.endsWith('/unlink/recovery/prepare'))
  await page.getByRole('button', { name: locale === 'en' ? 'Prepare recovery' : '准备恢复操作' }).click()
  expect((await (await prepare).json()).data.operationId).toMatch(/^[0-9a-f-]{36}$/)
  await page.getByRole('button', { name: locale === 'en' ? 'Execute selected recovery' : '执行所选恢复操作' }).click()
  await expect(page).toHaveURL(/\/login\?redirect=\/profile$/)
  expect(unlinkRequests).toBe(1)
  await login(page, account)
  await expect(row(page, provider.key)).toContainText(locale === 'en' ? 'Linked' : '已绑定')
  await expect(row(page, provider.key).getByRole('button', { name: /^(解绑|Unlink)$/ })).toBeVisible()
})
}

for (const width of [1440, 390]) for (const locale of ['zh-CN', 'en']) {
  test(`owner can unlink their own provider and locally sign in again ${locale} ${width}`, async ({ page, browser, scenario }) => {
    const account = await scenario.account(), provider = await scenario.provider()
    await page.setViewportSize({ width, height: 900 })
    await page.addInitScript(value => localStorage.setItem('moeurl.language', value), locale)
    await login(page, account)
    await begin(page, provider.key); await confirm(page)
    await expect(row(page, provider.key)).toContainText(locale === 'en' ? 'Linked' : '已绑定')
    const otherSession = await browser.newContext({ baseURL: `http://${e2eHost}` })
    try {
    await post(otherSession.request, '/api/v1/auth/login', { username: account.username, password })
    let unlinks = 0
    page.on('request', request => { if (new URL(request.url()).pathname.endsWith(`/${provider.key}/unlink`)) unlinks += 1 })
    await beginUnlink(page, provider.key)
    await page.getByRole('dialog').getByLabel(/^(当前密码|Current password)$/).fill(password)
    const unlink = page.waitForResponse(response => new URL(response.url()).pathname.endsWith(`/${provider.key}/unlink`))
    await page.getByRole('dialog').getByRole('button', { name: locale === 'en' ? 'Verify and unlink' : '验证并解绑' }).click()
    expect(await (await unlink).json()).toMatchObject({ code: 0 })
    await expect(page).toHaveURL(/\/login\?redirect=\/profile$/)
    expect(unlinks).toBe(1)
    expect((await current(page)).group).toBe('guest')
    const oldSession = await otherSession.request.get('/api/v1/auth/password/status')
    expect(oldSession.status()).toBe(401)
    await login(page, account)
    await expect(row(page, provider.key)).toContainText(locale === 'en' ? 'Not linked' : '未绑定')
    await expect(row(page, provider.key).getByRole('button', { name: /^(解绑|Unlink)$/ })).toHaveCount(0)
    expect((await current(page)).id).toBe(account.id)
    await expectNoHorizontalOverflow(page)
    } finally { await otherSession.close() }
  })
}

test('a committed unlink with a lost response recovers after explicit same-owner local reauthentication', async ({ page, scenario }) => {
  const account = await scenario.account(), provider = await scenario.provider()
  await login(page, account)
  await begin(page, provider.key); await confirm(page)
  await expect(row(page, provider.key)).toContainText('已绑定')
  let unlinks = 0
  const pattern = `**/api/v1/account/oidc/${provider.key}/unlink`
  await page.route(pattern, async route => {
    unlinks += 1
    const result = await route.fetch()
    expect(await result.json()).toMatchObject({ code: 0, data: { unlinked: true } })
    await route.abort('connectionreset')
  })
  await beginUnlink(page, provider.key)
  await page.getByRole('dialog').getByLabel('当前密码', { exact: true }).fill(password)
  await page.getByRole('dialog').getByRole('button', { name: '验证并解绑', exact: true }).click()
  await expect(panel(page)).toContainText('解绑结果尚未确认')
  await page.unroute(pattern)
  const prepare = page.waitForResponse(response => new URL(response.url()).pathname.endsWith('/unlink/recovery/prepare'))
  await page.getByRole('button', { name: '准备恢复操作', exact: true }).click()
  expect((await prepare).status()).toBe(401)
  await expect(page).toHaveURL(/\/login\?redirect=\/profile$/)
  await loginForm(page, account)
  await expect(panel(page)).toContainText('解绑结果尚未确认')
  await expect(row(page, provider.key)).toHaveCount(0)
  await page.getByRole('button', { name: '准备恢复操作', exact: true }).click()
  await expect(panel(page)).toContainText('恢复操作已准备')
  await page.getByRole('button', { name: '执行所选恢复操作', exact: true }).click()
  await expect(page).toHaveURL(/\/login\?redirect=\/profile$/)
  await loginForm(page, account)
  await expect(row(page, provider.key)).toContainText('未绑定')
  expect(unlinks).toBe(1)
})

test('an expired prepared operation requires explicit restart while the original unknown gate remains', async ({ page, scenario }, info) => {
  test.skip(shouldSkipDockerCompose(), 'Requires the isolated Compose database for database-clock expiry.')
  const account = await scenario.account(), provider = await scenario.provider()
  await login(page, account)
  await begin(page, provider.key); await confirm(page)
  await expect(row(page, provider.key)).toContainText('已绑定')
  const pattern = `**/api/v1/account/oidc/${provider.key}/unlink`
  await page.route(pattern, route => route.abort('connectionreset'))
  await beginUnlink(page, provider.key)
  await page.getByRole('dialog').getByLabel('当前密码', { exact: true }).fill(password)
  await page.getByRole('dialog').getByRole('button', { name: '验证并解绑', exact: true }).click()
  await expect(panel(page)).toContainText('解绑结果尚未确认')
  await page.unroute(pattern)
  const preparation = page.waitForResponse(response => new URL(response.url()).pathname.endsWith('/unlink/recovery/prepare'))
  await page.getByRole('button', { name: '准备恢复操作', exact: true }).click()
  const first = (await (await preparation).json()).data.operationId as string
  expireOwnedRecoveryOperation(info, first)
  const execution = page.waitForResponse(response => new URL(response.url()).pathname.endsWith('/unlink/recovery/execute'))
  await page.getByRole('button', { name: '执行所选恢复操作', exact: true }).click()
  expect(await (await execution).json()).toMatchObject({ code: 340106 })
  await expect(panel(page)).toContainText('解绑结果尚未确认')
  await expect(row(page, provider.key)).toHaveCount(0)
  await page.getByRole('button', { name: '放弃所选操作并重新准备', exact: true }).click()
  await expect(panel(page)).toContainText('解绑结果尚未确认')
  const nextPreparation = page.waitForResponse(response => new URL(response.url()).pathname.endsWith('/unlink/recovery/prepare'))
  await page.getByRole('button', { name: '准备恢复操作', exact: true }).click()
  const next = (await (await nextPreparation).json()).data.operationId as string
  expect(next).not.toBe(first)
  await page.getByRole('button', { name: '执行所选恢复操作', exact: true }).click()
  await expect(page).toHaveURL(/\/login\?redirect=\/profile$/)
  await loginForm(page, account)
  await expect(row(page, provider.key)).toContainText('已绑定')
})


for (const width of [1440, 390]) for (const locale of ['zh-CN', 'en']) {
  test(`personal account can start OIDC binding ${locale} ${width}`, async ({ page, scenario }, info) => {
    const account = await scenario.account(), provider = await scenario.provider(true)
    await page.setViewportSize({ width, height: 900 })
    await page.addInitScript(value => localStorage.setItem('moeurl.language', value), locale)
    await login(page, account)
    expect(new URL(page.url()).host).toBe(e2eHost)
    const before = await current(page)
    expect(before.id).toBe(account.id)
    const created = await post<{ shortLink: { id: string } }>(page.request, '/api/v1/short-link/create', { targetUrl: 'https://example.com/retained-resource' })
    const session = (await page.context().cookies()).find(cookie => cookie.name === 'moeurl_session')?.value
    const directoryRequest = page.waitForRequest(request => new URL(request.url()).pathname === '/api/v1/account/oidc/identities')
    await page.reload()
    expect((await directoryRequest).headers()['x-moeurl-expected-user-id']).toBe(account.id)
    await expect(panel(page).getByRole('heading', { name: locale === 'en' ? 'External login accounts' : '外部登录账号' })).toBeVisible()
    await begin(page, provider.key)
    await expectNoHorizontalOverflow(page)
    await expect(page.getByRole('dialog').getByText(locale === 'en' ? /This adds a sign-in method/ : /本次将为当前 MoeURL 账号增加登录方式/)).toBeVisible()
    const cancel = page.getByRole('dialog').getByRole('button', { name: /^(取消|Cancel)$/ })
    await cancel.focus(); await expect(cancel).toBeFocused()
    const proceed = page.getByRole('dialog').getByRole('button', { name: /^(验证并继续|Verify and continue)$/ })
    await proceed.focus(); await expect(proceed).toBeFocused()
    await screenshot(page, info, `confirmation-${locale}-${width}`)
    const startRequest = page.waitForRequest(request => new URL(request.url()).pathname === `/api/v1/account/oidc/${provider.key}/link/start`)
    const callback = page.waitForRequest(request => new URL(request.url()).pathname === `/api/v1/account/oidc/${provider.key}/link/callback`)
    await confirm(page)
    expect((await startRequest).headers()['x-moeurl-expected-user-id']).toBe(account.id)
    const navigation = await callback
    expect(navigation.isNavigationRequest()).toBe(true)
    expect(navigation.headers()['x-moeurl-expected-user-id']).toBeUndefined()
    await expect(page).toHaveURL(/\/profile$/)
    await expect(row(page, provider.key)).toContainText(locale === 'en' ? 'Linked' : '已绑定')
    expect(await current(page)).toEqual(before)
    const afterSession = (await page.context().cookies()).find(cookie => cookie.name === 'moeurl_session')?.value
    expect(Boolean(session) && session === afterSession).toBe(true)
    expect((await current(page)).supplementalGroups ?? []).toEqual(before.supplementalGroups ?? [])
    await expect(row(page, provider.key).getByRole('button', { name: locale === 'en' ? 'Unlink' : '解绑', exact: true })).toBeVisible()
    await screenshot(page, info, `linked-${locale}-${width}`)
    await logout(page)
    await page.goto('/login?redirect=/profile')
    await page.getByText(provider.displayName, { exact: true }).click()
    await expect(page).toHaveURL(/\/profile$/)
    expect((await current(page)).id).toBe(account.id)
    expect((await current(page)).group).toBe(before.group)
    expect((await current(page)).supplementalGroups).toContain(scenario.groupKeys[0])
    const links = await get<{ items: Array<{ id: string }> }>(page.request, '/api/v1/short-link/list?page=1&pageSize=100')
    expect(links.items.some(item => item.id === created.shortLink.id)).toBe(true)
    await post(page.request, '/api/v1/short-link/delete', { id: created.shortLink.id })
    const other = await scenario.account()
    await logout(page); await login(page, other)
    await begin(page, provider.key); await confirm(page)
    await expect(page).toHaveURL(/\/profile$/)
    await expect(panel(page)).toContainText(locale === 'en' ? 'This external account cannot be linked.' : '无法绑定该外部账号')
    expect((await current(page)).id).toBe(other.id)
    await expect(row(page, provider.key)).toContainText(locale === 'en' ? 'Not linked' : '未绑定')
    await logout(page); await login(page, account)
    const listed = await get<{ providers: Provider[] }>(scenario.admin, '/api/v1/admin/oidc/provider/list')
    const active = listed.providers.find(item => item.key === provider.key)!
    const disabled = await post<{ provider: Provider }>(scenario.admin, '/api/v1/admin/oidc/provider/update', { ...providerInput(active), enabled: false })
    await page.reload()
    await expect(row(page, provider.key)).toContainText(locale === 'en' ? 'currently unavailable' : '当前不可用')
    await expect(row(page, provider.key)).toContainText(locale === 'en' ? 'Linked' : '已绑定')
    await post(scenario.admin, '/api/v1/admin/oidc/provider/delete', { id: disabled.provider.id, expectedUpdatedAt: disabled.provider.updatedAt })
    await page.reload()
    await expect(row(page, provider.key)).toContainText(locale === 'en' ? 'currently unavailable' : '当前不可用')
    await expectNoHorizontalOverflow(page)
  })
}

test('initial administrator binds through profile and administration displays both callback URIs', async ({ page, scenario }) => {
  const provider = await scenario.provider()
  await login(page, { username: e2eAdminUsername }, e2eAdminPassword)
  const before = await current(page)
  await page.goto('/admin/setting')
  await page.getByRole('button', { name: new RegExp(`^${provider.displayName}`) }).click()
  await expect(page.getByText(provider.callbackUrl, { exact: true })).toBeVisible()
  await expect(page.getByText(provider.linkCallbackUrl, { exact: true })).toBeVisible()
  await expect(page.getByText(/追加允许的账号绑定回调 URI/)).toBeVisible()
  await page.goto('/profile')
  await begin(page, provider.key); await confirm(page, e2eAdminPassword)
  await expect(page).toHaveURL(/\/profile$/)
  await expect(row(page, provider.key)).toContainText('已绑定')
  expect(await current(page)).toEqual(before)
})

test('cancel clears the password, real wrong-password failures lead to friendly rate limiting', async ({ page, scenario }) => {
  const account = await scenario.account(), provider = await scenario.provider()
  await login(page, account)
  await begin(page, provider.key)
  await page.getByRole('dialog').getByLabel('当前密码', { exact: true }).fill(password)
  let starts = 0
  page.on('request', request => { if (new URL(request.url()).pathname.endsWith('/link/start')) starts += 1 })
  await page.getByRole('dialog').getByRole('button', { name: '取消', exact: true }).click()
  await begin(page, provider.key)
  await expect(page.getByRole('dialog').getByLabel('当前密码', { exact: true })).toHaveValue('')
  expect(starts).toBe(0)
  await page.getByRole('dialog').getByRole('button', { name: '取消', exact: true }).click()
  for (let index = 0; index < 10; index += 1) {
    await begin(page, provider.key)
    const response = page.waitForResponse(value => new URL(value.url()).pathname.endsWith('/link/start'))
    await confirm(page, 'incorrect password')
    expect((await (await response).json()).code).toBe(index < 9 ? 110101 : 110103)
    await expect(page.getByRole('dialog')).toHaveCount(0)
    await expect(page.getByText(index < 9 ? '当前密码不正确，请重试。' : '尝试次数过多，请稍后重试。').last()).toBeVisible()
  }
  await begin(page, provider.key)
  const response = page.waitForResponse(value => new URL(value.url()).pathname.endsWith('/link/start'))
  await confirm(page)
  expect((await (await response).json()).code).toBe(110103)
  await expect(page.getByText('尝试次数过多，请稍后重试。').last()).toBeVisible()
  expect((await current(page)).id).toBe(account.id)
})

for (const change of ['provider', 'same-session-user', 'other-account'] as const) {
  test(`rejects an attempt after ${change} changes during actual IdP navigation`, async ({ page, scenario }) => {
    const account = await scenario.account(), other = await scenario.account(), provider = await scenario.provider()
    await login(page, account)
    let release!: () => void, arrived!: () => void, completed!: () => void
    const gate = new Promise<void>(resolve => { release = resolve })
    const ready = new Promise<void>(resolve => { arrived = resolve })
    let routeArrived = false
    const done = new Promise<void>(resolve => { completed = resolve })
    await page.route(`${authorizationEndpoint}?**`, async route => {
      routeArrived = true
      arrived()
      try { await gate; await route.continue() } finally { completed() }
    })
    try {
      await begin(page, provider.key)
      // This test releases the authorization navigation only after changing the actor or provider.
      await confirm(page, password, { noWaitAfter: true })
      await ready
      if (change === 'provider') await post(scenario.admin, '/api/v1/admin/oidc/provider/update', { ...providerInput(provider), enabled: false })
      else {
        await post(page.request, '/api/v1/auth/logout', {})
        await post(page.request, '/api/v1/auth/login', { username: change === 'other-account' ? other.username : account.username, password })
      }
      release()
      await expect(page).toHaveURL(/\/profile$/)
      await expect(panel(page)).toBeVisible()
      await expect(row(page, provider.key)).toContainText('未绑定')
      expect((await current(page)).id).toBe(change === 'other-account' ? other.id : account.id)
      await expect(panel(page)).toContainText(change === 'provider' ? '无法确认绑定结果' : '登录会话已失效')
    } finally {
      release()
      if (routeArrived) await done
      await page.unroute(`${authorizationEndpoint}?**`)
    }
  })
}

for (const width of [1440, 390]) for (const locale of ['zh-CN', 'en']) {
  test(`administrator password reset cancels pending binding ${locale} ${width}`, async ({ page, browser, scenario }, info) => {
    const account = await scenario.account(), provider = await scenario.provider()
    const replacement = 'replacement identity-link password'
    const adminContext = await browser.newContext({ baseURL: info.project.use.baseURL, locale, viewport: { width, height: 900 }, serviceWorkers: 'block' })
    const otherDevice = await browser.newContext({ baseURL: info.project.use.baseURL, serviceWorkers: 'block' })
    const adminPage = await adminContext.newPage()
    let release!: () => void, arrived!: () => void, completed!: () => void
    const gate = new Promise<void>(resolve => { release = resolve })
    const ready = new Promise<void>(resolve => { arrived = resolve })
    let routeArrived = false
    const done = new Promise<void>(resolve => { completed = resolve })
    await page.route(`${authorizationEndpoint}?**`, async route => {
      routeArrived = true
      arrived()
      try { await gate; await route.continue() } finally { completed() }
    })
    try {
      await page.setViewportSize({ width, height: 900 })
      await page.addInitScript(value => localStorage.setItem('moeurl.language', value), locale)
      await adminPage.addInitScript(value => localStorage.setItem('moeurl.language', value), locale)
      await login(page, account)
      await post(otherDevice.request, '/api/v1/auth/login', { username: account.username, password })
      await begin(page, provider.key)
      // The authorization navigation is held until the administrator revokes the session.
      await confirm(page, password, { noWaitAfter: true })
      await ready
      await login(adminPage, { username: e2eAdminUsername }, e2eAdminPassword)
      await adminPage.goto('/admin/user')
      const target = adminPage.getByTestId('console-user-row').filter({ hasText: account.username })
      await target.getByRole('button', { name: locale === 'en' ? 'More actions' : '更多操作', exact: true }).click()
      const actions = adminPage.getByTestId('console-user-actions')
      await expect(actions).toContainText(locale === 'en'
        ? 'Resetting the password signs this account out on all devices and cancels pending identity links.'
        : '重置密码将退出该账号的所有设备，并使未完成的身份绑定失效。')
      await expectNoHorizontalOverflow(adminPage)
      await screenshot(adminPage, info, `password-reset-${locale}-${width}`)
      await actions.getByLabel(locale === 'en' ? 'New password' : '新密码', { exact: true }).fill(replacement)
      const reset = adminPage.waitForResponse(value => new URL(value.url()).pathname === '/api/v1/admin/user/reset-password')
      await actions.getByRole('button', { name: locale === 'en' ? 'Reset password' : '重置密码', exact: true }).click()
      expect(await (await reset).json()).toMatchObject({ code: 0 })
      for (const api of [page.request, otherDevice.request]) {
        const me = await api.get('/api/v1/auth/me')
        expect(me.status()).toBe(200)
        expect(await me.json()).toEqual({ code: 0, message: 'OK', data: { user: { id: '', username: 'guest', nickname: 'Guest', group: 'guest', permissions: [], supplementalGroups: [] } }, meta: {} })
        const protectedResponse = await api.get('/api/v1/account/oidc/identities', { headers: { 'X-MoeURL-Expected-User-ID': account.id } })
        expect(protectedResponse.status()).toBe(401)
        expect(await protectedResponse.json()).toMatchObject({ code: 110101 })
      }
      expect((await current(adminPage)).username).toBe(e2eAdminUsername)
      release()
      await expect(page).toHaveURL(url => url.pathname === '/login')
      await login(page, account, replacement)
      await expect(row(page, provider.key)).toContainText(locale === 'en' ? 'Not linked' : '未绑定')
      expect((await current(page)).id).toBe(account.id)
    } finally {
      release()
      if (routeArrived) await done
      await page.unroute(`${authorizationEndpoint}?**`)
      await adminContext.close()
      await otherDevice.close()
    }
  })
}

for (const width of [1440, 390]) for (const locale of ['zh-CN', 'en']) {
  test(`administrator self password reset returns to login ${locale} ${width}`, async ({ page, scenario }, info) => {
    const username = `self-reset-${randomBytes(6).toString('hex')}`
    const created = await post<{ user: Account }>(scenario.admin, '/api/v1/admin/user/create', { username, password, nickname: 'Self reset fixture', groupKey: 'admin', status: 'active' })
    scenario.accounts.push(created.user)
    const replacement = 'replacement self-reset password'
    await page.setViewportSize({ width, height: 900 })
    await page.addInitScript(value => localStorage.setItem('moeurl.language', value), locale)
    await login(page, created.user)
    await page.goto('/admin/user')
    const target = page.getByTestId('console-user-row').filter({ hasText: username })
    await target.getByRole('button', { name: locale === 'en' ? 'More actions' : '更多操作', exact: true }).click()
    const actions = page.getByTestId('console-user-actions')
    await actions.getByLabel(locale === 'en' ? 'New password' : '新密码', { exact: true }).fill(replacement)
    const reset = page.waitForResponse(value => new URL(value.url()).pathname === '/api/v1/admin/user/reset-password')
    await actions.getByRole('button', { name: locale === 'en' ? 'Reset password' : '重置密码', exact: true }).click()
    expect(await (await reset).json()).toMatchObject({ code: 0 })
    await expect(page).toHaveURL(url => url.pathname === '/login' && url.searchParams.get('redirect') === '/admin/user')
    await expect(page.getByTestId('console-page-admin-users')).toHaveCount(0)
    await expect(page.getByLabel(/^(账号|Username)$/, { exact: true })).toBeVisible()
    expect((await current(page)).group).toBe('guest')
    await expectNoHorizontalOverflow(page)
    await screenshot(page, info, `self-password-reset-${locale}-${width}`)
    await login(page, created.user, replacement)
    expect((await current(page)).id).toBe(created.user.id)
  })
}

for (const width of [1440, 390]) for (const locale of ['zh-CN', 'en']) {
  test(`pure OIDC account uses a recent login to add an identity ${locale} ${width}`, async ({ page, scenario }, info) => {
    const existing = await scenario.provider(), target = await scenario.provider()
    await page.setViewportSize({ width, height: 900 })
    await page.addInitScript(value => localStorage.setItem('moeurl.language', value), locale)
    await page.goto('/login?redirect=/profile')
    await page.getByText(existing.displayName, { exact: true }).click()
    await expect(page).toHaveURL(/\/profile$/)
    const before = await current(page)
    scenario.accounts.push(before)
    const session = (await page.context().cookies()).find(cookie => cookie.name === 'moeurl_session')?.value
    await expect(row(page, existing.key)).toContainText(locale === 'en' ? 'Linked' : '已绑定')
    await expect(row(page, existing.key).getByRole('button', { name: /^(解绑|Unlink)$/ })).toHaveCount(0)
    await expect(row(page, target.key).getByRole('button', { name: /^(解绑|Unlink)$/ })).toHaveCount(0)
    await expect(panel(page)).toContainText(locale === 'en' ? 'Your recent OIDC sign-in is verified.' : '已使用近期 OIDC 登录验证')
    await begin(page, target.key)
    await expect(page.getByRole('dialog').getByLabel(/^(当前密码|Current password)$/)).toHaveCount(0)
    await expectNoHorizontalOverflow(page)
    await screenshot(page, info, `pure-oidc-confirm-${locale}-${width}`)
    const request = page.waitForRequest(value => new URL(value.url()).pathname.endsWith(`/${target.key}/link/start`))
    await page.getByRole('dialog').getByRole('button', { name: /^(验证并继续|Verify and continue)$/ }).click()
    expect((await request).postDataJSON()).toEqual({})
    await expect(page).toHaveURL(/\/profile$/)
    await expect(row(page, target.key)).toContainText(locale === 'en' ? 'Linked' : '已绑定')
    expect(await current(page)).toEqual(before)
    expect((await page.context().cookies()).find(cookie => cookie.name === 'moeurl_session')?.value).toBe(session)
    await screenshot(page, info, `pure-oidc-linked-${locale}-${width}`)
    await logout(page)
    await page.goto('/login?redirect=/profile')
    await page.getByText(target.displayName, { exact: true }).click()
    await expect(page).toHaveURL(/\/profile$/)
    expect((await current(page)).id).toBe(before.id)
  })

  test.describe(`pure OIDC account must log in again after the window ${locale} ${width}`, () => {
    test.skip(shouldSkipDockerCompose(), 'This session-expiration fixture requires the owned Compose database.')
    test(`rejects an expired OIDC session`, async ({ page, scenario }, info) => {
      const existing = await scenario.provider(), target = await scenario.provider()
      await page.setViewportSize({ width, height: 900 })
      await page.addInitScript(value => localStorage.setItem('moeurl.language', value), locale)
      await page.goto('/login?redirect=/profile')
      await page.getByText(existing.displayName, { exact: true }).click()
      await expect(page).toHaveURL(/\/profile$/)
      const account = await current(page)
      scenario.accounts.push(account)
      expireOwnedSessionWindow(info, account.id)
      await page.reload()
      await expect(panel(page)).toContainText(locale === 'en' ? 'Sign out and sign in through an existing OIDC identity' : '请退出并通过已有 OIDC 身份重新登录')
      await expect(row(page, target.key).getByRole('button', { name: /^(绑定|Link)$/ })).toBeDisabled()
      const rejected = await page.request.post(`/api/v1/account/oidc/${target.key}/link/start`, { data: {}, headers: { 'X-MoeURL-Expected-User-ID': account.id, Origin: `http://${e2eHost}`, 'Sec-Fetch-Site': 'same-origin' } })
      expect(rejected.status()).toBe(200)
      expect(await rejected.json()).toMatchObject({ code: 340108 })
      await expectNoHorizontalOverflow(page)
      await screenshot(page, info, `pure-oidc-expired-${locale}-${width}`)
    })
  })
}

/** Changes only the disposable worker database to exercise an elapsed authentication window. */
function expireOwnedSessionWindow(info: TestInfo, userId: string) {
  const project: unknown = info.config.metadata.e2eComposeProjectNames[info.parallelIndex]
  if (info.config.metadata.e2eSkipDockerCompose || typeof project !== 'string' || !/^moeurl-e2e-[a-z0-9][a-z0-9_-]*$/.test(project) || !/^[a-f0-9-]{36}$/.test(userId)) throw new Error('Expected an owned E2E session fixture')
  const run = (args: string[]) => execFileSync('docker', args, { encoding: 'utf8', timeout: 10_000 }).trim()
  const containers = run(['ps', '-q', '--filter', `label=com.docker.compose.project=${project}`, '--filter', 'label=com.docker.compose.service=postgres']).split(/\s+/)
  expect(containers).toHaveLength(1)
  const container = containers[0]!
  const [owned] = JSON.parse(run(['inspect', container])) as { Config: { Labels: Record<string, string> }; State: { Running: boolean }; Mounts: { Name?: string }[] }[]
  expect(owned!.Config.Labels['com.docker.compose.project']).toBe(project)
  expect(owned!.Config.Labels['com.docker.compose.service']).toBe('postgres')
  expect(owned!.State.Running).toBe(true)
  expect(owned!.Mounts.some(mount => mount.Name === `${project}_postgres-data`)).toBe(true)
  expect(run(['exec', container, 'psql', '-U', 'moeurl', '-d', 'moeurl', '-v', 'ON_ERROR_STOP=1', '-qAtc', `update session set created_at=clock_timestamp()-interval '5 minutes' where user_id='${userId}' returning user_id::text`])).toBe(userId)
}

/** Expires only a selected UUID in the isolated worker's recovery table. */
function expireOwnedRecoveryOperation(info: TestInfo, operationId: string) {
  const project: unknown = info.config.metadata.e2eComposeProjectNames[info.parallelIndex]
  if (info.config.metadata.e2eSkipDockerCompose || typeof project !== 'string' || !/^moeurl-e2e-[a-z0-9][a-z0-9_-]*$/.test(project) || !/^[a-f0-9-]{36}$/.test(operationId)) throw new Error('Expected an owned E2E recovery fixture')
  const run = (args: string[]) => execFileSync('docker', args, { encoding: 'utf8', timeout: 10_000 }).trim()
  const containers = run(['ps', '-q', '--filter', `label=com.docker.compose.project=${project}`, '--filter', 'label=com.docker.compose.service=postgres']).split(/\s+/)
  expect(containers).toHaveLength(1)
  const container = containers[0]!
  const [owned] = JSON.parse(run(['inspect', container])) as { Config: { Labels: Record<string, string> }; State: { Running: boolean }; Mounts: { Name?: string }[] }[]
  expect(owned!.Config.Labels['com.docker.compose.project']).toBe(project)
  expect(owned!.Config.Labels['com.docker.compose.service']).toBe('postgres')
  expect(owned!.State.Running).toBe(true)
  expect(owned!.Mounts.some(mount => mount.Name === `${project}_postgres-data`)).toBe(true)
  expect(run(['exec', container, 'psql', '-U', 'moeurl', '-d', 'moeurl', '-v', 'ON_ERROR_STOP=1', '-qAtc', `update oidc_unlink_recovery set created_at=clock_timestamp()-interval '6 minutes',expires_at=clock_timestamp()-interval '1 second' where operation_id='${operationId}' and state='pending' returning operation_id::text`])).toBe(operationId)
}

test('an IdP cancellation returns a friendly result and leaves the authoritative binding unchanged', async ({ page, scenario }) => {
  const account = await scenario.account(), provider = await scenario.provider()
  await login(page, account)
  await page.context().addCookies([{ name: 'moeurl_e2e_cancel', value: '1', domain: '127.0.0.1', path: '/authorize', httpOnly: true, sameSite: 'Lax', secure: true }])
  await begin(page, provider.key)
  const callback = page.waitForRequest(request => new URL(request.url()).pathname.endsWith('/link/callback'))
  await confirm(page)
  expect((await callback).headers()['x-moeurl-expected-user-id']).toBeUndefined()
  await expect(page).toHaveURL(/^[^?]+\/profile$/)
  await expect(panel(page)).toContainText('无法确认绑定结果')
  await expect(row(page, provider.key)).toContainText('未绑定')
  expect((await current(page)).id).toBe(account.id)
})

test('an old account start response cannot navigate or revoke the next account', async ({ page, scenario }) => {
  const account = await scenario.account(), other = await scenario.account(), provider = await scenario.provider()
  await login(page, account)
  let release!: () => void, arrived!: () => void, completed!: () => void
  const gate = new Promise<void>(resolve => { release = resolve })
  const ready = new Promise<void>(resolve => { arrived = resolve })
  const done = new Promise<void>(resolve => { completed = resolve })
  let authorizations = 0
  page.on('request', request => { if (request.url().startsWith(authorizationEndpoint)) authorizations += 1 })
  const pattern = `**/api/v1/account/oidc/${provider.key}/link/start`
  await page.route(pattern, async route => {
    const response = await route.fetch()
    expect(response.status()).toBe(200)
    expect((await response.json()).code).toBe(0)
    arrived()
    await gate
    try { await route.fulfill({ response }) } catch (error) {
      // Navigating away may cancel the old document's fetch before it can receive the response.
      if (!(error instanceof Error) || !/closed|handled|cancel|disposed/i.test(error.message)) throw error
    } finally { completed() }
  })
  try {
    await begin(page, provider.key); await confirm(page)
    await ready
    await page.getByRole('dialog').getByRole('button', { name: '取消', exact: true }).click()
    await page.getByRole('button', { name: '退出登录', exact: true }).click()
    await expect(page.getByLabel('账号', { exact: true })).toBeVisible()
    await login(page, other)
    release(); await done
    await expect(page.getByTestId('profile-page')).toBeVisible()
    expect((await current(page)).id).toBe(other.id)
    expect(authorizations).toBe(0)
    await expect(row(page, provider.key)).toContainText('未绑定')
  } finally { release(); await page.unroute(pattern) }
})

/** Uses the public form so the application creates a fresh login epoch. */
async function login(page: Page, account: { username: string }, rawPassword = password) {
  await page.goto('/login?redirect=/profile')
  await loginForm(page, account, rawPassword)
}
async function loginForm(page: Page, account: { username: string }, rawPassword = password) {
  await page.getByLabel(/^(账号|Username)$/, { exact: true }).fill(account.username)
  await page.getByLabel(/^(密码|Password)$/, { exact: true }).fill(rawPassword)
  await page.getByRole('button', { name: /^(登录|Sign in)$/, exact: true }).click()
  await expect(page).toHaveURL(/\/profile$/)
  await expect(page.getByTestId('profile-page')).toBeVisible()
}
/** Starts at the row action and waits for the confirmation. */
async function begin(page: Page, key: string) {
  await row(page, key).getByRole('button', { name: /^(绑定|Link)$/, exact: true }).click()
  await expect(page.getByRole('dialog')).toBeVisible()
}
async function beginUnlink(page: Page, key: string) {
  await row(page, key).getByRole('button', { name: /^(解绑|Unlink)$/, exact: true }).click()
  await expect(page.getByRole('dialog')).toBeVisible()
}
/** Submits the original password through the visible form. */
async function confirm(page: Page, rawPassword = password, options: { noWaitAfter?: boolean } = {}) {
  await page.getByRole('dialog').getByLabel(/^(当前密码|Current password)$/, { exact: true }).fill(rawPassword)
  await page.getByRole('dialog').getByRole('button', { name: /^(验证并继续|Verify and continue)$/, exact: true }).click(options)
}
/** Reads the authoritative account through the active browser session. */
async function current(page: Page) { return (await get<{ user: Account }>(page.request, '/api/v1/auth/me')).user }
/** Removes the authenticated session before the next normal login. */
async function logout(page: Page) { await post(page.request, '/api/v1/auth/logout', {}); await page.goto('/login') }
/** Keeps only fields accepted by the strict provider update contract. */
function providerInput(provider: Provider) {
  return { id: provider.id, displayName: provider.displayName, issuerUrl: provider.issuerUrl, clientId: provider.clientId, clientSecret: { mode: 'preserve' }, allowedEmailDomains: provider.allowedEmailDomains, enabled: provider.enabled, groupMapping: provider.groupMapping, expectedUpdatedAt: provider.updatedAt }
}
/** Requires business success from a real administrative or account action. */
async function post<T = unknown>(api: APIRequestContext, path: string, data: unknown): Promise<T> {
  const response = await api.post(path, { data })
  expect(response.status()).toBe(200)
  const payload = await response.json() as { code: number; data: T }
  expect(payload.code).toBe(0)
  return payload.data
}
/** Reads real data and checks the business envelope. */
async function get<T>(api: APIRequestContext, path: string): Promise<T> {
  const response = await api.get(path)
  expect(response.status()).toBe(200)
  const payload = await response.json() as { code: number; data: T }
  expect(payload.code).toBe(0)
  return payload.data
}
/** Retains selected layout images after the disposable runtime is removed. */
async function screenshot(page: Page, info: TestInfo, name: string) {
  await page.screenshot({ path: info.outputPath(`${name}.png`), animations: 'disabled' })
}

for (const width of [1440, 390]) {
  test('a cancelled start receives a real expired-session 401 and retires its current identity ' + width, async ({ page, scenario }) => {
    const account = await scenario.account(), provider = await scenario.provider()
    await page.setViewportSize({ width, height: 900 })
    await login(page, account)
    let release!: () => void, arrived!: () => void
    const gate = new Promise<void>(resolve => { release = resolve })
    const ready = new Promise<void>(resolve => { arrived = resolve })
    const pattern = '**/api/v1/account/oidc/' + provider.key + '/link/start'
    await page.route(pattern, async route => { arrived(); await gate; await route.continue() })
    try {
      await begin(page, provider.key); await confirm(page)
      await ready
      await page.getByRole('dialog').getByRole('button', { name: '取消', exact: true }).click()
      await expect(page.getByRole('dialog')).toHaveCount(0)
      await post(scenario.admin, '/api/v1/admin/user/update', { id: account.id, nickname: account.nickname, status: 'disabled' })
      const response = page.waitForResponse(value => new URL(value.url()).pathname.endsWith('/link/start'))
      release()
      expect((await response).status()).toBe(401)
      await expect(page).toHaveURL(url => url.pathname === '/login' && url.searchParams.get('redirect') === '/profile')
      await expect(page.getByLabel('账号', { exact: true })).toBeVisible()
      await expect(page.getByTestId('profile-page')).toHaveCount(0)
    } finally { release(); await page.unroute(pattern) }
  })
}
