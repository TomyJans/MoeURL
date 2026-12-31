import { expect } from '@playwright/test'
import type { Page, TestInfo } from '@playwright/test'

const workerCount = process.env.MOEURL_E2E_WORKERS ?? '1'
if (!/^[1-4]$/.test(workerCount)) throw new Error('MOEURL_E2E_WORKERS must be between 1 and 4')

const appPort = process.env.MOEURL_E2E_PORT ?? '8080'
const oidcPort = Number(parseE2EOIDCPort(process.env.MOEURL_E2E_OIDC_PORT))
if (!/^\d+$/.test(appPort) || Number(appPort) < 1 || Math.max(Number(appPort), oidcPort + 1000) + Number(workerCount) > 65_536) {
  throw new Error('E2E application and OIDC ports must stay between 1 and 65535')
}
if (Math.abs(Number(appPort) - oidcPort) < Number(workerCount) || Math.abs(Number(appPort) - oidcPort - 1000) < Number(workerCount)) {
  throw new Error('E2E application and OIDC port ranges overlap')
}

for (const firstPort of [oidcPort, oidcPort + 1000]) {
  if (firstPort <= 8080 && firstPort + Number(workerCount) > 8080) {
    throw new Error('E2E OIDC listeners must not overlap the internal application listener on port 8080')
  }
}

export const e2eEnvironments = Array.from({ length: Number(workerCount) }, (_, index) => {
  const port = String(Number(appPort) + index)
  const host = `127.0.0.1:${port}`
  return { port, host, baseURL: `http://${host}`, oidcPort: String(oidcPort + index) }
})

// Playwright preserves the parallel slot when replacing a failed worker.
const current = e2eEnvironments[Number(process.env.TEST_PARALLEL_INDEX ?? '0')]
if (!current) throw new Error('No isolated E2E environment for this worker. Check MOEURL_E2E_WORKERS.')
export const { port: e2ePort, host: e2eHost, oidcPort: e2eOIDCPort } = current
export const e2eAdminUsername = process.env.MOEURL_E2E_ADMIN_USERNAME ?? 'admin'
export const e2eAdminPassword = process.env.MOEURL_E2E_ADMIN_PASSWORD ?? 'admin-password'

/** Interprets the same local fallback flag values as the Playwright configuration. */
export function shouldSkipDockerCompose(envValue = process.env.MOEURL_E2E_SKIP_DOCKER): boolean {
  const normalized = envValue?.trim().toLowerCase()
  return normalized === '1' || normalized === 'true'
}

/** Parses the isolated test provider port without accepting partial or ambiguous numeric values. */
export function parseE2EOIDCPort(value: string | undefined): string {
  const raw = value ?? '19000'
  if (!/^[0-9]+$/.test(raw)) {
    throw new Error('MOEURL_E2E_OIDC_PORT must be a decimal port between 1 and 65535')
  }
  const port = Number(raw)
  if (!Number.isSafeInteger(port) || port < 1 || port > 65_535) {
    throw new Error('MOEURL_E2E_OIDC_PORT must be a decimal port between 1 and 65535')
  }
  return String(port)
}

/** Reports whether JSON serialization contains the escaped representation of a secret. */
export function serializedPayloadIncludesSecret(payload: unknown, secret: string): boolean {
  const serializedSecret = JSON.stringify(secret).slice(1, -1)
  return JSON.stringify(payload).includes(serializedSecret)
}

/** Escapes user-controlled text before embedding it in an E2E regular expression. */
export function escapeRegExp(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

/** Finds a short link by slug through the authenticated list API. */
export async function findShortLink(page: Page, slug: string) {
  const pageSize = 100
  const maxPages = 1_000
  for (let pageNumber = 1; pageNumber <= maxPages; pageNumber += 1) {
    const response = await page.request.get(`/api/v1/short-link/list?page=${pageNumber}&pageSize=${pageSize}`)
    await expect(response).toBeOK()
    const payload = await response.json() as {
      code: number
      data: { items: Array<{ id: string; passwordEnabled: boolean; slug: string }> }
      meta: { page: number; pageSize: number; total: number }
    }
    expect(payload.code).toBe(0)
    const link = payload.data.items.find((item) => item.slug === slug)
    if (link) {
      return link
    }
    if (payload.data.items.length === 0) {
      return undefined
    }
    if (pageNumber * pageSize >= payload.meta.total) {
      return undefined
    }
  }
  return undefined
}

/** Reads the successful-redirect count for a short link. */
export async function readVisitCount(page: Page, id: string) {
  const response = await page.request.get(`/api/v1/short-link/statistics?id=${encodeURIComponent(id)}`)
  await expect(response).toBeOK()
  const payload = await response.json() as {
    code: number
    data: { stats: { visitCount: number } }
  }
  expect(payload.code).toBe(0)
  return payload.data.stats.visitCount
}

/** Verifies that the password form remains usable within the active viewport. */
export async function expectPasswordLayout(page: Page) {
  await expectNoHorizontalOverflow(page)
  const [stateBox, passwordBox, actionsBox] = await Promise.all([
    page.locator('.redirect-page__state').boundingBox(),
    page.locator('.redirect-page__password').boundingBox(),
    page.locator('.redirect-page__actions').boundingBox(),
  ])
  expect(stateBox).not.toBeNull()
  expect(passwordBox).not.toBeNull()
  expect(actionsBox).not.toBeNull()
  const viewport = page.viewportSize()
  expect(viewport).not.toBeNull()
  if (!stateBox || !passwordBox || !actionsBox || !viewport) {
    return
  }
  expect(stateBox.x).toBeGreaterThanOrEqual(0)
  expect(stateBox.x + stateBox.width).toBeLessThanOrEqual(viewport.width)
  expect(passwordBox.y + passwordBox.height).toBeLessThanOrEqual(actionsBox.y + 1)
}

/** Waits for responsive layout and overlay transitions to settle without document overflow. */
export async function expectNoHorizontalOverflow(page: Page) {
  await expect.poll(() => page.evaluate(() =>
    document.documentElement.scrollWidth - document.documentElement.clientWidth,
  )).toBeLessThanOrEqual(0)
}

/** Attaches the current page image to the Playwright report. */
export async function attachScreenshot(testInfo: TestInfo, name: string, page: Page) {
  await testInfo.attach(name, {
    body: await page.screenshot(),
    contentType: 'image/png',
  })
}
