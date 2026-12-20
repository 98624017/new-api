import { expect, mock, test } from 'bun:test'
import axios from 'axios'

import { readParent, readSiteUnit } from './api'

const notify = mock(() => {})
mock.module('../../classic/src/helpers/utils', () => ({
  getUserIdFromLocalStorage: () => 1,
  showError: notify,
  formatMessageForAPI: () => {},
  isValidMessage: () => true,
}))
mock.module('sonner', () => ({ toast: { error: notify } }))
mock.module('@/stores/auth-store', () => ({ useAuthStore: {} }))

const { API: classic } = await import('../../classic/src/helpers/api')
const { api: current } = await import('../../default/src/lib/api')

for (const [theme, api] of [['Classic', classic], ['Default', current]]) {
  test(`${theme} cancels stale reads quietly and still reports timeouts`, async () => {
    notify.mockClear()
    const controller = new AbortController()
    api.defaults.adapter = async () => {
      controller.abort()
      throw new Error('response superseded')
    }
    await expect(
      readParent(api, 'entrances', {}, controller.signal)
    ).rejects.toMatchObject({ code: 'ERR_CANCELED' })
    await expect(readSiteUnit(api, controller.signal)).rejects.toMatchObject({
      code: 'ERR_CANCELED',
    })
    expect(notify).not.toHaveBeenCalled()

    api.defaults.adapter = async (config) => {
      throw new axios.AxiosError('timeout', 'ECONNABORTED', config)
    }
    await expect(
      readParent(api, 'entrances', {}, new AbortController().signal)
    ).rejects.toMatchObject({ code: 'ECONNABORTED' })
    expect(notify).toHaveBeenCalledTimes(1)
  })
}
