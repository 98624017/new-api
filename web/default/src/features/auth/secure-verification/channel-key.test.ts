/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import assert from 'node:assert/strict'
import { afterEach, describe, test } from 'node:test'

import { getChannelKey } from '@/features/channels/api'
import { api } from '@/lib/api'

import { runVerifiedAction } from './api'

const adapter = api.defaults.adapter
const credentials = Object.getOwnPropertyDescriptor(navigator, 'credentials')
const action = { channelId: 42, run: getChannelKey }

function respond(...responses: unknown[]) {
  const requests: { url: string; body?: unknown; proof?: unknown }[] = []
  api.defaults.adapter = async (config) => {
    assert.equal(config.method, 'post')
    requests.push({
      url: api.getUri(config),
      body: config.data && JSON.parse(config.data),
      proof: config.headers.get('X-Security-Proof'),
    })
    assert.ok(responses.length, 'unexpected network request')
    const next = responses.shift()
    const data = typeof next === 'function' ? next() : next
    return { config, data, status: 200, statusText: 'OK', headers: {} }
  }
  return requests
}

describe('default channel key verification', () => {
  afterEach(() => {
    api.defaults.adapter = adapter
    if (credentials) {
      Object.defineProperty(navigator, 'credentials', credentials)
    } else {
      Reflect.deleteProperty(navigator, 'credentials')
    }
  })

  test('each reveal verifies the selected channel and spends only that proof', async () => {
    const requests = respond(
      { success: true, data: { proof: 'first' } },
      { success: true, data: { key: 'key-a' } },
      { success: true, data: { proof: 'second' } },
      { success: true, data: { key: 'key-b' } }
    )
    assert.equal(
      await runVerifiedAction(
        action,
        '2fa',
        '123456',
        new AbortController().signal
      ),
      'key-a'
    )
    assert.equal(
      await runVerifiedAction(
        { ...action, channelId: 43 },
        '2fa',
        'ABCD-EF12',
        new AbortController().signal
      ),
      'key-b'
    )
    assert.deepEqual(requests, [
      {
        url: '/api/verify',
        body: { method: '2fa', code: '123456', channel_id: 42 },
        proof: undefined,
      },
      { url: '/api/channel/42/key', body: undefined, proof: 'first' },
      {
        url: '/api/verify',
        body: { method: '2fa', code: 'ABCD-EF12', channel_id: 43 },
        proof: undefined,
      },
      { url: '/api/channel/43/key', body: undefined, proof: 'second' },
    ])
  })

  test('failed or proofless verification cannot read a key', async () => {
    for (const response of [{ success: false }, { success: true, data: {} }]) {
      const requests = respond(response)
      await assert.rejects(
        runVerifiedAction(action, '2fa', '123456', new AbortController().signal)
      )
      assert.deepEqual(
        requests.map(({ url }) => url),
        ['/api/verify']
      )
    }
  })

  test('discard a pending verification when the user cancels or switches channels', async () => {
    const controller = new AbortController()
    const requests = respond(() => {
      controller.abort()
      return { success: true, data: { proof: 'discarded' } }
    })
    await assert.rejects(
      runVerifiedAction(action, '2fa', '123456', controller.signal)
    )
    assert.deepEqual(
      requests.map(({ url }) => url),
      ['/api/verify']
    )
  })

  test('channel Passkey finish grants the proof and profile verification uses the generic endpoint', async () => {
    const signal = new AbortController().signal
    Object.defineProperty(navigator, 'credentials', {
      configurable: true,
      value: {
        get: async () => ({
          id: 'registered',
          type: 'public-key',
          response: {},
        }),
      },
    })
    const options = {
      success: true,
      data: { options: { publicKey: { challenge: 'AQ' } } },
    }
    const requests = respond(
      options,
      { success: true, data: { proof: 'from-finish' } },
      { success: true, data: { key: 'revealed' } },
      options,
      { success: true },
      { success: true }
    )
    assert.equal(
      await runVerifiedAction(action, 'passkey', undefined, signal),
      'revealed'
    )
    assert.equal(
      await runVerifiedAction(
        async () => 'profile',
        'passkey',
        undefined,
        signal
      ),
      'profile'
    )
    assert.deepEqual(
      requests.map(({ url }) => url),
      [
        '/api/user/passkey/verify/begin?channel_id=42',
        '/api/user/passkey/verify/finish?channel_id=42',
        '/api/channel/42/key',
        '/api/user/passkey/verify/begin',
        '/api/user/passkey/verify/finish',
        '/api/verify',
      ]
    )
    assert.deepEqual(requests[1].body, requests[4].body)
    assert.equal(requests[2].proof, 'from-finish')
    assert.deepEqual(requests[5].body, { method: 'passkey' })
  })
})
