import { Buffer } from 'node:buffer'
import { createHash, generateKeyPairSync, randomBytes, sign } from 'node:crypto'
import { createServer } from 'node:http'
import { createServer as createHTTPSServer } from 'node:https'
import { readFileSync } from 'node:fs'
import process from 'node:process'
import { URLSearchParams } from 'node:url'

import { clientCredentials } from './oidc-client-auth.mjs'

const port = Number.parseInt(process.env.OIDC_PORT ?? '19000', 10)
const httpsPort = Number(process.env.OIDC_HTTPS_PORT ?? port + 1000)
if (!Number.isInteger(httpsPort) || httpsPort < 1 || httpsPort > 65535 || httpsPort === port) throw new Error('Invalid isolated OIDC HTTPS port')
const issuer = `http://127.0.0.1:${port}`
const authorizationEndpoint = `https://127.0.0.1:${httpsPort}/authorize`
const clientSecret = 'e2e-client-secret'
const keyID = 'moeurl-e2e-key'
const { privateKey, publicKey } = generateKeyPairSync('rsa', { modulusLength: 2048 })
const publicJWK = publicKey.export({ format: 'jwk' })
const codes = new Map()

const identities = {
  'moeurl-allowed': { sub: 'allowed-subject', email: 'person@example.com', email_verified: true, name: 'OIDC Person' },
  'moeurl-denied': { sub: 'denied-subject', email: 'person@outside.test', email_verified: true, name: 'Denied Person' },
  'moeurl-group-mapped': { sub: 'group-mapped-subject', email: 'group-mapped@example.com', email_verified: true, name: 'Mapped OIDC Person', groups: ['e2e-support', 'unmapped-value', 'e2e-support'] },
}

async function handle(request, response) {
  const url = new URL(request.url ?? '/', issuer)
  if (request.method === 'GET' && url.pathname === '/.well-known/openid-configuration') {
    return json(response, 200, {
      issuer,
      authorization_endpoint: authorizationEndpoint,
      token_endpoint: `${issuer}/token`,
      jwks_uri: `${issuer}/jwks`,
      response_types_supported: ['code'],
      subject_types_supported: ['public'],
      id_token_signing_alg_values_supported: ['RS256'],
      code_challenge_methods_supported: ['S256'],
      token_endpoint_auth_methods_supported: ['client_secret_basic'],
    })
  }
  if (request.method === 'GET' && url.pathname === '/jwks') {
    return json(response, 200, { keys: [{ ...publicJWK, alg: 'RS256', kid: keyID, use: 'sig' }] })
  }
  if (request.method === 'GET' && url.pathname === '/authorize') {
    const clientID = url.searchParams.get('client_id') ?? ''
    const redirectURI = url.searchParams.get('redirect_uri') ?? ''
    const state = url.searchParams.get('state') ?? ''
    const nonce = url.searchParams.get('nonce') ?? ''
    const codeChallenge = url.searchParams.get('code_challenge') ?? ''
    if (!identities[clientID] || !redirectURI || !state || !nonce || !codeChallenge || !url.searchParams.get('scope')?.split(/\s+/).includes('openid') || url.searchParams.get('response_type') !== 'code' || url.searchParams.get('code_challenge_method') !== 'S256') {
      return json(response, 400, { error: 'invalid_request' })
    }
    const identity = { ...identities[clientID] }
    if (request.headers.cookie?.split(/;\s*/).includes('moeurl_e2e_cancel=1')) {
      const callback = new URL(redirectURI)
      callback.searchParams.set('state', state)
      callback.searchParams.set('error', 'access_denied')
      response.writeHead(302, { location: callback.toString(), 'cache-control': 'no-store' })
      return response.end()
    }
    if (clientID === 'moeurl-group-mapped') {
      const groupClaim = request.headers.cookie?.split(/;\s*/).find(cookie => cookie.startsWith('moeurl_e2e_group_claim='))?.split('=')[1]
      if (groupClaim === 'unknown') identity.groups = ['unmapped-value']
      if (groupClaim === 'missing') delete identity.groups
    }
    const code = randomBytes(24).toString('base64url')
    codes.set(code, { clientID, codeChallenge, identity, nonce, redirectURI, expiresAt: Date.now() + 60_000 })
    const callback = new URL(redirectURI)
    callback.searchParams.set('code', code)
    callback.searchParams.set('state', state)
    response.writeHead(302, { location: callback.toString(), 'cache-control': 'no-store' })
    return response.end()
  }
  if (request.method === 'POST' && url.pathname === '/token') {
    const body = new URLSearchParams(await readBody(request))
    const code = body.get('code') ?? ''
    const attempt = codes.get(code)
    const credentials = clientCredentials(request)
    const verifier = body.get('code_verifier') ?? ''
    const challenge = createHash('sha256').update(verifier).digest('base64url')
    if (!attempt || attempt.expiresAt <= Date.now() || body.get('grant_type') !== 'authorization_code' || credentials.secret !== clientSecret || credentials.id !== attempt.clientID || body.get('redirect_uri') !== attempt.redirectURI || challenge !== attempt.codeChallenge) {
      return json(response, 400, { error: 'invalid_grant' })
    }
    codes.delete(code)
    const now = Math.floor(Date.now() / 1000)
    const idToken = jwt({
      iss: issuer,
      aud: attempt.clientID,
      exp: now + 300,
      iat: now,
      nonce: attempt.nonce,
      ...attempt.identity,
    })
    return json(response, 200, { access_token: 'opaque-e2e-token', token_type: 'Bearer', expires_in: 300, id_token: idToken })
  }
  return json(response, 404, { error: 'not_found' })
}

const httpServer = createServer(handle)
const httpsServer = createHTTPSServer({
  key: readFileSync(new URL('./certs/oidc-test-key.pem', import.meta.url)),
  cert: readFileSync(new URL('./certs/oidc-test-cert.pem', import.meta.url)),
}, handle)
function closeListeners() {
  httpServer.closeAllConnections()
  httpsServer.closeAllConnections()
  httpServer.close()
  httpsServer.close()
}
for (const server of [httpServer, httpsServer]) server.once('error', () => {
  process.stderr.write('OIDC fixture listener failed\n')
  process.exitCode = 1
  closeListeners()
})
httpServer.listen(port, '0.0.0.0')
httpsServer.listen(httpsPort, '0.0.0.0')
for (const signal of ['SIGINT', 'SIGTERM']) process.once(signal, closeListeners)

function jwt(payload) {
  const header = Buffer.from(JSON.stringify({ alg: 'RS256', kid: keyID, typ: 'JWT' })).toString('base64url')
  const claims = Buffer.from(JSON.stringify(payload)).toString('base64url')
  const signingInput = `${header}.${claims}`
  const signature = sign('RSA-SHA256', Buffer.from(signingInput), privateKey).toString('base64url')
  return `${signingInput}.${signature}`
}

function json(response, status, value) {
  response.writeHead(status, { 'content-type': 'application/json', 'cache-control': 'no-store' })
  response.end(JSON.stringify(value))
}

async function readBody(request) {
  const chunks = []
  for await (const chunk of request) chunks.push(chunk)
  return Buffer.concat(chunks).toString('utf8')
}
