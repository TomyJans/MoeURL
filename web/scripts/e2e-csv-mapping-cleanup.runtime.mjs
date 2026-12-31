import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import process from 'node:process'
import test from 'node:test'
import vm from 'node:vm'
import { expect } from '@playwright/test'
import ts from 'typescript'

// Locate the actual fixture structurally so the probe also covers its caller and final AggregateError.
const filename = new URL('../e2e/v0.99.0-csv-mapping-preference.spec.ts', import.meta.url)
const source = ts.createSourceFile(filename.pathname, await readFile(filename, 'utf8'), ts.ScriptTarget.Latest, true, ts.ScriptKind.TS)
const declaration = source.statements.filter(ts.isVariableStatement).flatMap(statement => [...statement.declarationList.declarations]).find(item => item.name.getText(source) === 'test')
assert.ok(declaration && ts.isCallExpression(declaration.initializer))
const fixtures = declaration.initializer.arguments[0]
assert.ok(fixtures && ts.isObjectLiteralExpression(fixtures))
const scenario = fixtures.properties.find(item => ts.isPropertyAssignment(item) && item.name.getText(source) === 'scenario')
assert.ok(scenario && ts.isPropertyAssignment(scenario) && ts.isArrayLiteralExpression(scenario.initializer))
const fixture = scenario.initializer.elements[0]
assert.ok(fixture && ts.isArrowFunction(fixture))
const helpers = ['post', 'links'].map(name => {
  const helper = source.statements.find(item => ts.isFunctionDeclaration(item) && item.name?.text === name)
  assert.ok(helper, `Missing fixture helper ${name}`)
  return helper.getText(source)
})
const code = ts.transpileModule(helpers.join(String.fromCharCode(10)) + String.fromCharCode(10) + '(' + fixture.getText(source) + ')', { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.None } }).outputText

for (const failure of ['success', 'none', 'login', 'list', 'delete', 'nonempty', 'disable', 'unroute', 'close', 'context']) {
  test(`CSV mapping fixture independently disables owned accounts after ${failure}`, async () => {
    const primary = new Error('Controlled scenario failure')
    const cleanup = new Error('Controlled cleanup failure')
    const disableFailure = new Error('Controlled disable failure')
    const events = [], users = [], contexts = []
    let cleaning = false
    const reply = data => ({ status: () => 200, json: async () => ({ code: 0, data }) })
    const manager = { post: async (path, { data }) => {
      if (path === '/api/v1/admin/user/create') {
        const user = { id: `user-${users.length}`, username: data.username }
        users.push(user)
        return reply({ user })
      }
      if (path === '/api/v1/admin/short-link/delete') {
        events.push(`delete:${data.id}`)
        if (failure === 'delete' && data.id === 'link-0') throw cleanup
      }
      if (path === '/api/v1/admin/user/update') {
        assert.equal(data.status, 'disabled')
        events.push(`disable:${data.id}`)
        if (data.id === 'user-0' && (failure === 'disable' || failure === 'login')) throw disableFailure
      }
      return reply({})
    } }
    const browser = {
      version: () => 'controlled',
      newContext: async () => {
        if (failure === 'context' && contexts.length === 1) throw cleanup
        const index = contexts.length
        let reads = 0
        const request = {
          post: async () => {
            if (cleaning) {
              events.push(`login:${index}`)
              if (failure === 'login' && index === 0) throw cleanup
            }
            return reply({})
          },
          get: async () => {
            events.push(`list:${index}`)
            if (failure === 'list' && index === 0) throw cleanup
            return reply({ items: reads++ === 0 || (failure === 'nonempty' && index === 0) ? [{ id: `link-${index}` }] : [] })
          },
        }
        const pages = []
        const context = {
          request, addInitScript: async () => {}, pages: () => pages,
          newPage: async () => {
            const page = { unrouteAll: async () => {
              if (failure === 'unroute' && index === 0 && page === pages[0]) throw cleanup
            } }
            pages.push(page)
            return page
          },
          close: async () => { events.push(`close:${index}`); if (failure === 'close' && index === 0) throw cleanup },
        }
        contexts.push(context)
        return context
      },
    }
    const run = vm.runInNewContext(code, { expect, process, AggregateError, WeakSet, password: 'controlled', touch: new WeakSet(), randomBytes: () => ({ toString: () => 'controlled' }), e2eAdminUsername: 'admin', e2eAdminPassword: 'controlled', attach: async () => {} })
    let result
    try {
      await run({ browser, page: { request: manager } }, async () => { cleaning = true; if (failure !== 'success') throw primary }, { project: { use: { baseURL: 'http://127.0.0.1' } }, title: 'zh-CN 390px' })
    } catch (error) { result = error }
    assert.deepEqual(events.filter(item => item.startsWith('disable:')), ['disable:user-0', 'disable:user-1'])
    assert.deepEqual(events.filter(item => item.startsWith('close:')), contexts.map((_, index) => `close:${index}`))
    if (failure !== 'context') assert.ok(events.includes('delete:link-1'))
    if (failure === 'success') { assert.equal(result, undefined); return }
    assert.ok(result instanceof AggregateError)
    const errors = [...result.errors]
    if (failure === 'nonempty') {
      assert.equal(errors[0], primary)
      assert.equal(errors.length, 2)
      assert.match(errors[1].message, /toEqual/)
    } else {
      const expected = failure === 'context' ? [cleanup] : [primary]
      if (['login', 'list', 'delete', 'unroute', 'close'].includes(failure)) expected.push(cleanup)
      if (failure === 'disable' || failure === 'login') expected.push(disableFailure)
      assert.deepEqual(errors, expected)
    }
  })
}
