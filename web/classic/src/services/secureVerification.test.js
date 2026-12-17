/*
Copyright (C) 2025 QuantumNous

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
import { afterEach, expect, mock, test } from 'bun:test';
import axios from 'axios';
import i18next from 'i18next';
import en from '../i18n/locales/en.json';

const api = axios.create();
mock.module('../helpers', () => ({ API: api }));
const { createApiCalls, SecureVerificationService } =
  await import('./secureVerification');
const credentials = Object.getOwnPropertyDescriptor(navigator, 'credentials');
const originalWindow = Object.getOwnPropertyDescriptor(globalThis, 'window');

afterEach(() => {
  if (credentials) Object.defineProperty(navigator, 'credentials', credentials);
  else Reflect.deleteProperty(navigator, 'credentials');
  if (originalWindow)
    Object.defineProperty(globalThis, 'window', originalWindow);
  else Reflect.deleteProperty(globalThis, 'window');
});

function respond(...responses) {
  const requests = [];
  api.defaults.adapter = async (config) => {
    expect(config.method).toBe('post');
    requests.push({
      url: api.getUri(config),
      body: config.data && JSON.parse(config.data),
      proof: config.headers.get('X-Security-Proof'),
    });
    expect(responses.length).toBeGreaterThan(0);
    return {
      config,
      status: 200,
      statusText: 'OK',
      headers: {},
      data: await responses.shift(),
    };
  };
  return requests;
}

function reveal(
  channelId,
  method,
  code,
  signal = new AbortController().signal,
) {
  return SecureVerificationService.runVerifiedAction(
    createApiCalls.viewChannelKey(channelId),
    method,
    code,
    signal,
  );
}

test('each classic reveal verifies the selected channel before sending the proof', async () => {
  const requests = respond(
    { success: true, data: { proof: 'first' } },
    { success: true, data: { key: 'key-a' } },
    { success: true, data: { proof: 'second' } },
    { success: true, data: { key: 'key-b' } },
  );
  expect(await reveal(12, '2fa', '123456')).toBe('key-a');
  expect(await reveal(13, '2fa', 'ABCD-EF12')).toBe('key-b');
  expect(requests).toEqual([
    {
      url: '/api/verify',
      body: { method: '2fa', code: '123456', channel_id: 12 },
      proof: undefined,
    },
    { url: '/api/channel/12/key', body: undefined, proof: 'first' },
    {
      url: '/api/verify',
      body: { method: '2fa', code: 'ABCD-EF12', channel_id: 13 },
      proof: undefined,
    },
    { url: '/api/channel/13/key', body: undefined, proof: 'second' },
  ]);
});

test('missing proof or failed verification never sends a key request', async () => {
  for (const response of [
    { success: true },
    { success: false, message: 'invalid' },
  ]) {
    const requests = respond(response);
    await expect(reveal(12, '2fa', '123456')).rejects.toThrow();
    expect(requests.map(({ url }) => url)).toEqual(['/api/verify']);
  }
});

test('missing proof and key errors follow the active language', async () => {
  await i18next.init({ lng: 'en', resources: { en } });
  respond({ success: true });
  await expect(reveal(12, '2fa', '123456')).rejects.toThrow(
    en.translation['验证失败，请重试'],
  );
  respond({ success: true, data: { proof: 'proof' } }, { success: false });
  await expect(reveal(12, '2fa', '123456')).rejects.toThrow(
    en.translation['获取密钥失败'],
  );
});

test('Passkey scopes both requests and keeps the generic profile flow', async () => {
  Object.defineProperty(globalThis, 'window', {
    configurable: true,
    value: { atob, btoa },
  });
  Object.defineProperty(navigator, 'credentials', {
    configurable: true,
    value: {
      get: async () => ({ id: 'registered', type: 'public-key', response: {} }),
    },
  });
  const options = {
    success: true,
    data: { options: { publicKey: { challenge: 'AQ' } } },
  };
  const requests = respond(
    options,
    { success: true, data: { proof: 'from-finish' } },
    { success: true, data: { key: 'revealed' } },
    options,
    { success: true },
    { success: true },
  );
  expect(await reveal(12, 'passkey')).toBe('revealed');
  expect(
    await SecureVerificationService.runVerifiedAction(
      async () => 'profile',
      'passkey',
      undefined,
      new AbortController().signal,
    ),
  ).toBe('profile');
  expect(requests.map(({ url }) => url)).toEqual([
    '/api/user/passkey/verify/begin?channel_id=12',
    '/api/user/passkey/verify/finish?channel_id=12',
    '/api/channel/12/key',
    '/api/user/passkey/verify/begin',
    '/api/user/passkey/verify/finish',
    '/api/verify',
  ]);
  expect(requests[1].body).toEqual(requests[4].body);
  expect(requests[2].proof).toBe('from-finish');
  expect(requests[5].body).toEqual({ method: 'passkey' });
});
