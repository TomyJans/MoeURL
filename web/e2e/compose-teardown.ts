import { execFileSync } from 'node:child_process'
import { resolve } from 'node:path'

import type { FullConfig } from '@playwright/test'

type CommandRunner = (
  file: string,
  args: string[],
  options: { cwd: string; env: NodeJS.ProcessEnv; stdio: 'inherit' },
) => unknown

const repositoryRoot = resolve(import.meta.dirname, '../..')
const isolatedProjectPattern = /^moeurl-e2e-[a-z0-9][a-z0-9_-]*$/

/** Removes the isolated Compose resources created for one E2E run. */
export function cleanupE2ECompose(
  projectName: string | undefined,
  skipDockerCompose: boolean,
  run: CommandRunner = execFileSync,
): void {
  if (skipDockerCompose) {
    return
  }
  if (!projectName || !isolatedProjectPattern.test(projectName)) {
    throw new Error('Playwright teardown requires an isolated E2E Compose project using the moeurl-e2e- prefix')
  }

  run(
    'docker',
    [
      'compose',
      '-p',
      projectName,
      '-f',
      'docker-compose.yml',
      '-f',
      'docker-compose.e2e.yml',
      'down',
      '-v',
    ],
    {
      cwd: repositoryRoot,
      env: {
        ...process.env,
        // These placeholders only satisfy Compose required-variable interpolation for down -v; they are not credentials or runtime configuration.
        MOEURL_DATABASE_URL: 'postgres://cleanup',
        MOEURL_OIDC_ENCRYPTION_KEY: 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=',
        MOEURL_POSTGRES_PASSWORD: 'cleanup',
        MOEURL_PUBLIC_BASE_URL: 'http://127.0.0.1',
      },
      stdio: 'inherit',
    },
  )
}

/** Continue cleaning the other projects when a Compose invocation fails. */
export function cleanupE2EProjects(projects: string[], skip: boolean, run: CommandRunner = execFileSync): void {
  const failures: unknown[] = []
  for (const project of projects) {
    try {
      cleanupE2ECompose(project, skip, run)
    } catch (error) {
      failures.push(error)
    }
  }
  if (failures.length) throw new AggregateError(failures, 'E2E Compose cleanup failed')
}

export default function globalTeardown(config: FullConfig): void {
  cleanupE2EProjects(config.metadata.e2eComposeProjectNames, config.metadata.e2eSkipDockerCompose === true)
}
