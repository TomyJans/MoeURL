import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import test from 'node:test'

import { startE2ECompose } from './e2e-compose-start.mjs'

/** Captures real startup calls while keeping the regression independent from Docker availability. */
function captureStarts(appImage, oidcImage) {
  const calls = []
  for (let index = 0; index < 4; index += 1) {
    const env = {
      MOEURL_E2E_COMPOSE_PROJECT: `moeurl-e2e-copy-run-w${index}`,
      MOEURL_E2E_OIDC_IMAGE: oidcImage || `moeurl-e2e-copy-run-w${index}-oidc-test`,
      MOEURL_E2E_BUILD_OIDC: oidcImage ? '0' : '1',
      ...(appImage ? { MOEURL_E2E_APP_IMAGE: appImage } : {}),
    }
    startE2ECompose(env, (command, args, options) => calls.push({ command, args, options }))
  }
  return calls
}

test('prebuilt application and provider images start all services without builds', () => {
  const calls = captureStarts('moeurl-e2e:ci', 'moeurl-e2e-oidc:ci')
  assert.equal(calls.filter(({ args }) => args.at(-2) === 'build' && args.at(-1) === 'oidc-test').length, 0)
  assert.equal(calls.filter(({ args }) => args.at(-2) === 'build' && args.at(-1) === 'app').length, 0)
  assert.deepEqual(calls.slice(0, 2).map(({ args }) => args.slice(-2)), [['down', '-v'], ['up', '--no-build']])
  assert.deepEqual(calls.filter(({ args }) => args.at(-2) === 'up').map(({ args }) => args[2]), [0, 1, 2, 3].map(index => `moeurl-e2e-copy-run-w${index}`))
  assert.ok(calls.every(({ command, options }) => command === 'docker' && options.env.MOEURL_E2E_OIDC_IMAGE === 'moeurl-e2e-oidc:ci'))
})

test('each local service completes its unique provider and application builds before up', () => {
  const calls = captureStarts()
  assert.equal(calls.filter(({ args }) => args.at(-2) === 'build' && args.at(-1) === 'oidc-test').length, 4)
  assert.equal(calls.filter(({ args }) => args.at(-2) === 'build' && args.at(-1) === 'app').length, 4)
  assert.equal(calls.filter(({ args }) => args.at(-2) === 'down').length, 4)
  for (let index = 0; index < 4; index += 1) {
    const ownCalls = calls.filter(({ args }) => args[2] === `moeurl-e2e-copy-run-w${index}`)
    assert.deepEqual(ownCalls.map(({ args }) => args.slice(-2)), [['down', '-v'], ['build', 'oidc-test'], ['build', 'app'], ['up', '--no-build']])
    assert.ok(ownCalls.every(({ options }) => options.env.MOEURL_E2E_OIDC_IMAGE === `moeurl-e2e-copy-run-w${index}-oidc-test`))
  }
})

test('fixture build failure propagates before starting a service', () => {
  const calls = []
  const failure = new Error('fixture build failed')
  assert.throws(() => startE2ECompose({ MOEURL_E2E_COMPOSE_PROJECT: 'moeurl-e2e-failure', MOEURL_E2E_BUILD_OIDC: '1', MOEURL_E2E_APP_IMAGE: 'prebuilt' }, (_, args) => {
    calls.push(args)
    if (args.at(-2) === 'build') throw failure
  }), error => error === failure)
  assert.deepEqual(calls.map(args => args.slice(-2)), [['down', '-v'], ['build', 'oidc-test']])
})

test('cleanup failure propagates before building or starting any service', () => {
  let calls = 0
  const failure = new Error('cleanup failed')
  assert.throws(() => startE2ECompose({ MOEURL_E2E_COMPOSE_PROJECT: 'moeurl-e2e-failure' }, () => { calls += 1; throw failure }), error => error === failure)
  assert.equal(calls, 1)
})

test('an invalid project cannot reach destructive Compose cleanup', () => {
  let called = false
  assert.throws(() => startE2ECompose({ MOEURL_E2E_COMPOSE_PROJECT: 'production' }, () => { called = true }), /isolated/)
  assert.equal(called, false)
})

test('fixture build contains the original four assets without host file mounts', async () => {
  const compose = await readFile(new URL('../../docker-compose.e2e.yml', import.meta.url), 'utf8')
  const dockerfile = await readFile(new URL('../e2e/Dockerfile.oidc', import.meta.url), 'utf8')
  assert.match(compose, /MOEURL_E2E_OIDC_IMAGE/)
  assert.match(compose, /context: \.\/web\/e2e/)
  assert.doesNotMatch(compose, /volumes:/)
  assert.match(dockerfile, /FROM node:26-alpine/)
  assert.match(dockerfile, /COPY oidc-provider\.mjs oidc-client-auth\.mjs \.\//)
  assert.match(dockerfile, /COPY certs\/oidc-test-key\.pem certs\/oidc-test-cert\.pem \.\/certs\//)
})
