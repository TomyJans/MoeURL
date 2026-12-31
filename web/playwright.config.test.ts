import { afterEach, describe, expect, it, vi } from 'vitest'

import { detectFallbackBrowserChannel, shouldSkipDockerCompose } from './playwright.config'

afterEach(() => {
  vi.unstubAllEnvs()
  vi.resetModules()
})

describe('detectFallbackBrowserChannel', () => {
  const bundledChromium = 'bundled/chromium'

  it('uses bundled Chromium when Playwright has already provisioned it', () => {
    expect(detectFallbackBrowserChannel((path) => path === bundledChromium, bundledChromium)).toBeUndefined()
  })

  it('falls back to system Chrome on Linux when bundled Chromium is unavailable', () => {
    expect(detectFallbackBrowserChannel((path) => path === '/usr/bin/google-chrome-stable', bundledChromium)).toBe('chrome')
  })

  it('falls back to system Edge on macOS when bundled Chromium is unavailable', () => {
    expect(
      detectFallbackBrowserChannel(
        (path) => path === '/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge',
        bundledChromium,
      ),
    ).toBe('msedge')
  })

  it('keeps Playwright defaults when no known system browser is found', () => {
    expect(detectFallbackBrowserChannel(() => false, bundledChromium)).toBeUndefined()
  })
})

describe('shouldSkipDockerCompose', () => {
  it('configures a deterministic trusted country fixture only for the disposable Compose backend', async () => {
    vi.stubEnv('MOEURL_E2E_SKIP_DOCKER', undefined)
    vi.stubEnv('MOEURL_ANALYTICS_COUNTRY_HEADER', undefined)
    vi.resetModules()

    const { default: config } = await import('./playwright.config')

    expect(config.webServer).toMatchObject({
      env: { MOEURL_ANALYTICS_COUNTRY_HEADER: 'X-MoeURL-E2E-Country' },
    })
    expect(process.env.MOEURL_ANALYTICS_COUNTRY_HEADER).toBeUndefined()
  })

  it('uses Docker Compose by default', () => {
    vi.stubEnv('MOEURL_E2E_SKIP_DOCKER', undefined)

    expect(shouldSkipDockerCompose()).toBe(false)
  })

  it('skips Docker Compose for local server mode', () => {
    expect(shouldSkipDockerCompose('1')).toBe(true)
    expect(shouldSkipDockerCompose(' TRUE ')).toBe(true)
    expect(shouldSkipDockerCompose('true')).toBe(true)
    expect(shouldSkipDockerCompose(' True ')).toBe(true)
  })

  it('does not skip Docker Compose for other values', () => {
    expect(shouldSkipDockerCompose('0')).toBe(false)
    expect(shouldSkipDockerCompose('false')).toBe(false)
  })

  it('waits for an existing backend health check when Docker Compose is skipped', async () => {
    vi.stubEnv('MOEURL_E2E_SKIP_DOCKER', '1')
    vi.stubEnv('MOEURL_E2E_PORT', '8080')
    vi.resetModules()

    const { default: config } = await import('./playwright.config')

    expect(config.webServer).toMatchObject({
      command: expect.stringContaining('node -e'),
      reuseExistingServer: true,
      timeout: 15_000,
      url: 'http://127.0.0.1:8080/api/v1/health',
    })
  })
})

describe('OIDC E2E port configuration', () => {
  it.each(['', '0', 'not-a-port', '1.5', '65536', ' 19000 '])('rejects invalid port %j', async (value) => {
    vi.stubEnv('MOEURL_E2E_OIDC_PORT', value)
    vi.resetModules()

    await expect(import('./e2e/support')).rejects.toThrow(/MOEURL_E2E_OIDC_PORT/)
  })

  it.each([
    ['7080', '1'], ['7077', '4'], ['8080', '1'], ['8077', '4'],
  ])('rejects HTTP or HTTPS listeners overlapping internal port 8080 for %s/%s', async (oidcPort, workers) => {
    vi.stubEnv('MOEURL_E2E_PORT', '18080')
    vi.stubEnv('MOEURL_E2E_OIDC_PORT', oidcPort)
    vi.stubEnv('MOEURL_E2E_WORKERS', workers)
    vi.resetModules()

    await expect(import('./playwright.config')).rejects.toThrow(/E2E OIDC listeners.*8080/)
  })

  it.each(['7076', '7081', '8076', '8081'])('accepts OIDC listener ranges adjacent to internal port 8080 at %s', async (oidcPort) => {
    vi.stubEnv('MOEURL_E2E_PORT', '18080')
    vi.stubEnv('MOEURL_E2E_OIDC_PORT', oidcPort)
    vi.stubEnv('MOEURL_E2E_WORKERS', '4')
    vi.resetModules()

    const { default: config } = await import('./playwright.config')
    expect(config.webServer).toHaveLength(4)
  })

  it('keeps the default host application port valid with four isolated OIDC listeners', async () => {
    vi.stubEnv('MOEURL_E2E_PORT', '8080')
    vi.stubEnv('MOEURL_E2E_OIDC_PORT', '19000')
    vi.stubEnv('MOEURL_E2E_WORKERS', '4')
    vi.resetModules()

    const { default: config } = await import('./playwright.config')
    expect(config.webServer).toHaveLength(4)
    expect((config.webServer as Array<{ env: Record<string, string> }>)[0]!.env).toMatchObject({
      MOEURL_HTTP_PORT: '8080', MOEURL_E2E_OIDC_PORT: '19000', MOEURL_E2E_OIDC_HTTPS_PORT: '20000',
    })
  })

  it('shares validated HTTP and HTTPS ports with the Playwright Compose environment', async () => {
    vi.stubEnv('MOEURL_E2E_OIDC_PORT', '64535')
    vi.resetModules()

    const support = await import('./e2e/support')
    const { default: config } = await import('./playwright.config')
    const webServer = config.webServer as { env?: Record<string, string> }

    expect(support.parseE2EOIDCPort('65535')).toBe('65535')
    expect(support.e2eOIDCPort).toBe('64535')
    expect(webServer.env?.MOEURL_E2E_OIDC_PORT).toBe(support.e2eOIDCPort)
    expect(webServer.env?.MOEURL_E2E_OIDC_HTTPS_PORT).toBe('65535')
  })
})

describe('parallel E2E environments', () => {
  it('builds each local provider image before starting its isolated Compose service', async () => {
    vi.stubEnv('MOEURL_E2E_WORKERS', '4')
    vi.stubEnv('MOEURL_E2E_PORT', '18080')
    vi.stubEnv('MOEURL_E2E_OIDC_PORT', '19100')
    vi.stubEnv('MOEURL_E2E_COMPOSE_PROJECT', 'moeurl-e2e-copy-run')
    vi.stubEnv('MOEURL_E2E_SKIP_DOCKER', '0')
    vi.stubEnv('MOEURL_E2E_APP_IMAGE', 'moeurl-e2e:ci')
    vi.stubEnv('MOEURL_E2E_OIDC_IMAGE', undefined)
    vi.resetModules()
    const { default: config } = await import('./playwright.config')
    const servers = config.webServer as Array<{ command: string; env: Record<string, string> }>
    expect(servers).toHaveLength(4)
    for (const [index, server] of servers.entries()) {
      expect(server.command).toBe('node web/scripts/e2e-compose-start.mjs')
      expect(server.env.MOEURL_E2E_COMPOSE_PROJECT).toBe(`moeurl-e2e-copy-run-w${index}`)
      expect(server.env.MOEURL_E2E_OIDC_IMAGE).toBe(`moeurl-e2e-copy-run-w${index}-oidc-test`)
      expect(server.env.MOEURL_E2E_BUILD_OIDC).toBe('1')
    }
  })

  it('preserves a prebuilt OIDC image tag for every worker', async () => {
    vi.stubEnv('MOEURL_E2E_WORKERS', '4')
    vi.stubEnv('MOEURL_E2E_PORT', '18080')
    vi.stubEnv('MOEURL_E2E_OIDC_PORT', '19100')
    vi.stubEnv('MOEURL_E2E_COMPOSE_PROJECT', 'moeurl-e2e-ci-run')
    vi.stubEnv('MOEURL_E2E_SKIP_DOCKER', '0')
    vi.stubEnv('MOEURL_E2E_APP_IMAGE', 'moeurl-e2e:ci')
    vi.stubEnv('MOEURL_E2E_OIDC_IMAGE', 'moeurl-e2e-oidc:ci')
    vi.resetModules()

    const { default: config } = await import('./playwright.config')
    const servers = config.webServer as Array<{ env: Record<string, string> }>

    expect(servers).toHaveLength(4)
    expect(servers.map((server) => ({
      image: server.env.MOEURL_E2E_OIDC_IMAGE,
      build: server.env.MOEURL_E2E_BUILD_OIDC,
    }))).toEqual(
      Array(4).fill({ image: 'moeurl-e2e-oidc:ci', build: '0' }),
    )
  })

  it('keeps worker URLs, Compose projects and database probes aligned after a restart', async () => {
    vi.stubEnv('MOEURL_E2E_WORKERS', '4')
    vi.stubEnv('MOEURL_E2E_PORT', '18080')
    vi.stubEnv('MOEURL_E2E_OIDC_PORT', '19100')
    vi.stubEnv('MOEURL_E2E_COMPOSE_PROJECT', 'moeurl-e2e-run')
    vi.stubEnv('MOEURL_E2E_SKIP_DOCKER', '0')
    vi.stubEnv('MOEURL_E2E_APP_IMAGE', 'moeurl-e2e:ci')
    vi.stubEnv('TEST_PARALLEL_INDEX', '2')
    vi.stubEnv('TEST_WORKER_INDEX', '7')
    vi.resetModules()
    const { default: config } = await import('./playwright.config')
    const support = await import('./e2e/support')
    expect(config.workers).toBe(4)
    expect(config.use?.baseURL).toBe('http://127.0.0.1:18082')
    expect(support.e2eHost).toBe('127.0.0.1:18082')
    expect(support.e2eOIDCPort).toBe('19102')
    expect(config.webServer).toHaveLength(4)
    for (const i of [0, 1, 2, 3]) {
      const project = 'moeurl-e2e-run-w' + i
      expect(config.metadata?.e2eComposeProjectNames[i]).toBe(project)
      expect((config.webServer as unknown[])[i]).toMatchObject({
        url: 'http://127.0.0.1:' + (18080 + i) + '/api/v1/health',
        env: {
          MOEURL_E2E_COMPOSE_PROJECT: project,
          MOEURL_PUBLIC_BASE_URL: 'http://127.0.0.1:' + (18080 + i),
          MOEURL_E2E_OIDC_PORT: String(19100 + i),
          MOEURL_E2E_OIDC_HTTPS_PORT: String(20100 + i),
        },
      })
    }
  })

  it.each([
    ['MOEURL_E2E_PORT', '65533'], ['MOEURL_E2E_OIDC_PORT', '65535'],
    ['MOEURL_E2E_PORT', '18998'], ['MOEURL_E2E_PORT', '20000'], ['TEST_PARALLEL_INDEX', '4'], ['MOEURL_E2E_WORKERS', '0'],
  ])('rejects unsafe parallel settings for %s=%s', async (key, value) => {
    vi.stubEnv('MOEURL_E2E_WORKERS', '4')
    vi.stubEnv('MOEURL_E2E_OIDC_PORT', '19000')
    vi.stubEnv(key, value)
    vi.resetModules()
    await expect(import('./playwright.config')).rejects.toThrow(/E2E/)
  })

  it('attempts every isolated cleanup even if one project fails', async () => {
    const { cleanupE2EProjects } = await import('./e2e/compose-teardown')
    const run = vi.fn().mockImplementationOnce(() => { throw new Error('down failed') })
    const projects = ['moeurl-e2e-run-w0', 'moeurl-e2e-run-w1']
    expect(() => cleanupE2EProjects(projects, false, run)).toThrow(/cleanup/)
    expect(run.mock.calls.map(([, args]) => args[2])).toEqual(projects)
  })
})
