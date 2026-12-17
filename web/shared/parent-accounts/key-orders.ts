import type { AxiosInstance } from 'axios'
import { z } from 'zod'

import {
  balance,
  quota,
  rootPath,
  unwrap,
  verifiedRequest,
  type Account,
} from './api'
import { validReceiptPoints } from './money'

const positiveID = z.number().int().positive()
export const childKeySchema = z.object({
  id: positiveID,
  parent_id: positiveID,
  mask: z.string().min(1),
  config_version: z.string().min(1),
  remain_quota: balance,
  status: z.enum([
    'active',
    'exhausted',
    'expired',
    'paused',
    'lost',
    'closed',
  ]),
  expires_at: z.number().int().nonnegative(),
  archived: z.boolean(),
  note: z.string(),
})

export type ChildKey = z.infer<typeof childKeySchema>
export type KeyTarget = Pick<ChildKey, 'id' | 'mask' | 'config_version'>
const keyAction = z.enum([
  'issue_key',
  'add',
  'pause',
  'resume',
  'archive',
  'unarchive',
  'reset',
])
export type KeyAction = z.infer<typeof keyAction>
const order = z.object({
  order_id: z.string().regex(/^[a-zA-Z0-9_-]{8,64}$/),
  action: keyAction,
  status: z.enum(['prepared', 'posted', 'closed', 'rejected']),
  parent_id: positiveID,
  actor_type: z.literal('root'),
  actor_id: positiveID,
  count: z.number().int().positive().max(100),
  rate_version: z.string().regex(/^(?:[1-9]\d{0,15})?$/),
  total_quota: quota,
  available_before: quota,
  available_after: quota,
  expires_at: positiveID,
  items: z
    .array(
      z.object({
        token_id: z.number().int().nonnegative(),
        mask: z.string(),
        note: z.string(),
        quota,
        remain_quota: balance,
        points: z.string(),
        config_version: z.string().optional(),
        delivery_until: z.number().int().nonnegative().optional(),
      })
    )
    .min(1),
})
export type KeyOrder = z.infer<typeof order>

export function canCopyReceipt(value: KeyOrder, now: number): boolean {
  if (value.count !== 1) return false
  const item = value.items[0]
  if (value.status !== 'posted' || !item.config_version) return false
  return (
    value.action === 'reset' ||
    (value.action === 'issue_key' && (item.delivery_until ?? 0) > now)
  )
}

export function parseKeyOrder(
  raw: unknown,
  parentID: number,
  orderID?: string
): KeyOrder {
  const result = order.parse(raw)
  const funding = result.action === 'issue_key' || result.action === 'add'
  if (
    (funding ? !result.rate_version : result.total_quota !== '0') ||
    result.parent_id !== parentID ||
    (orderID && orderID !== result.order_id) ||
    result.count !== result.items.length ||
    (result.action === 'reset' && result.count !== 1) ||
    BigInt(result.available_before) - BigInt(result.available_after) !==
      BigInt(result.total_quota)
  ) {
    throw new Error('Invalid key order')
  }
  // 未入账的开通单尚未分配 Token ID，其他明细都必须指向不同的 Key。
  const unissued = result.action === 'issue_key' && result.status !== 'posted'
  const targets = new Set<number>()
  let total = 0n
  for (const item of result.items) {
    if (
      (!item.token_id && !unissued) ||
      targets.has(item.token_id) ||
      (funding && (item.quota === '0' || !validReceiptPoints(item.points))) ||
      (!funding && item.points !== '')
    ) {
      throw new Error('Invalid key order item')
    }
    if (item.token_id) targets.add(item.token_id)
    total += BigInt(item.quota)
  }
  if (total !== BigInt(result.total_quota)) {
    throw new Error('Invalid key order total')
  }
  return result
}

export function keyActions(
  a: Account,
  key: ChildKey,
  canFund: boolean
): KeyAction[] {
  if (key.parent_id !== a.id || key.status === 'closed') return []
  const usable = key.status === 'active' || key.status === 'exhausted'
  if (a.frozen || a.tokens_disabled) return usable ? ['pause'] : []
  if (key.status === 'lost') return ['reset']
  const choices: KeyAction[] = []
  if (usable && canFund) choices.push('add')
  if (usable) choices.push('pause')
  if (key.status === 'paused') choices.push('resume')
  choices.push(key.archived ? 'unarchive' : 'archive')
  if (key.status !== 'expired') choices.push('reset')
  return choices
}

export type KeyDraft = {
  request_id: string
  action: KeyAction
  rate_version: string
  items: {
    token_id?: number
    points?: string
    note?: string
    config_version?: string
  }[]
  parent_id: number
  version: number
}

export async function prepareKeyOrder(
  api: AxiosInstance,
  draft: KeyDraft,
  signal: AbortSignal
): Promise<KeyOrder> {
  if (draft.items.length !== 1) throw new Error('Expected a single key')
  const response = await api.post<unknown>(`${rootPath}order-prepare`, draft, {
    headers: {
      'X-Requested-With': 'XMLHttpRequest',
      'Content-Type': 'application/json',
    },
    signal,
    skipErrorHandler: true,
  })
  const result = parseKeyOrder(unwrap(response.data), draft.parent_id)
  const item = result.items[0]
  const source = draft.items[0]
  if (
    result.count !== 1 ||
    result.action !== draft.action ||
    ((draft.action === 'issue_key' || draft.action === 'add') &&
      result.rate_version !== draft.rate_version) ||
    (source.token_id && source.token_id !== item.token_id) ||
    (source.points !== undefined && item.points !== source.points)
  ) {
    throw new Error('Unexpected key order')
  }
  return result
}

export async function readCurrentKey(
  api: AxiosInstance,
  account: Account,
  target: KeyTarget,
  signal: AbortSignal
): Promise<string> {
  const raw = await verifiedRequest(
    api,
    'key-copy',
    {
      parent_id: account.id,
      version: account.version,
      token_id: target.id,
      config_version: target.config_version,
    },
    signal
  )
  return z
    .object({
      token_id: z.literal(target.id),
      config_version: z.literal(target.config_version),
      key: z.string().regex(/^sk-[a-zA-Z0-9]{48}$/),
    })
    .parse(raw).key
}
