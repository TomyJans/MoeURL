// @vitest-environment node

import { execFileSync } from 'node:child_process'
import { existsSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

import { expect, it } from 'vitest'

const repositoryRoot = fileURLToPath(new URL('../../', import.meta.url))
const legacyRepositoryLink = /(?:https?:\/\/|ssh:\/\/|git@)[^\s<>"'`]*?\bTomyJan[/:]MoeURL\b/gi
/** Rejects missing tracked paths in the candidate tree. */
function assertNoMissingTrackedFiles(files, root = repositoryRoot) {
  const missing = files.filter(file => !existsSync(join(root, file)))
  expect(missing.sort()).toEqual([])
}

it('rejects unexpected missing tracked files', () => {
  expect(() => assertNoMissingTrackedFiles(['missing-required-file.txt'])).toThrow()
})

it('keeps tracked repository links on the current upstream owner', () => {
  const files = execFileSync('git', ['ls-files', '-z'], {
    cwd: repositoryRoot,
    encoding: 'utf8',
  }).split('\0').filter(Boolean)
  const deletedFiles = execFileSync('git', ['ls-files', '--deleted', '-z'], {
    cwd: repositoryRoot,
    encoding: 'utf8',
  }).split('\0').filter(Boolean)

  expect(deletedFiles.sort()).toEqual([])
  expect(files).not.toContain('ui-e2e-diagnostic.txt')
  assertNoMissingTrackedFiles(files)
  const outdatedLinks = []

  for (const file of files) {
    const path = join(repositoryRoot, file)
    const content = readFileSync(path)
    if (content.includes(0)) continue

    const links = content.toString('utf8').match(legacyRepositoryLink)
    if (links) outdatedLinks.push(`${file}: ${[...new Set(links)].join(', ')}`)
  }

  expect(outdatedLinks.sort()).toEqual([])
})
