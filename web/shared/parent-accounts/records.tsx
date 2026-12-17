import type { AxiosInstance } from 'axios'
import {
  ChevronLeft,
  ChevronRight,
  Download,
  Search,
  Link2,
  Unlink2,
  RefreshCw,
  Plus,
  Settings2,
} from 'lucide-react'
import { useEffect, useMemo, useRef, useState, type ReactElement } from 'react'

import { Amount } from './amount'
import {
  accountSchema,
  entrancePageSchema,
  exportParentPage,
  pageSchema,
  pageSize,
  readParent,
  safeRow,
  type Account,
  type Body,
  type ParentAPI,
  type RecordRow,
  type Submit,
  type Text,
  type Summary,
} from './api'
import { beijingTime } from './billing-time'
import { KeyManager, type KeySelection } from './key-manager'
import { childKeySchema } from './key-orders'
import { recordLabel, syncLabel } from './labels'
import { orderRateOf, type Rate } from './money'
import { OrderNumber } from './order-number'
import { reportParams } from './report-filters'

const listColumns = {
  accounts: [
    'id',
    'name',
    'email',
    'billing_user_id',
    'frozen',
    'tokens_disabled',
    'sync',
  ],
  keys: [
    'id',
    'parent_id',
    'order_id',
    'mask',
    'group',
    'note',
    'remain_quota',
    'used_quota',
    'held_quota',
    'status',
    'archived',
    'last_used_at',
    'created_at',
  ],
  codes: [
    'id',
    'parent_id',
    'order_id',
    'mask',
    'quota',
    'note',
    'status',
    'target_token_id',
    'redeemed_at',
  ],
  orders: [
    'order_id',
    'parent_id',
    'actor_type',
    'actor_id',
    'action',
    'count',
    'total_quota',
    'status',
    'created_at',
  ],
  entries: [
    'id',
    'order_id',
    'parent_id',
    'action',
    'actor_type',
    'actor_id',
    'token_id',
    'code_id',
    'quota',
    'available_quota',
    'note',
    'created_at',
  ],
  tasks: [
    'order_id',
    'parent_id',
    'token_id',
    'model',
    'result',
    'failure_reason',
    'status',
    'net_quota',
    'refunded_quota',
    'created_at',
  ],
  channels: ['channel_id', 'name', 'enabled', 'parent_id', 'version'],
  audit: [
    'created_at',
    'parent_id',
    'actor_type',
    'actor_id',
    'action',
    'target',
    'result',
  ],
  entrances: ['origin', 'audience', 'service_id', 'enabled', 'version'],
}
export type Listing = keyof typeof listColumns
const names: Record<string, string> = {
  id: 'ID',
  name: 'Name',
  email: 'Trusted email',
  billing_user_id: 'Billing user ID',
  frozen: 'Frozen',
  tokens_disabled: 'Child keys disabled',
  sync: 'Sync status',
  parent_id: 'Parent ID',
  order_id: 'Order ID',
  mask: 'Masked credential',
  group: 'Group',
  note: 'Note',
  remain_quota: 'Remaining quota',
  used_quota: 'Net quota',
  held_quota: 'Held quota',
  archived: 'Archived',
  status: 'Status',
  created_at: 'Time',
  last_used_at: 'Last used at',
  quota: 'Quota',
  target_token_id: 'Target token ID',
  redeemed_at: 'Redeemed at',
  action: 'Action',
  count: 'Quantity',
  total_quota: 'Total quota',
  actor_id: 'Operator ID',
  actor_type: 'Operator type',
  token_id: 'Token ID',
  code_id: 'Code ID',
  available_quota: 'Available quota',
  model: 'Model',
  net_quota: 'Net quota',
  refunded_quota: 'Refunded quota',
  channel_id: 'Channel ID',
  enabled: 'Enabled',
  version: 'Version',
  target: 'Target',
  result: 'Result',
  failure_reason: 'Reason',
  origin: 'Origin',
  audience: 'Access audience',
  service_id: 'Service ID',
}

function value(
  row: RecordRow,
  key: string,
  t: Text,
  rate?: Rate
): string | ReactElement {
  const text = row[key]
  if (key === 'order_id' && typeof text === 'string' && text) {
    return <OrderNumber key={text} value={text} t={t} />
  }
  if (
    (key === 'quota' || key.endsWith('_quota')) &&
    typeof text === 'string' &&
    text
  ) {
    const displayRate =
      key === 'total_quota' ? orderRateOf(row.rate_version, rate) : rate
    return <Amount raw={text} rate={displayRate} t={t} />
  }
  if (typeof text === 'boolean') return text ? t('Yes') : t('No')
  if (key.endsWith('_at')) {
    return beijingTime(text) || '—'
  }
  if (key === 'parent_id' && !text) return '—'
  if (key === 'actor_type') {
    if (text === 'parent') return t('Parent account')
    if (text === 'root') return t('Super administrator')
  }
  if (key === 'status' && text === 'failed' && 'net_quota' in row) {
    return t('No charge')
  }
  if (
    typeof text === 'string' &&
    text &&
    ['action', 'status', 'result', 'failure_reason'].includes(key)
  ) {
    return recordLabel(text, t)
  }
  return text == null || text === '' ? '—' : String(text)
}

type Props = {
  t: Text
  api: AxiosInstance
  list: Listing
  initialSearch?: string
  parentID?: number
  account?: Account
  summary?: Summary
  siteUnit: string
  verify: ParentAPI['verify']
  onPosted: () => void
  refresh: number
  select: (id: number) => void
  submit: Submit
  renderEntrance: (origin: string, row?: RecordRow) => ReactElement
}

export function Records(props: Props): ReactElement {
  const { api, list, parentID, t } = props
  const [page, setPage] = useState(1)
  const [filter, setFilter] = useState<Record<string, string>>(
    props.initialSearch ? { q: props.initialSearch } : {}
  )
  const [data, setData] = useState<{
    rows: RecordRow[]
    total: number
    origin?: string
  }>()
  const [editingEntrance, setEditingEntrance] = useState(false)
  const [selection, setSelection] = useState<KeySelection>()
  const [error, setError] = useState(false)
  const [retry, setRetry] = useState(0)
  const requests = useRef(new Map<string, string>())
  const columns = listColumns[list]
  const canSearch = !['audit', 'entrances'].includes(list)
  const assets = ['keys', 'codes'].includes(list)
  const ledger = ['keys', 'codes', 'orders', 'tasks', 'entries'].includes(list)
  const { account, summary } = props
  const rate = parentID ? summary : { quota_per_unit: props.siteUnit }
  const quotaUnit = rate?.quota_per_unit ?? ''
  const params = useMemo(
    () => reportParams(filter, { quota_per_unit: quotaUnit }),
    [filter, quotaUnit]
  )
  const manageable =
    !!account && !!summary && (list === 'keys' || list === 'orders')
  useEffect(() => {
    setData(undefined)
    setEditingEntrance(false)
    setError(false)
    if (!params) return
    const request = new AbortController()
    const query: Body = { ...params, page, limit: pageSize }
    if (parentID && list !== 'channels') query.parent_id = parentID
    readParent(api, list, query, request.signal)
      .then((result) => {
        if (request.signal.aborted) return
        if (list === 'entrances') {
          const entry = entrancePageSchema.parse(result)
          setData({
            rows: entry.items,
            total: entry.total,
            origin: entry.configured_origin,
          })
          return
        }
        const parsed = pageSchema.parse(result)
        const lastPage = Math.max(1, Math.ceil(parsed.total / pageSize))
        if (page > lastPage) {
          setPage(lastPage)
          return
        }
        const rows = parsed.items.map((item) => {
          const row = safeRow(item)
          if (list === 'accounts') {
            row.sync = syncLabel(accountSchema.parse(item), t)
          }
          return row
        })
        setData({ rows, total: parsed.total })
      })
      .catch(() => {
        if (!request.signal.aborted) setError(true)
      })
    return () => request.abort()
  }, [api, list, page, parentID, params, retry, props.refresh, t])
  function bind(row: RecordRow): void {
    const target = row.parent_id === parentID ? 0 : Number(parentID)
    const description = [
      String(row.name),
      String(row.channel_id),
      `${t('Version')} ${String(row.version)}`,
      `${t('Parent ID')} ${String(row.parent_id)} → ${target}`,
    ].join(' · ')
    const scope = JSON.stringify([row.channel_id, row.version, target])
    const requestID = requests.current.get(scope) ?? crypto.randomUUID()
    requests.current.set(scope, requestID)
    props.submit(
      'binding',
      {
        channel_id: String(row.channel_id),
        expected_version: Number(row.version),
        parent_id: target,
        request_id: requestID,
      },
      description,
      () => requests.current.delete(scope),
      () => requests.current.delete(scope)
    )
  }
  function apply(form: FormData): void {
    const next: Record<string, string> = {}
    for (const [key, raw] of form) {
      const text = String(raw).trim()
      if (text) next[key] = text
    }
    setFilter(next)
    setPage(1)
  }
  if (account && summary && selection) {
    return (
      <KeyManager
        t={t}
        api={api}
        verify={props.verify}
        account={account}
        summary={summary}
        selection={selection}
        onBack={(status) => {
          if (
            selection.kind === 'order' &&
            status === 'closed' &&
            selection.status !== status
          ) {
            setData(undefined)
            setRetry((r) => r + 1)
          }
          setSelection(undefined)
        }}
        onPosted={props.onPosted}
      />
    )
  }
  return (
    <>
      <div className='pa-row'>
        {account &&
          summary &&
          list === 'keys' &&
          !account.frozen &&
          !account.tokens_disabled && (
            <button
              type='button'
              className='pa-primary'
              disabled={
                !summary.issuance_enabled ||
                summary.blocked ||
                !summary.points_per_unit
              }
              onClick={() => setSelection({ kind: 'issue' })}
            >
              <Plus />
              {t('Issue key')}
            </button>
          )}
        {canSearch && (
          <form
            className='pa-row'
            onSubmit={(e) => {
              e.preventDefault()
              apply(new FormData(e.currentTarget))
            }}
          >
            <input
              name='q'
              defaultValue={filter.q}
              placeholder={t('Search')}
              aria-label={t('Search')}
            />
            {list === 'keys' && (
              <>
                <label className='pa-check'>
                  <input
                    type='checkbox'
                    name='archived'
                    value='1'
                    defaultChecked={filter.archived === '1'}
                  />
                  {t('Archived keys only')}
                </label>
                <label className='pa-check'>
                  <input
                    type='checkbox'
                    name='low_balance'
                    value='1'
                    defaultChecked={filter.low_balance === '1'}
                  />
                  {t('Low balance only')}
                </label>
                <input
                  inputMode='decimal'
                  name='min_usd'
                  defaultValue={filter.min_usd}
                  placeholder={t('Minimum balance (USD)')}
                  aria-label={t('Minimum balance (USD)')}
                />
                <input
                  inputMode='decimal'
                  name='max_usd'
                  defaultValue={filter.max_usd}
                  placeholder={t('Maximum balance (USD)')}
                  aria-label={t('Maximum balance (USD)')}
                />
              </>
            )}
            {assets && !parentID && (
              <select
                name='source'
                defaultValue={filter.source}
                aria-label={t('Source')}
              >
                <option value=''>{t('All sources')}</option>
                <option value='platform'>{t('Platform')}</option>
                <option value='parent'>{t('Parent account')}</option>
              </select>
            )}
            {assets && (
              <input
                name='batch'
                defaultValue={filter.batch}
                placeholder={t('Batch')}
                aria-label={t('Batch')}
              />
            )}
            {ledger && !parentID && (
              <input
                type='number'
                min='1'
                name='parent_id'
                defaultValue={filter.parent_id}
                placeholder={t('Parent ID')}
                aria-label={t('Parent ID')}
              />
            )}
            {ledger && (
              <input
                name='status'
                defaultValue={filter.status}
                placeholder={t('Status')}
                aria-label={t('Status')}
              />
            )}
            {['tasks', 'orders', 'codes'].includes(list) && (
              <input
                name='token_id'
                defaultValue={filter.token_id}
                type='number'
                min='1'
                placeholder={t('Token ID')}
                aria-label={t('Token ID')}
              />
            )}
            {list === 'tasks' && (
              <input
                name='model'
                defaultValue={filter.model}
                placeholder={t('Model')}
                aria-label={t('Model')}
              />
            )}
            {ledger && (
              <>
                <span className='pa-muted'>{t('Beijing time (UTC+8)')}</span>
                <input
                  type='datetime-local'
                  name='from'
                  defaultValue={filter.from}
                  aria-label={t('Start time')}
                  title={t('Start time')}
                />
                <input
                  type='datetime-local'
                  name='to'
                  defaultValue={filter.to}
                  aria-label={t('End time')}
                  title={t('End time')}
                />
              </>
            )}
            <button type='submit'>
              <Search />
              {t('Search')}
            </button>
          </form>
        )}
        <button
          type='button'
          onClick={() => setRetry((r) => r + 1)}
          title={t('Refresh')}
          aria-label={t('Refresh')}
        >
          <RefreshCw />
        </button>
        {ledger && (
          <button
            type='button'
            disabled={!params || !data?.rows.length}
            onClick={() => data && exportParentPage(data.rows, columns, list)}
          >
            <Download />
            {t('Export page')}
          </button>
        )}
      </div>
      {error && (
        <p role='alert'>{t('Could not load records. Refresh to retry.')}</p>
      )}
      {!params && <p role='alert'>{t('Check the time and balance ranges.')}</p>}
      {params && !data && !error && <p role='status'>{t('Loading...')}</p>}
      {data?.rows.length === 0 && list !== 'entrances' && (
        <p>{t('No results')}</p>
      )}
      {data && data.rows.length > 0 && (
        <div className='pa-table' tabIndex={0}>
          <table>
            <thead>
              <tr>
                {manageable && <th>{t('Action')}</th>}
                {columns.map((key) => (
                  <th key={key}>{t(names[key])}</th>
                ))}
                {(list === 'channels' || list === 'entrances') && (
                  <th>{t('Action')}</th>
                )}
              </tr>
            </thead>
            <tbody>
              {data.rows.map((row, i) => (
                <tr
                  key={String(
                    list === 'tasks'
                      ? row.order_id
                      : (row.id ?? row.channel_id ?? i)
                  )}
                >
                  {manageable && (
                    <td>
                      {list === 'keys' && row.parent_id === parentID && (
                        <button
                          type='button'
                          onClick={() => {
                            const result = childKeySchema.safeParse(row)
                            if (!result.success) return setError(true)
                            setSelection({ kind: 'manage', key: result.data })
                          }}
                        >
                          <Settings2 />
                          {t('Manage')}
                        </button>
                      )}
                      {list === 'orders' &&
                        row.actor_type === 'root' &&
                        row.parent_id === parentID &&
                        typeof row.order_id === 'string' && (
                          <button
                            type='button'
                            onClick={() =>
                              setSelection({
                                kind: 'order',
                                id: String(row.order_id),
                                status: String(row.status),
                              })
                            }
                          >
                            {t('Check order')}
                          </button>
                        )}
                    </td>
                  )}
                  {columns.map((key) => (
                    <td key={key}>
                      {(list === 'accounts' && key === 'name') ||
                      (key === 'parent_id' &&
                        Number(row.parent_id) > 0 &&
                        !parentID) ? (
                        <button
                          type='button'
                          className='pa-link'
                          onClick={() =>
                            props.select(
                              Number(
                                list === 'accounts' ? row.id : row.parent_id
                              )
                            )
                          }
                        >
                          {value(row, key, t)}
                        </button>
                      ) : (
                        value(row, key, t, rate)
                      )}
                    </td>
                  ))}
                  {list === 'channels' && (
                    <td>
                      <button
                        type='button'
                        disabled={!row.enabled && row.parent_id !== parentID}
                        onClick={() => bind(row)}
                      >
                        {row.parent_id === parentID ? (
                          <>
                            <Unlink2 />
                            {t('Unbind')}
                          </>
                        ) : (
                          <>
                            <Link2 />
                            {row.parent_id ? t('Transfer binding') : t('Bind')}
                          </>
                        )}
                      </button>
                    </td>
                  )}
                  {list === 'entrances' && (
                    <td>
                      <button
                        type='button'
                        onClick={() => setEditingEntrance(true)}
                      >
                        {t('Edit')}
                      </button>
                    </td>
                  )}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {data?.origin !== undefined &&
        (editingEntrance || data.rows.length === 0) &&
        props.renderEntrance(data.origin, data.rows[0])}
      {data && data.total > pageSize && (
        <div className='pa-row'>
          <button
            type='button'
            disabled={page <= 1}
            onClick={() => setPage((p) => p - 1)}
            aria-label={t('Previous page')}
          >
            <ChevronLeft />
          </button>
          <span>
            {page} / {Math.ceil(data.total / pageSize)}
          </span>
          <button
            type='button'
            disabled={page * pageSize >= data.total}
            onClick={() => setPage((p) => p + 1)}
            aria-label={t('Next page')}
          >
            <ChevronRight />
          </button>
        </div>
      )}
    </>
  )
}
