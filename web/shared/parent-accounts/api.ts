import type { AxiosInstance } from 'axios'
import { z } from 'zod'

import { beijingTime } from './billing-time'

export type Text = (key: string) => string
export type RecordRow = Record<string, string | number | boolean | null>
export type Body = Record<string, string | number | boolean>
export type Verify = (
  action: () => Promise<void>,
  options: { title: string; description: string }
) => Promise<boolean>
export type Submit = (
  action: string,
  body: Body,
  description: string,
  done?: (row: RecordRow) => void,
  conflict?: () => void
) => void
export type ParentAPI = { api: AxiosInstance; t: Text; verify: Verify }
export const rootPath = '/api/root/parent/'
export const pageSize = 25
export const balance = z.string().refine((value) => {
  if (!/^(?:0|-?[1-9]\d{0,18})$/.test(value)) return false
  const amount = BigInt(value)
  return amount >= -9223372036854775808n && amount <= 9223372036854775807n
})
export const quota = balance.refine((value) => !value.startsWith('-'))
export const accountSchema = z.object({
  id: z.number().int().positive(),
  name: z.string(),
  email: z.string(),
  frozen: z.boolean(),
  tokens_disabled: z.boolean(),
  billing_user_id: z.number().int(),
  version: z.number().int(),
  email_version: z.number().int(),
  brand_version: z.number().int(),
  max_batch: z.number().int(),
  max_order_quota: quota,
  daily_quota: quota,
  funds_version: z.number().int(),
  pending_channel_id: z.string().optional(),
  channel_conflict: z.boolean().optional(),
})
export type Account = z.infer<typeof accountSchema>
export const accountRowSchema = accountSchema.extend({
  available_quota: quota.optional(),
  funds_ready: z.boolean().optional(),
})
export type AccountRow = z.infer<typeof accountRowSchema>
export const summarySchema = z
  .object({
    parent_id: z.number().int().positive().optional(),
    available_quota: quota,
    wallet_quota: balance,
    key_quota: balance,
    usable_quota: quota,
    pending_quota: quota,
    held_quota: quota,
    used_quota: quota,
    today_used_quota: balance.optional(),
    blocked: z.boolean(),
    rate_version: z.string(),
    quota_per_unit: z.string().regex(/^(?:[1-9]\d{0,15})?$/),
    points_per_unit: z.number().int().positive().optional(),
    issuance_enabled: z.boolean().optional(),
  })
  .refine((data) => data.rate_version === data.quota_per_unit)
export type Summary = z.infer<typeof summarySchema>
export const rowSchema = z.record(
  z.string(),
  z.union([z.number(), z.string(), z.boolean(), z.null()])
)
const envelope = z.discriminatedUnion('success', [
  z.object({ success: z.literal(false), message: z.string().optional() }),
  z.object({ success: z.literal(true), data: z.unknown() }),
])
export const pageSchema = z.object({
  items: z.array(z.record(z.string(), z.unknown())),
  total: z.number().int().nonnegative(),
})
export const entrancePageSchema = pageSchema
  .extend({
    configured_origin: z.union([
      z.literal(''),
      z.string().startsWith('https://').max(191),
    ]),
    items: z
      .array(
        z.object({
          origin: z.string().min(1),
          audience: z.string().min(1),
          service_id: z.string().min(1),
          enabled: z.boolean(),
          version: z.number().int().positive(),
        })
      )
      .max(1),
  })
  .refine(
    (page) =>
      page.total === page.items.length &&
      page.items.every((item) => item.origin === page.configured_origin)
  )

export class ParentWriteError extends Error {
  stage: 'authorize' | 'submit'
  kind: 'rejected' | 'conflict' | 'uncertain'
  status?: number

  constructor(
    message: string,
    stage: 'authorize' | 'submit',
    kind: 'rejected' | 'conflict' | 'uncertain',
    status?: number
  ) {
    super(message)
    this.name = 'ParentWriteError'
    this.stage = stage
    this.kind = kind
    this.status = status
  }
}

class ParentApiRejection extends Error {
  constructor(message: string) {
    super(message)
    this.name = 'ParentApiRejection'
  }
}

export function unwrap(raw: unknown): unknown {
  const result = envelope.parse(raw)
  if (!result.success) {
    throw new ParentApiRejection(result.message || 'Request failed')
  }
  return result.data
}

function classifyWriteError(
  err: unknown,
  stage: 'authorize' | 'submit'
): ParentWriteError {
  if (err instanceof ParentWriteError) return err
  if (err instanceof ParentApiRejection) {
    return new ParentWriteError(err.message, stage, 'rejected', 200)
  }
  if (
    err &&
    typeof err === 'object' &&
    'response' in err &&
    err.response &&
    typeof err.response === 'object'
  ) {
    const response = err.response as { status?: unknown; data?: unknown }
    const status =
      typeof response.status === 'number' ? response.status : undefined
    let message = err instanceof Error ? err.message : 'Request failed'
    if (
      response.data &&
      typeof response.data === 'object' &&
      'message' in response.data &&
      typeof (response.data as { message?: unknown }).message === 'string' &&
      (response.data as { message: string }).message.trim()
    ) {
      message = (response.data as { message: string }).message.trim()
    }
    if (status === 409) {
      return new ParentWriteError(message, stage, 'conflict', status)
    }
    if (status && status >= 400 && status < 500) {
      return new ParentWriteError(message, stage, 'rejected', status)
    }
    return new ParentWriteError(message, stage, 'uncertain', status)
  }
  const message = err instanceof Error ? err.message : 'Request failed'
  return new ParentWriteError(message, stage, 'uncertain')
}

// 跨母账号查询固定限定 source=parent，不暴露平台普通资产。
export function buildParentReportQuery(
  list: string,
  params: Body,
  page: number,
  parentID?: number
): Body {
  const query: Body = { ...params, page, limit: pageSize }
  delete query.source
  if (parentID && list !== 'channels') {
    query.parent_id = parentID
  } else if (!parentID && (list === 'keys' || list === 'codes')) {
    query.source = 'parent'
  }
  return query
}

export function generateAdjustmentReference(nowMs = Date.now()): string {
  const bj = new Date(nowMs + 8 * 3600 * 1000)
  const mm = String(bj.getUTCMonth() + 1).padStart(2, '0')
  const dd = String(bj.getUTCDate()).padStart(2, '0')
  const bytes = new Uint8Array(4)
  crypto.getRandomValues(bytes)
  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, '0'))
    .join('')
    .toUpperCase()
  return `A${mm}${dd}-${hex}`
}

export function entryDeltaQuota(row: RecordRow): string {
  if (typeof row.available_delta === 'string' && row.available_delta !== '') {
    return row.available_delta
  }
  return typeof row.quota === 'string' ? row.quota : '0'
}

// 开户和全局资产列表没有选定母账号，按站点提供的美元单位换算。
export async function readSiteUnit(
  api: AxiosInstance,
  signal: AbortSignal
): Promise<string> {
  const response = await api.get<unknown>('/api/status', {
    signal,
    disableDuplicate: true,
  })
  const status = z
    .object({ quota_per_unit: z.number().int().positive().safe() })
    .parse(unwrap(response.data))
  return String(status.quota_per_unit)
}

export function safeRow(row: Record<string, unknown>): RecordRow {
  const values = Object.entries(row).filter(([, value]) =>
    ['boolean', 'number', 'string'].includes(typeof value)
  )
  return rowSchema.parse(Object.fromEntries(values))
}

export async function readParent(
  api: AxiosInstance,
  path: string,
  params: Body,
  signal: AbortSignal
): Promise<unknown> {
  const response = await api.get<unknown>(rootPath + path, {
    params,
    signal,
    disableDuplicate: true,
  })
  return unwrap(response.data)
}

export async function verifiedRequest(
  api: AxiosInstance,
  action: string,
  payload: Body,
  signal?: AbortSignal
): Promise<unknown> {
  const path = rootPath + action
  const body = JSON.stringify(payload)
  const bytes = await crypto.subtle.digest(
    'SHA-256',
    new TextEncoder().encode(body)
  )
  const digest = Array.from(new Uint8Array(bytes), (n) =>
    n.toString(16).padStart(2, '0')
  ).join('')
  let proof: string
  try {
    const response = await api.post<unknown>(
      `${rootPath}authorize`,
      { path, digest },
      { skipErrorHandler: true, signal }
    )
    proof = z
      .object({ proof: z.string().min(1) })
      .parse(unwrap(response.data)).proof
  } catch (err) {
    throw classifyWriteError(err, 'authorize')
  }
  try {
    const result = await api.post<unknown>(path, body, {
      headers: { 'X-Parent-Proof': proof, 'Content-Type': 'application/json' },
      skipErrorHandler: true,
      signal,
    })
    return unwrap(result.data)
  } catch (err) {
    throw classifyWriteError(err, 'submit')
  }
}

export async function writeParent(
  api: AxiosInstance,
  action: string,
  payload: Body,
  signal?: AbortSignal
): Promise<RecordRow> {
  const data = await verifiedRequest(api, action, payload, signal)
  return data == null
    ? {}
    : safeRow(z.record(z.string(), z.unknown()).parse(data))
}

export function parentCSV(rows: RecordRow[], columns: string[]): string {
  const quote = (value: RecordRow[string]): string => {
    let text = String(value ?? '')
    if (/^\s*[=+@-]/.test(text) && !/^-?\d+$/.test(text)) text = `'${text}`
    return `"${text.replaceAll('"', '""')}"`
  }
  const times = columns.filter((key) => key.endsWith('_at'))
  return [
    [...columns, ...times.map((key) => `${key}_beijing`)].map(quote).join(','),
    ...rows.map((row) =>
      [
        ...columns.map((key) => quote(row[key])),
        ...times.map((key) => quote(beijingTime(row[key]))),
      ].join(',')
    ),
  ].join('\r\n')
}

export function exportParentPage(
  rows: RecordRow[],
  columns: string[],
  name: string
): void {
  const url = URL.createObjectURL(
    new Blob(['\uFEFF', parentCSV(rows, columns)], {
      type: 'text/csv;charset=utf-8',
    })
  )
  const link = document.createElement('a')
  link.href = url
  link.download = `${name}.csv`
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

export function accountReady(account: Account): boolean {
  return (
    !account.pending_channel_id &&
    account.version === account.email_version &&
    account.version === account.brand_version
  )
}

export function canRetrySync(account: Account): boolean {
  // A binding conflict requires review but never blocks an outstanding revocation.
  if (account.channel_conflict || account.frozen) {
    return (
      account.brand_version !== account.version ||
      account.email_version !== account.version
    )
  }
  return !accountReady(account)
}
