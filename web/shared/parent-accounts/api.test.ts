import { expect, test } from 'bun:test'
import { createHash } from 'node:crypto'

import axios from 'axios'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

import { Adjustment } from './adjustment'
import {
  accountRowSchema,
  buildParentReportQuery,
  canRetrySync,
  entryDeltaQuota,
  entrancePageSchema,
  parentCSV,
  ParentWriteError,
  summarySchema,
  writeParent,
  type Account,
} from './api'
import { recordLabel, syncLabel } from './labels'
import { reportParams } from './report-filters'
import {
  adjustmentRejection,
  matchesAdjustment,
  referencePattern,
  useAdjustment,
  type AdjustmentOrder,
} from './use-adjustment'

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
  expect(syncLabel(revoked, t)).toBe(
    'translated Management frozen. Email access revocation pending.'
  )
  expect(canRetrySync(revoked)).toBe(true)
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
  expect(recordLabel('in_flight', t, 'tasks')).toBe(
    'translated In-flight tasks'
  )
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
  const result = await writeParent(api, 'adjust', payload, undefined, () => {
    calls.push('remember reference')
  })
  expect(result).toEqual({ id: 1 })
  expect(calls).toEqual([
    '/api/root/parent/authorize',
    'remember reference',
    '/api/root/parent/adjust',
  ])
})

test('failed authorization leaves no pending reference and never writes', async () => {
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
    writeParent(api, 'adjust', { parent_id: 4 }, undefined, () => {
      calls.push('remember reference')
    })
  ).rejects.toThrow('requires verification')
  expect(calls).toEqual(['/api/root/parent/authorize'])
})

test('a reference storage failure stops the authorized adjustment', async () => {
  const calls: string[] = []
  const api = axios.create({
    adapter: async (config) => {
      calls.push(config.url ?? '')
      return {
        config,
        status: 200,
        statusText: 'OK',
        headers: {},
        data: { success: true, data: { proof: 'synthetic' } },
      }
    },
  })
  await expect(
    writeParent(api, 'adjust', { parent_id: 4 }, undefined, () => {
      throw new Error('storage unavailable')
    })
  ).rejects.toThrow('storage unavailable')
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

const sampleAccount: Account = {
  id: 5,
  name: 'Partner A',
  email: 'a@example.test',
  frozen: false,
  tokens_disabled: false,
  billing_user_id: 10,
  version: 1,
  email_version: 1,
  brand_version: 1,
  max_batch: 100,
  max_order_quota: '0',
  daily_quota: '0',
  funds_version: 2,
}

test('account row projection distinguishes unknown fields from zero balance or unset password', () => {
  const legacy = accountRowSchema.parse(sampleAccount)
  expect(legacy.available_quota).toBeUndefined()
  expect(legacy.funds_ready).toBeUndefined()

  const projected = accountRowSchema.parse({
    ...sampleAccount,
    available_quota: '9007199254740993',
    funds_ready: false,
  })
  expect(projected.available_quota).toBe('9007199254740993')
  expect(projected.funds_ready).toBe(false)
})

const sampleSummary = {
  available_quota: '500000',
  wallet_quota: '500000',
  key_quota: '500000',
  usable_quota: '500000',
  pending_quota: '0',
  held_quota: '0',
  used_quota: '0',
  today_used_quota: '-250000',
  blocked: false,
  rate_version: '500000',
  quota_per_unit: '500000',
  points_per_unit: 60,
}

test('summary accepts signed today_used_quota including negative net refund days', () => {
  expect(summarySchema.parse(sampleSummary).today_used_quota).toBe('-250000')
  expect(
    summarySchema.safeParse({ ...sampleSummary, today_used_quota: '1.5' })
      .success
  ).toBe(false)
})

function Payment(props: {
  memoryOnly?: boolean
  pending?: ReturnType<typeof useAdjustment>['pending']
}) {
  const t = (key: string) => key
  const onRefresh = () => {}
  const adjustment = useAdjustment(axios, 1, sampleAccount.id, t, onRefresh)
  return createElement(Adjustment, {
    account: sampleAccount,
    t,
    verify: async () => false,
    adjustment: { ...adjustment, ...props },
    summary: sampleSummary,
    summaryLoading: false,
    onRefresh,
  })
}

test('only a non-persistent adjustment requires keeping a copy of the displayed reference', () => {
  const stored = renderToStaticMarkup(
    createElement(Payment, { memoryOnly: false })
  )
  expect(stored).not.toContain('I have saved this reference.')
  const local = renderToStaticMarkup(
    createElement(Payment, { memoryOnly: true })
  )
  const reference = local.match(/<code>([^<]+)<\/code>/)?.[1]
  expect(reference).toMatch(
    /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/
  )
  expect(reference).toMatch(referencePattern)
  expect(local).toContain(`>${reference}</span>`)
  expect(local).toContain('Copy order ID')
  expect(local).toMatch(
    /<input[^>]*type="checkbox"[^>]*required[^>]*\/>I have saved this reference\./
  )
})

test('an empty ledger lookup never releases an unresolved adjustment for a new reference', () => {
  const reference = 'PAY-0001'
  const order: AdjustmentOrder = {
    body: {
      parent_id: sampleAccount.id,
      reference,
      action: 'deposit',
      reason: 'Payment',
      rate_version: sampleSummary.rate_version,
      points: '60',
    },
    delta: '500000',
    changeText: '+$1.000',
  }
  const renderPending = (
    pending: ReturnType<typeof useAdjustment>['pending']
  ) => renderToStaticMarkup(createElement(Payment, { pending }))
  const check = 'I have checked the original transaction'
  const retry = 'Retry with same reference'
  expect(renderPending({ reference, order })).not.toContain(retry)
  for (const original of [order, undefined]) {
    const html = renderPending({ reference, order: original, missing: true })
    expect(html).toContain(reference)
    expect(html).toContain('Check ledger by reference')
    expect(html).not.toContain(check)
    expect(html).not.toContain('Auto-generated')
    expect(html.includes(retry)).toBe(!!original)
  }
  const conflict = renderPending({
    reference,
    order,
    entry: {
      parent_id: sampleAccount.id,
      order_id: reference,
      action: 'credit',
      available_delta: '250000',
      note: 'Other',
    },
  })
  expect(conflict).toContain(check)
  expect(conflict).not.toContain(retry)
  expect(conflict).toContain('Other')
})

test('cross-account asset queries always enforce source=parent and never leak platform assets', () => {
  expect(
    buildParentReportQuery('keys', { q: 'note', source: 'platform' }, 2)
  ).toEqual({
    q: 'note',
    source: 'parent',
    page: 2,
    limit: 25,
  })
  expect(buildParentReportQuery('codes', { source: '' }, 1)).toEqual({
    source: 'parent',
    page: 1,
    limit: 25,
  })
  expect(
    buildParentReportQuery('keys', { source: 'platform', q: 'k' }, 1, 7)
  ).toEqual({
    q: 'k',
    parent_id: 7,
    page: 1,
    limit: 25,
  })
  expect(buildParentReportQuery('accounts', { q: 'abc' }, 1)).toEqual({
    q: 'abc',
    page: 1,
    limit: 25,
  })
})

test('legacy adjustment references are still valid for recovery', () => {
  expect('A1220-0123ABCD').toMatch(referencePattern)
  expect('PAY-0001').toMatch(referencePattern)
  expect('invalid').not.toMatch(referencePattern)
  expect('a'.repeat(65)).not.toMatch(referencePattern)
})

test('ledger uses the signed available delta when present', () => {
  expect(entryDeltaQuota({ quota: '500000', available_delta: '-500000' })).toBe(
    '-500000'
  )
  expect(entryDeltaQuota({ quota: '500000' })).toBe('500000')
})

test('adjustment refusals use translated messages instead of API text', () => {
  const t = (key: string) => `translated ${key}`
  for (const [message, key] of [
    [
      '订单无效或已关闭，请核对原单',
      'This reference has different ledger details. Check the original transaction.',
    ],
    [
      '可用额度不足，请刷新余额',
      'Available quota is insufficient for this debit.',
    ],
    [
      '积分换算已更改，请刷新后重新核对',
      'The conversion rate changed. Refresh and check the amount again.',
    ],
    ['unknown error', 'Check the original transaction before retrying.'],
  ]) {
    const error = new ParentWriteError(message, 'submit', 'rejected', 400)
    expect(adjustmentRejection(error, t)).toBe(t(key))
  }
  const offline = new ParentWriteError(
    'Network Error',
    'authorize',
    'uncertain'
  )
  expect(adjustmentRejection(offline, t)).toBe(
    t('Authorization failed. Verify again to submit this transaction.')
  )
})

test('adjustment recovery requires the same account, reference, action, signed quota and reason', () => {
  const order: AdjustmentOrder = {
    body: {
      parent_id: 7,
      reference: 'debit-123',
      action: 'debit',
      reason: 'Correction',
      rate_version: '500000',
      points: '0.011',
    },
    delta: '-92',
    changeText: '−$0.001',
  }
  const row = {
    parent_id: 7,
    order_id: 'debit-123',
    action: 'debit',
    available_delta: '-92',
    note: 'Correction',
  }
  expect(matchesAdjustment(row, order)).toBe(true)
  for (const difference of [
    { parent_id: 8 },
    { order_id: 'debit-124' },
    { action: 'credit' },
    { available_delta: '92' },
    { available_delta: '-91' },
    { note: 'Other reason' },
  ]) {
    expect(matchesAdjustment({ ...row, ...difference }, order)).toBe(false)
  }
})

test('write error classification separates definite 4xx rejection from uncertain network failure', async () => {
  const rejectApi = axios.create({
    adapter: async (config) => {
      if ((config.url ?? '').endsWith('/authorize')) {
        return {
          config,
          status: 200,
          statusText: 'OK',
          headers: {},
          data: { success: true, data: { proof: 'p' } },
        }
      }
      const error = Object.assign(new Error('Request failed'), {
        response: { status: 400, data: { message: 'duplicate mismatch' } },
      })
      throw error
    },
  })
  try {
    await writeParent(rejectApi, 'adjust', { parent_id: 1 })
    expect.unreachable()
  } catch (err) {
    expect(err).toBeInstanceOf(ParentWriteError)
    const writeErr = err as ParentWriteError
    expect(writeErr.stage).toBe('submit')
    expect(writeErr.kind).toBe('rejected')
    expect(writeErr.message).toBe('duplicate mismatch')
  }

  const timeoutApi = axios.create({
    adapter: async (config) => {
      if ((config.url ?? '').endsWith('/authorize')) {
        return {
          config,
          status: 200,
          statusText: 'OK',
          headers: {},
          data: { success: true, data: { proof: 'p' } },
        }
      }
      throw new Error('timeout of 10000ms exceeded')
    },
  })
  try {
    await writeParent(timeoutApi, 'adjust', { parent_id: 1 })
    expect.unreachable()
  } catch (err) {
    expect(err).toBeInstanceOf(ParentWriteError)
    const writeErr = err as ParentWriteError
    expect(writeErr.stage).toBe('submit')
    expect(writeErr.kind).toBe('uncertain')
  }
})
