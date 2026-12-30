import { cleanup, fireEvent, screen } from '@testing-library/vue'
import { afterEach, expect, it, vi } from 'vitest'
import { batchAlice, mountBatchMembership } from '@/test/user-batch-group'

let view: ReturnType<typeof mountBatchMembership> | undefined
afterEach(() => { cleanup(); view?.client.clear(); vi.unstubAllGlobals() })

for (const sample of [
  { locale: 'en' as const, more: 'More actions', notice: 'Resetting the password signs this account out on all devices and cancels pending identity links.' },
  { locale: 'zh-CN' as const, more: '更多操作', notice: '重置密码将退出该账号的所有设备，并使未完成的身份绑定失效。' },
]) {
  it('explains password reset session revocation before writing in ' + sample.locale, async () => {
    view = mountBatchMembership({ users: [batchAlice], locale: sample.locale })
    await screen.findByText('alice')
    await fireEvent.click(screen.getByRole('button', { name: sample.more }))
    expect(await screen.findByText(sample.notice)).toBeTruthy()
    expect(view.state.writes).toHaveLength(0)
  })
}
