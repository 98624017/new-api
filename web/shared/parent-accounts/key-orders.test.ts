import { expect, test } from 'bun:test'

import axios from 'axios'

import { accountSchema, summarySchema } from './api'
import {
  canCopyReceipt,
  childKeySchema,
  keyActions,
  parseKeyOrder,
  prepareKeyOrder,
  readCurrentKey,
} from './key-orders'
import {
  amountDisplay,
  fundingAmount,
  limitQuota,
  limitUSD,
  orderRateOf,
} from './money'

const account = accountSchema.parse({
  id: 1,
  name: 'Test',
  email: 'root@example.org',
  frozen: false,
  tokens_disabled: false,
  billing_user_id: 9,
  version: 3,
  email_version: 3,
  brand_version: 3,
  max_batch: 10,
  max_order_quota: '0',
  daily_quota: '0',
  funds_version: 1,
})
const key = childKeySchema.parse({
  id: 8,
  parent_id: 1,
  mask: '****ab12',
  note: '8',
  remain_quota: '3066667',
  status: 'active',
  config_version: 'a'.repeat(64),
  archived: false,
  expires_at: 0,
})
const confirmed = {
  parent_id: account.id,
  actor_id: 1,
  actor_type: 'root',
  order_id: 'order_add',
  count: 1,
  status: 'prepared',
  action: 'add',
  total_quota: '4166667',
  available_before: '7500000',
  available_after: '3333333',
  expires_at: 1900000000,
  rate_version: '500000',
  items: [
    {
      token_id: 8,
      mask: key.mask,
      note: '',
      quota: '4166667',
      points: '500',
      remain_quota: key.remain_quota,
    },
  ],
}

test('root price preview keeps only the selected account, original target and exact top-up', async () => {
  const api = axios.create({
    adapter: async (config) => {
      expect(config.url).toBe('/api/root/parent/order-prepare')
      expect(config.headers.get('X-Requested-With')).toBe('XMLHttpRequest')
      expect(config.headers.has('X-Parent-Proof')).toBe(false)
      expect(JSON.parse(config.data).items).toEqual([
        { token_id: 8, points: '500' },
      ])
      return {
        config,
        status: 200,
        statusText: 'OK',
        headers: {},
        data: { success: true, data: confirmed },
      }
    },
  })
  const result = await prepareKeyOrder(
    api,
    {
      parent_id: 1,
      version: 3,
      action: 'add',
      request_id: 'sample-request',
      rate_version: '500000',
      items: [{ token_id: 8, points: '500' }],
    },
    new AbortController().signal
  )
  const summary = summarySchema.parse({
    available_quota: '7500000',
    wallet_quota: '0',
    key_quota: '0',
    usable_quota: '0',
    held_quota: '0',
    pending_quota: '0',
    used_quota: '0',
    blocked: false,
    rate_version: '500000',
    quota_per_unit: '500000',
    points_per_unit: 60,
  })
  const item = result.items[0]
  expect(amountDisplay(item.remain_quota, summary)).toEqual({
    usd: '$6.133',
    points: '368',
  })
  expect(
    amountDisplay(BigInt(item.remain_quota) + BigInt(item.quota), summary)
  ).toEqual({
    usd: '$14.467',
    points: '868',
  })
  expect(amountDisplay(result.available_after, summary)?.points).toBe('400')
  expect(amountDisplay('-83333', summary)).toEqual({
    usd: '−$0.167',
    points: '−10',
  })
  expect(amountDisplay('9007199254740993', summary)?.points).toBe(
    '1,080,863,910,568.919'
  )
  for (const bad of [
    { parent_id: 2 },
    { actor_type: 'parent' },
    { order_id: 'incorrect' },
    { total_quota: '2' },
    { action: 'lost' },
    { items: [...confirmed.items, ...confirmed.items] },
  ]) {
    expect(() =>
      parseKeyOrder({ ...confirmed, ...bad }, 1, confirmed.order_id)
    ).toThrow()
  }
})

test('root order lookup checks every target, count and total on a batch receipt', () => {
  const first = confirmed.items[0]
  const second = {
    ...first,
    token_id: 9,
    mask: '****cd34',
    points: '60',
    quota: '500000',
    remain_quota: '-4',
  }
  const batch = {
    ...confirmed,
    count: 2,
    total_quota: '4666667',
    available_after: '2833333',
    items: [first, second],
  }
  for (const status of ['prepared', 'posted', 'closed']) {
    const receipt = parseKeyOrder(
      { ...batch, status },
      account.id,
      batch.order_id
    )
    expect(receipt.items).toEqual(batch.items)
  }
  for (const bad of [
    { count: 1 },
    { items: [first, { ...second, token_id: 8 }] },
    { items: [first, { ...second, token_id: 0 }] },
    { items: [first, { ...second, quota: '500001' }] },
    { available_after: '2833334' },
    { actor_type: 'parent' },
    { parent_id: 2 },
  ]) {
    expect(() => parseKeyOrder({ ...batch, ...bad }, account.id)).toThrow()
  }
  const paused = {
    ...batch,
    action: 'pause',
    rate_version: '',
    total_quota: '0',
    available_after: batch.available_before,
    items: batch.items.map((item) => ({ ...item, quota: '0', points: '' })),
  }
  expect(parseKeyOrder(paused, account.id).count).toBe(2)
  expect(() =>
    parseKeyOrder({ ...paused, action: 'reset' }, account.id)
  ).toThrow()
})

test('multiple unissued keys may lack IDs, but posted batches never offer single-key delivery', () => {
  const batch = {
    ...confirmed,
    action: 'issue_key',
    count: 2,
    total_quota: '1000000',
    available_after: '6500000',
    items: ['A', 'B'].map((note) => ({
      ...confirmed.items[0],
      token_id: 0,
      mask: '',
      note,
      quota: '500000',
      points: '60',
    })),
  }
  expect(parseKeyOrder(batch, account.id).count).toBe(2)
  expect(() =>
    parseKeyOrder({ ...batch, status: 'posted' }, account.id)
  ).toThrow()
  const receipt = parseKeyOrder(
    {
      ...batch,
      status: 'posted',
      items: batch.items.map((item, index) => ({
        ...item,
        token_id: index + 1,
        config_version: key.config_version,
        delivery_until: 100,
      })),
    },
    account.id
  )
  expect(canCopyReceipt(receipt, 99)).toBe(false)
})

test('the last edited currency determines the exact amount, with fractional points and no double rounding', () => {
  const rate = { quota_per_unit: '500000', points_per_unit: 60 }
  const usd = (value: string) => fundingAmount({ usd: true, value }, rate)
  const points = (value: string) => fundingAmount({ usd: false, value }, rate)
  for (const [source, expected] of [
    ['0.001', '0.06'],
    ['0.01', '0.6'],
    ['1,25', '75'],
    ['1.99', '119.4'],
    ['9.990', '599.4'],
    ['19.99', '1199.4'],
    ['100', '6000'],
  ]) {
    expect(usd(source)?.points).toBe(expected)
  }
  expect(points('500.000')).toEqual({
    points: '500',
    usd: '8.333',
    raw: '4166667',
    approximate: true,
  })
  expect(usd('8.333')).toMatchObject({ points: '499.98', raw: '4166500' })
  expect(points('0.010')).toMatchObject({
    points: '0.01',
    raw: '83',
    usd: '<0.001',
  })
  expect(points('0.011')?.raw).toBe('92')
  expect(points('0.009')).toBeUndefined()
  expect(points('1106804644422573.096')?.raw).toBe('9223372036854775800')
  expect(points('1106804644422573.097')).toBeUndefined()
  for (const bad of [
    '1e2',
    '-1',
    ' 1',
    '1.0010',
    '1.',
    '0',
    '1000000000000000000',
  ]) {
    expect(usd(bad)).toBeUndefined()
    expect(points(bad)).toBeUndefined()
  }
  expect(amountDisplay('-1', rate)).toEqual({
    usd: '−<$0.001',
    points: '−<0.001',
  })
  expect(amountDisplay('0', rate)).toEqual({ usd: '$0.000', points: '0' })
  expect(amountDisplay('83', rate)).toEqual({ usd: '<$0.001', points: '0.01' })
  expect(amountDisplay('1', { quota_per_unit: '' })).toBeUndefined()
})

test('orders retain their own rate even after the site conversion changes', () => {
  const current = { quota_per_unit: '1000000', points_per_unit: 60 }
  const receipt = parseKeyOrder(confirmed, account.id)
  const original = orderRateOf(receipt.rate_version, current)
  expect(amountDisplay(receipt.total_quota, original)).toEqual({
    usd: '$8.333',
    points: '500',
  })
  expect(
    amountDisplay(receipt.total_quota, orderRateOf('', current))
  ).toBeUndefined()
  expect(
    amountDisplay(receipt.total_quota, orderRateOf(undefined, current))
  ).toBeUndefined()
})

test('fractional receipts preserve exact quota without relaxing amount or target checks', () => {
  const item = { ...confirmed.items[0], points: '599.4', quota: '4995000' }
  const receipt = {
    ...confirmed,
    items: [item],
    total_quota: '4995000',
    available_after: '2505000',
  }
  expect(parseKeyOrder(receipt, account.id).items[0].points).toBe('599.4')
  for (const points of ['0.00', '-2', '0.0001', '1e5', '599,4', '01', '1.']) {
    expect(() =>
      parseKeyOrder({ ...receipt, items: [{ ...item, points }] }, account.id)
    ).toThrow()
  }
})

test('USD limits never discard a quota unit or round a positive limit down to unlimited', () => {
  const unit = 500000n
  expect(limitUSD('1', unit)).toBe('0.000002')
  expect(limitQuota('0.01', unit, '0')).toBe('5000')
  expect(limitQuota('0', unit, '1')).toBe('0')
  expect(limitQuota('0.000001', unit, '0')).toBeUndefined()
  expect(limitQuota('9999999999999999999', unit, '0')).toBeUndefined()
  for (const value of [
    '1',
    '4166667',
    '9007199254740993',
    '9223372036854775807',
  ]) {
    expect(limitQuota(limitUSD(value, unit), unit, '0')).toBe(value)
    expect(limitQuota(limitUSD(value, 3n), 3n, value)).toBe(value)
  }
})

test('issued key receipts stop offering delivery at the cutoff, independently of valid reset receipts', () => {
  const base = { ...confirmed, action: 'issue_key', status: 'posted' }
  const item = {
    ...confirmed.items[0],
    config_version: key.config_version,
    delivery_until: 100,
  }
  const receipt = parseKeyOrder({ ...base, items: [item] }, account.id)
  expect(canCopyReceipt(receipt, 99)).toBe(true)
  expect(canCopyReceipt(receipt, 100)).toBe(false)
  const expired = parseKeyOrder(
    {
      ...base,
      items: [{ ...item, delivery_until: 0, config_version: undefined }],
    },
    account.id
  )
  expect(canCopyReceipt(expired, 101)).toBe(false)
  expect(canCopyReceipt({ ...receipt, action: 'reset' }, 101)).toBe(true)
})

test('a missing rate permits only a zero-cost key action', () => {
  const pause = {
    ...confirmed,
    action: 'pause',
    rate_version: '',
    total_quota: '0',
    available_after: confirmed.available_before,
    items: [{ ...confirmed.items[0], points: '', quota: '0' }],
  }
  expect(parseKeyOrder(pause, account.id).action).toBe('pause')
  expect(() =>
    parseKeyOrder({ ...confirmed, rate_version: '' }, account.id)
  ).toThrow()
  expect(() =>
    parseKeyOrder({ ...confirmed, action: 'pause' }, account.id)
  ).toThrow()
})

test('frozen accounts only allow pausing an active child; legacy lost keys require a reset', () => {
  const frozen = { ...account, frozen: true }
  expect(keyActions(frozen, key, true)).toEqual(['pause'])
  expect(keyActions(frozen, { ...key, status: 'paused' }, true)).toEqual([])
  expect(keyActions(account, { ...key, status: 'lost' }, true)).toEqual([
    'reset',
  ])
  expect(keyActions(account, { ...key, status: 'paused' }, false)).toEqual([
    'resume',
    'archive',
    'reset',
  ])
  expect(keyActions(account, { ...key, parent_id: 2 }, true)).toEqual([])
  expect(keyActions(account, { ...key, archived: true }, true)).toContain(
    'unarchive'
  )
  expect(keyActions(account, key, false)).not.toContain('add')
})

test('copy requires a fresh proof and rejects a mismatched key ID or version', async () => {
  const synthetic = `sk-${'a'.repeat(48)}`
  const target = {
    token_id: key.id,
    config_version: key.config_version,
    key: synthetic,
  }
  let result = target
  const calls: string[] = []
  const api = axios.create({
    adapter: async (config) => {
      calls.push(config.url ?? '')
      const authorization = config.url?.endsWith('/authorize')
      if (!authorization) {
        expect(config.headers.get('X-Parent-Proof')).toBe('verified')
        expect(JSON.parse(config.data)).toEqual({
          parent_id: 1,
          version: 3,
          token_id: 8,
          config_version: key.config_version,
        })
      }
      return {
        config,
        status: 200,
        statusText: 'OK',
        headers: {},
        data: {
          success: true,
          data: authorization ? { proof: 'verified' } : result,
        },
      }
    },
  })
  const getKey = () =>
    readCurrentKey(api, account, key, new AbortController().signal)
  expect(await getKey()).toBe(synthetic)
  for (const bad of [
    { token_id: 9 },
    { config_version: 'b'.repeat(64) },
    { key: 'bad' },
  ]) {
    result = { ...target, ...bad }
    await expect(getKey()).rejects.toThrow()
  }
  expect(calls).toEqual(
    Array(4)
      .fill(['/api/root/parent/authorize', '/api/root/parent/key-copy'])
      .flat()
  )
})
