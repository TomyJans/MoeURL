import { execFileSync } from 'node:child_process'
import process from 'node:process'

/** Prepares the first shared fixture image before starting one isolated Compose service. */
export function startE2ECompose(env = process.env, run = execFileSync) {
  const project = env.MOEURL_E2E_COMPOSE_PROJECT
  if (!project || !/^moeurl-e2e-[a-z0-9][a-z0-9_-]*$/.test(project)) {
    throw new Error('E2E startup requires an isolated Compose project')
  }
  const args = ['compose', '-p', project, '-f', 'docker-compose.yml', '-f', 'docker-compose.e2e.yml']
  const options = { stdio: 'inherit', env }
  run('docker', [...args, 'down', '-v'], options)
  if (env.MOEURL_E2E_BUILD_OIDC === '1') run('docker', [...args, 'build', 'oidc-test'], options)
  if (!env.MOEURL_E2E_APP_IMAGE) run('docker', [...args, 'build', 'app'], options)
  run('docker', [...args, 'up', '--no-build'], options)
}

if (import.meta.main) startE2ECompose()
