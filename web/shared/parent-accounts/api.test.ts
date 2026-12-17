import { expect, test } from 'bun:test'
import { createHash } from 'node:crypto'

import axios from 'axios'

import {
  canRetrySync,
  entrancePageSchema,
  parentCSV,
  summarySchema,
  writeParent,
  type Account,
} from './api'
import { recordLabel, syncLabel } from './labels'
import { reportParams } from './report-filters'

test('management entry requires the current server origin and its matching version', () => {
  const origin = 'https://partners.example.test'
  const entry = {
    origin,
    audience: 'partners',
    service_id: 'gateway',
    enabled: false,
    version: 3,
  }
  const initial = { configured_origin: origin, total: 0, items: [] }
  const registered = { ...initial, total: 1, items: [entry] }
  expect(entrancePageSchema.parse(initial)).toEqual(initial)
  expect(entrancePageSchema.parse(registered)).toEqual(registered)
  expect(
    entrancePageSchema.parse({ ...initial, configured_origin: '' }).items
  ).toEqual([])
  for (const invalid of [
    { total: 0, items: [] },
    { ...registered, configured_origin: 'https://other.example.test' },
    { ...registered, items: [] },
    { ...registered, items: [{ ...entry, version: 0 }] },
    { ...registered, total: 2, items: [entry, entry] },
  ]) {
    expect(entrancePageSchema.safeParse(invalid).success).toBe(false)
  }
})

test('frozen management remains distinct from an unconfirmed or completed channel revocation', () => {
  const account: Account = {
    id: 1,
    name: 'Sample',
    email: 'sample@example.test',
    frozen: true,
    tokens_disabled: false,
    billing_user_id: 2,
    version: 2,
    email_version: 1,
    brand_version: 1,
    max_batch: 100,
    max_order_quota: '0',
    daily_quota: '0',
    funds_version: 1,
  }
  const t = (key: string): string => `translated ${key}`
  const pending =
    'translated Management frozen. Channel access revocation pending.'
  expect(syncLabel(account, t)).toBe(pending)
  expect(syncLabel(account, t, 'channel')).toBe(pending)
  expect(syncLabel({ ...account, frozen: false }, t)).toBe('translated Pending')
  const conflict = {
    ...account,
    pending_channel_id: 'review',
    channel_conflict: true,
  }
  expect(canRetrySync(conflict)).toBe(true)
  expect(
    canRetrySync({ ...conflict, email_version: 2, brand_version: 2 })
  ).toBe(false)
  const revoked = { ...account, brand_version: 2 }
  expect(syncLabel(revoked, t, 'channel')).toBe('translated Synced')
  expect(syncLabel(revoked, t)).toBe('translated Pending')
  expect(syncLabel({ ...revoked, email_version: 2 }, t)).toBe(
    'translated Synced'
  )
})

test('account records translate states, audit actions and safe failure reasons', () => {
  const t = (key: string) => `translated ${key}`
  expect(recordLabel('archive', t)).toBe('translated Archive key')
  expect(recordLabel('unarchive', t)).toBe('translated Unarchive key')
  expect(recordLabel('recover', t)).toBe('translated Recover assigned quota')
  expect(recordLabel('queued', t)).toBe('translated Queued')
  expect(recordLabel('parent.binding', t)).toBe('translated Channel binding')
  expect(recordLabel('parent.session', t)).toBe('translated Verify session')
  expect(recordLabel('wallet_mismatch', t)).toBe(
    'translated Wallet balance differs from the total child key balance'
  )
  expect(recordLabel('mismatch', t)).toBe('translated Balance mismatch')
  expect(recordLabel('refunded', t)).toBe('translated Refunded')
  expect(recordLabel('grant_denied', t)).toBe(
    'translated Task authorization denied'
  )
  expect(recordLabel('new_value', t)).toBe('new_value')
})

test('account summaries keep signed balances while new funds and charges stay nonnegative', () => {
  const data = {
    available_quota: '0',
    wallet_quota: '-10',
    key_quota: '-9223372036854775808',
    usable_quota: '0',
    pending_quota: '0',
    held_quota: '100',
    used_quota: '10',
    blocked: false,
    rate_version: '500000',
    quota_per_unit: '500000',
  }
  expect(summarySchema.parse(data)).toEqual(data)
  for (const change of [
    { key_quota: '-9223372036854775809' },
    { wallet_quota: '9223372036854775808' },
    { used_quota: '-1' },
    { held_quota: '-1' },
    { key_quota: '1.5' },
  ]) {
    expect(summarySchema.safeParse({ ...data, ...change }).success).toBe(false)
  }
})

test('a root proof authorizes only the exact body that was shown', async () => {
  const payload = {
    parent_id: 4,
    reference: 'original_tx',
    points: '1106804644422573.096',
    reason: '核对',
  }
  const calls: string[] = []
  const api = axios.create({
    adapter: async (config) => {
      const path = config.url ?? ''
      calls.push(path)
      expect(config.skipErrorHandler).toBe(true)
      if (path.endsWith('/authorize')) {
        expect(JSON.parse(config.data)).toEqual({
          path: '/api/root/parent/adjust',
          digest: createHash('sha256')
            .update(JSON.stringify(payload))
            .digest('hex'),
        })
        return {
          config,
          status: 200,
          statusText: 'OK',
          headers: {},
          data: { success: true, data: { proof: 'synthetic' } },
        }
      }
      expect(config.headers.get('X-Parent-Proof')).toBe('synthetic')
      expect(config.data).toBe(JSON.stringify(payload))
      return {
        config,
        status: 200,
        statusText: 'OK',
        headers: {},
        data: { success: true, data: { id: 1 } },
      }
    },
  })
  expect(await writeParent(api, 'adjust', payload)).toEqual({ id: 1 })
  expect(calls).toEqual([
    '/api/root/parent/authorize',
    '/api/root/parent/adjust',
  ])
})

test('an unavailable proof prevents the write and never retries automatically', async () => {
  const calls: string[] = []
  const api = axios.create({
    adapter: async (config) => {
      calls.push(config.url ?? '')
      return {
        config,
        status: 200,
        statusText: 'OK',
        headers: {},
        data: { success: false, message: 'requires verification' },
      }
    },
  })
  await expect(
    writeParent(api, 'setup-code', { parent_id: 4, version: 2, verified: true })
  ).rejects.toThrow('requires verification')
  expect(calls).toEqual(['/api/root/parent/authorize'])
})

test('report exports retain exact quota, escape formulas and include only allowed columns', () => {
  const csv = parentCSV(
    [
      {
        quota: '9007199254740993',
        note: ' =2+3',
        mask: '***1234',
        private_field: 'must not leak',
      },
    ],
    ['quota', 'note', 'mask']
  )
  expect(csv).toContain('9007199254740993')
  expect(csv).toContain('"\' =2+3"')
  expect(csv).not.toContain('must not leak')
})

test('time filters and CSV share Beijing dates regardless of browser timezone or DST', () => {
  for (const [date, from, to] of [
    ['2026-12-15', 1797264000, 1797350399],
    ['2026-07-15', 1784044800, 1784131199],
  ] as const) {
    expect(
      reportParams({ from: `${date}T00:00`, to: `${date}T23:59` })
    ).toEqual({ from, to })
    const csv = parentCSV(
      [{ created_at: from, redeemed_at: to, last_used_at: 0 }],
      ['created_at', 'redeemed_at', 'last_used_at']
    )
    expect(csv).toContain(
      '"created_at_beijing","redeemed_at_beijing","last_used_at_beijing"'
    )
    expect(csv).toContain(
      `"${from}","${to}","0","${date} 00:00:00","${date} 23:59:59",""`
    )
  }
  expect(
    reportParams({ from: '2026-12-15T10:15', to: '2026-12-15T10:14' })
  ).toBeUndefined()
  expect(reportParams({ from: '2026-02-31T00:00' })).toBeUndefined()
})

test('key filters use signed dollar bounds and keep zero distinct from no limit', () => {
  const rate = { quota_per_unit: '500000' }
  expect(
    reportParams(
      { min_usd: '48', max_usd: '49.001', low_balance: '1', q: 'key' },
      rate
    )
  ).toEqual({
    min_quota: '24000000',
    max_quota: '24500500',
    low_balance: '1',
    q: 'key',
  })
  expect(reportParams({ min_usd: '-0.001', max_usd: '0' }, rate)).toEqual({
    min_quota: '-500',
    max_quota: '0',
  })
  expect(reportParams({ min_usd: '0' }, rate)).toEqual({ min_quota: '0' })
  for (const min_usd of [
    '-0',
    '1.0010',
    '1e2',
    '123456789123456789',
    '-1.2.3',
  ]) {
    expect(reportParams({ min_usd }, rate)).toBeUndefined()
  }
  expect(
    reportParams({ min_usd: '1.002', max_usd: '1.001' }, rate)
  ).toBeUndefined()
  expect(reportParams({ min_usd: '48' })).toBeUndefined()
})
