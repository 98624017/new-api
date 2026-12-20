import type { AxiosInstance } from 'axios'
import {
  AlertCircle,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Download,
  Plus,
  RefreshCw,
  Search,
  SlidersHorizontal,
} from 'lucide-react'
import { useEffect, useMemo, useRef, useState, type ReactElement } from 'react'

import { Amount } from './amount'
import {
  accountReady,
  accountRowSchema,
  buildParentReportQuery,
  canRetrySync,
  entrancePageSchema,
  exportParentPage,
  pageSchema,
  pageSize,
  readParent,
  safeRow,
  type AccountRow,
  type ParentAPI,
  type RecordRow,
  type Submit,
  type Summary,
  type Text,
} from './api'
import { beijingShortTime, beijingTime } from './billing-time'
import { KeyManager, type KeySelection } from './key-manager'
import { childKeySchema } from './key-orders'
import { recordLabel, statusOptions, statusTone, syncLabel } from './labels'
import { LedgerTable } from './ledger-table'
import type { Rate } from './money'
import { OrderNumber } from './order-number'
import { reportParams } from './report-filters'
import { ReportTable } from './report-table'

const listColumns = {
  accounts: [
    'id',
    'name',
    'email',
    'available_quota',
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
    'available_delta',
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

export type SavedListState = {
  filter: Record<string, string>
  page: number
  lastAccountID?: number
}

function accountTodo(account: AccountRow, t: Text): string {
  if (account.frozen && canRetrySync(account)) {
    return syncLabel(account, t)
  }
  if (account.channel_conflict) return t('Channel binding needs review')
  if (!account.frozen && !accountReady(account)) {
    return `${t('Sync status')} · ${t('Pending')}`
  }
  if (account.funds_ready === false) return t('Funds password pending')
  return ''
}

type Props = {
  t: Text
  api: AxiosInstance
  list: Listing
  initialSearch?: string
  initialFilter?: Record<string, string>
  initialPage?: number
  restoreAccountID?: number
  onStateChange?: (state: {
    filter: Record<string, string>
    page: number
  }) => void
  onAccountsLoaded?: (accounts: AccountRow[]) => void
  accountNames?: ReadonlyMap<number, string>
  parentID?: number
  account?: AccountRow
  summary?: Summary
  siteUnit: string
  verify: ParentAPI['verify']
  onPosted: () => void
  onRetrySummary?: () => void
  refresh: number
  select: (id: number, assetFilter?: Record<string, string>) => void
  onQuickDeposit?: (id: number) => void
  onQuickLedger?: (id: number) => void
  submit: Submit
  renderEntrance: (origin: string, row?: RecordRow) => ReactElement
}

function countExtraFilters(filter: Record<string, string>): number {
  return Object.entries(filter).filter(
    ([key, val]) => key !== 'q' && val.trim() !== ''
  ).length
}

export function Records(props: Props): ReactElement {
  const { api, list, parentID, t, account, summary } = props
  const { onStateChange, onAccountsLoaded } = props
  const initFilter = useMemo<Record<string, string>>(() => {
    if (props.initialFilter && Object.keys(props.initialFilter).length > 0) {
      return props.initialFilter
    }
    return props.initialSearch ? { q: props.initialSearch } : {}
  }, [props.initialFilter, props.initialSearch])

  const [page, setPage] = useState(props.initialPage ?? 1)
  const [filter, setFilter] = useState<Record<string, string>>(initFilter)
  const [searchText, setSearchText] = useState(initFilter.q ?? '')
  const [filtersOpen, setFiltersOpen] = useState(
    () => countExtraFilters(initFilter) > 0
  )
  const [data, setData] = useState<{
    rows: RecordRow[]
    accounts?: AccountRow[]
    total: number
    origin?: string
  }>()
  const [loading, setLoading] = useState(true)
  const [editingEntrance, setEditingEntrance] = useState(false)
  const [selection, setSelection] = useState<KeySelection>()
  const [expandedKey, setExpandedKey] = useState<string | null>(null)
  const [error, setError] = useState(false)
  const [retry, setRetry] = useState(0)
  const requests = useRef(new Map<string, string>())
  const restoredFocusRef = useRef(false)
  const rowRefs = useRef(new Map<number, HTMLButtonElement | null>())
  const scopeRef = useRef(`${list}:${parentID ?? 0}`)

  const columns = listColumns[list]
  const canSearch = !['audit', 'entrances'].includes(list)
  const assets = list === 'keys' || list === 'codes'
  const ledger = ['keys', 'codes', 'orders', 'tasks', 'entries'].includes(list)
  const hasAdvancedFilters = ledger
  const rate: Rate | undefined = parentID
    ? summary
    : { quota_per_unit: props.siteUnit }
  const quotaUnit = rate?.quota_per_unit ?? ''
  const params = useMemo(
    () => reportParams(filter, { quota_per_unit: quotaUnit }),
    [filter, quotaUnit]
  )

  useEffect(() => {
    onStateChange?.({ filter, page })
  }, [filter, page, onStateChange])

  // Debounce search text (~300ms); pressing Enter applies immediately.
  useEffect(() => {
    if (!canSearch) return
    const trimmed = searchText.trim()
    if ((filter.q ?? '') === trimmed) return
    const timer = window.setTimeout(() => {
      setFilter((prev) => {
        const next = { ...prev }
        if (trimmed) next.q = trimmed
        else delete next.q
        return next
      })
      setPage(1)
    }, 300)
    return () => window.clearTimeout(timer)
  }, [searchText, canSearch, filter.q])

  useEffect(() => {
    const nextScope = `${list}:${parentID ?? 0}:${page}:${JSON.stringify(params ?? null)}`
    const scopeChanged = scopeRef.current !== nextScope
    scopeRef.current = nextScope
    if (scopeChanged) {
      setData(undefined)
      setExpandedKey(null)
    }
    setEditingEntrance(false)
    setError(false)
    if (!params) {
      setLoading(false)
      return
    }
    setLoading(true)
    const request = new AbortController()
    const query = buildParentReportQuery(list, params, page, parentID)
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
          setLoading(false)
          return
        }
        const parsed = pageSchema.parse(result)
        const lastPage = Math.max(1, Math.ceil(parsed.total / pageSize))
        if (page > lastPage) {
          setPage(lastPage)
          return
        }
        let parsedAccounts: AccountRow[] | undefined
        const rows = parsed.items.map((item) => {
          const row = safeRow(item)
          if (list === 'accounts') {
            const acc = accountRowSchema.parse(item)
            if (!parsedAccounts) parsedAccounts = []
            parsedAccounts.push(acc)
            row.sync = syncLabel(acc, t)
          }
          return row
        })
        if (parsedAccounts) onAccountsLoaded?.(parsedAccounts)
        setData({ rows, accounts: parsedAccounts, total: parsed.total })
        setLoading(false)
      })
      .catch(() => {
        if (!request.signal.aborted) {
          setData(undefined)
          setExpandedKey(null)
          setError(true)
          setLoading(false)
        }
      })
    return () => request.abort()
  }, [
    api,
    list,
    page,
    parentID,
    params,
    retry,
    props.refresh,
    t,
    onAccountsLoaded,
  ])

  // Return focus to the previously visited account row when coming back to the list.
  useEffect(() => {
    if (
      list !== 'accounts' ||
      !props.restoreAccountID ||
      restoredFocusRef.current ||
      loading ||
      !data?.accounts?.length
    ) {
      return
    }
    const target = rowRefs.current.get(props.restoreAccountID)
    if (target) {
      restoredFocusRef.current = true
      target.focus()
      target.scrollIntoView({ block: 'nearest' })
    }
  }, [list, props.restoreAccountID, loading, data])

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

  function applyFilters(form: FormData): void {
    const next: Record<string, string> = {}
    const q = searchText.trim()
    if (q) next.q = q
    for (const [key, raw] of form) {
      if (key === 'q' || key === 'source') continue
      const text = String(raw).trim()
      if (text) next[key] = text
    }
    setFilter(next)
    setPage(1)
  }

  function resetFilters(): void {
    setSearchText('')
    setFilter({})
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

  let searchPlaceholder = t('Search')
  if (list === 'accounts') {
    searchPlaceholder = t('Search agent name or full email')
  }
  if (list === 'keys') searchPlaceholder = t('Search note or key suffix')
  if (list === 'codes') searchPlaceholder = t('Search note or code suffix')
  if (list === 'entries' || list === 'orders') {
    searchPlaceholder = t('Search order ID or note')
  }

  const extraCount = countExtraFilters(filter)
  const stale = loading || error || !params
  const canExport = ledger && !stale && !!data?.rows.length
  const reload = props.onRetrySummary ?? (() => setRetry((r) => r + 1))

  function openOwnerAsset(ownerId: number, row: RecordRow): void {
    const target: Record<string, string> = list === 'codes' ? { ...filter } : {}
    delete target.parent_id
    if (list === 'keys') {
      target.token_id = String(row.id)
      if (row.archived === true) target.archived = '1'
    } else if (
      !target.batch &&
      typeof row.order_id === 'string' &&
      row.order_id
    ) {
      target.batch = row.order_id
    } else if (!target.batch && !target.q && typeof row.mask === 'string') {
      const suffix = row.mask.match(/[a-zA-Z0-9]{4}$/)
      if (suffix) target.q = suffix[0]
    }
    props.select(ownerId, target)
  }

  function ownerDisplay(ownerId: number, row: RecordRow): ReactElement {
    const knownName = props.accountNames?.get(ownerId)
    return (
      <button
        type='button'
        className='pa-link pa-owner-link'
        onClick={() => openOwnerAsset(ownerId, row)}
      >
        <span>{knownName || `${t('Parent account')} #${ownerId}`}</span>
      </button>
    )
  }

  function renderAccountsRows(): ReactElement {
    const items = data?.accounts ?? []
    return (
      <table
        className={stale ? 'pa-dense pa-stale' : 'pa-dense'}
        aria-label={t('Agents')}
      >
        <thead>
          <tr className='pa-lineitem pa-accounts2 pa-cols'>
            <th scope='col' className='pa-col pa-who2'>
              {t('Agent')}
            </th>
            <th scope='col' className='pa-col pa-mail2'>
              {t('Login email')}
            </th>
            <th scope='col' className='pa-col pa-amt'>
              {t('Available quota')}
            </th>
            <th scope='col' className='pa-col pa-stat'>
              {t('Management & child keys')}
            </th>
            <th scope='col' className='pa-col pa-todo2'>
              {t('Action needed')}
            </th>
            <th scope='col' className='pa-col pa-acts'>
              {t('Action')}
            </th>
          </tr>
        </thead>
        <tbody>
          {items.map((acc) => {
            const todo = accountTodo(acc, t)
            return (
              <tr key={acc.id} className='pa-lineitem pa-accounts2 pa-row-item'>
                <td className='pa-col pa-who2'>
                  <button
                    ref={(el) => {
                      rowRefs.current.set(acc.id, el)
                    }}
                    type='button'
                    className='pa-link'
                    onClick={() => props.select(acc.id)}
                  >
                    {acc.name}
                  </button>
                  <em>#{acc.id}</em>
                </td>
                <td className='pa-col pa-mail2' title={acc.email}>
                  {acc.email}
                </td>
                <td className='pa-col pa-amt'>
                  {acc.available_quota !== undefined ? (
                    <Amount
                      raw={acc.available_quota}
                      rate={rate}
                      t={t}
                      compact
                    />
                  ) : (
                    <span className='pa-muted'>—</span>
                  )}
                </td>
                <td className='pa-col pa-stat'>
                  <span className={acc.frozen ? 'pa-tag stop' : 'pa-tag ok'}>
                    {acc.frozen
                      ? t('Management frozen')
                      : t('Management active')}
                  </span>
                  <span
                    className={
                      acc.tokens_disabled ? 'pa-keyflag stop' : 'pa-keyflag'
                    }
                  >
                    {acc.tokens_disabled
                      ? t('All keys disabled')
                      : t('Keys active')}
                  </span>
                </td>
                <td className='pa-col pa-todo2'>
                  {todo ? (
                    <span className='pa-warning' title={todo}>
                      <AlertCircle />
                      <span>{todo}</span>
                    </span>
                  ) : (
                    <em>—</em>
                  )}
                </td>
                <td className='pa-col pa-acts'>
                  <button
                    type='button'
                    className='pa-btn pa-tint'
                    disabled={stale}
                    onClick={() =>
                      props.onQuickDeposit
                        ? props.onQuickDeposit(acc.id)
                        : props.select(acc.id)
                    }
                  >
                    {t('Deposit')}
                  </button>
                  <button
                    type='button'
                    className='pa-btn pa-quiet'
                    disabled={stale}
                    onClick={() =>
                      props.onQuickLedger
                        ? props.onQuickLedger(acc.id)
                        : props.select(acc.id)
                    }
                  >
                    {t('Ledger short')}
                  </button>
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
    )
  }

  function renderAssetRows(): ReactElement {
    const rows = data?.rows ?? []
    const owned = Boolean(parentID)
    const keys = list === 'keys'
    const layout = owned ? 'pa-keyset pa-owned' : 'pa-keyset'
    let dateLabel = t('Redeemed at')
    if (keys) dateLabel = owned ? t('Last used at') : t('Created at')
    return (
      <table
        className={stale ? 'pa-dense pa-stale' : 'pa-dense'}
        aria-label={keys ? t('Child keys') : t('Redemption codes')}
      >
        <thead>
          <tr className={`pa-lineitem ${layout} pa-cols`}>
            <th scope='col' className='pa-col pa-who2'>
              {keys ? t('Child key / suffix') : t('Redemption code / suffix')}
            </th>
            {owned ? (
              <th scope='col' className='pa-col pa-name2'>
                {keys ? t('Used quota') : t('Target token ID')}
              </th>
            ) : (
              <th scope='col' className='pa-col pa-owner2'>
                {t('Parent account')}
              </th>
            )}
            <th scope='col' className='pa-col pa-amt'>
              {keys ? t('Remaining quota') : t('Quota')}
            </th>
            <th scope='col' className='pa-col pa-status2'>
              {t('Status')}
            </th>
            <th scope='col' className='pa-col pa-date2'>
              {dateLabel}
            </th>
            <th scope='col' className='pa-col pa-acts'>
              {owned && keys ? (
                t('Action')
              ) : (
                <span className='pa-sr-only'>{t('Details')}</span>
              )}
            </th>
          </tr>
        </thead>
        {rows.map((row, idx) => {
          const rowId = String(row.id ?? idx)
          const isOpen = expandedKey === rowId
          const status = String(row.status ?? '')
          const ownerId = Number(row.parent_id ?? 0)
          let dateVal = row.redeemed_at
          if (keys) dateVal = owned ? row.last_used_at : row.created_at
          const quota = keys ? row.remain_quota : row.quota
          const note = String(row.note ?? '').trim() || `#${rowId}`
          const mask = String(row.mask ?? '')
          const toggle = () => setExpandedKey(isOpen ? null : rowId)
          return (
            <tbody key={rowId}>
              <tr className={`pa-lineitem ${layout} pa-row-item`}>
                <td className='pa-col pa-who2' title={`${note} ${mask}`}>
                  <button
                    type='button'
                    className='pa-row-toggle'
                    aria-expanded={isOpen}
                    onClick={toggle}
                  >
                    <b>{note}</b>
                    {mask && <em>{mask}</em>}
                  </button>
                </td>
                {owned && keys && (
                  <td className='pa-col pa-name2'>
                    {typeof row.used_quota === 'string' ? (
                      <Amount raw={row.used_quota} rate={rate} t={t} compact />
                    ) : (
                      '—'
                    )}
                  </td>
                )}
                {owned && !keys && (
                  <td className='pa-col pa-name2'>
                    {row.target_token_id ? `#${row.target_token_id}` : '—'}
                  </td>
                )}
                {!owned && (
                  <td className='pa-col pa-owner2'>
                    {ownerId > 0 ? (
                      <>
                        {ownerDisplay(ownerId, row)}
                        <em>#{ownerId}</em>
                      </>
                    ) : (
                      '—'
                    )}
                  </td>
                )}
                <td className='pa-col pa-amt'>
                  {typeof quota === 'string' ? (
                    <Amount raw={quota} rate={rate} t={t} compact />
                  ) : (
                    '—'
                  )}
                </td>
                <td className='pa-col pa-status2'>
                  <span className={`pa-tag ${statusTone(status)}`}>
                    {recordLabel(status, t, list)}
                  </span>
                  {keys && row.archived === true && (
                    <span className='pa-tag muted'>{t('Archived')}</span>
                  )}
                </td>
                <td
                  className='pa-col pa-date2'
                  title={beijingTime(dateVal) || undefined}
                >
                  {beijingShortTime(dateVal) || '—'}
                </td>
                <td className='pa-col pa-acts'>
                  {keys &&
                  owned &&
                  account &&
                  summary &&
                  row.parent_id === parentID ? (
                    <button
                      type='button'
                      className='pa-btn pa-quiet'
                      disabled={stale}
                      onClick={() => {
                        const result = childKeySchema.safeParse(row)
                        if (!result.success) return setError(true)
                        setSelection({ kind: 'manage', key: result.data })
                      }}
                    >
                      {t('Manage')}
                    </button>
                  ) : (
                    <button
                      type='button'
                      className='pa-icon-btn'
                      aria-label={t('Details')}
                      aria-expanded={isOpen}
                      onClick={toggle}
                    >
                      {isOpen ? <ChevronDown /> : <ChevronRight />}
                    </button>
                  )}
                </td>
              </tr>
              {isOpen && (
                <tr>
                  <td colSpan={6} className='pa-row-detail'>
                    <span>
                      {keys ? t('Token ID') : t('ID')}: #{rowId}
                    </span>
                    {!keys && row.target_token_id ? (
                      <span>
                        {t('Target token ID')}: #{row.target_token_id}
                      </span>
                    ) : null}
                    {row.group ? (
                      <span>
                        {t('Group')}: {String(row.group)}
                      </span>
                    ) : null}
                    {typeof row.held_quota === 'string' &&
                      row.held_quota !== '0' && (
                        <span>
                          {t('Held quota')}:{' '}
                          <Amount
                            raw={row.held_quota}
                            rate={rate}
                            t={t}
                            compact
                          />
                        </span>
                      )}
                    {typeof row.order_id === 'string' && row.order_id && (
                      <OrderNumber value={row.order_id} label t={t} />
                    )}
                    <span>
                      {t('Created at')}: {beijingTime(row.created_at) || '—'}
                    </span>
                    <span>
                      {keys ? t('Last used at') : t('Redeemed at')}:{' '}
                      {beijingTime(keys ? row.last_used_at : row.redeemed_at) ||
                        '—'}
                    </span>
                    {!owned && ownerId > 0 && (
                      <button
                        type='button'
                        className='pa-btn pa-quiet'
                        onClick={() => openOwnerAsset(ownerId, row)}
                      >
                        {t('Open in account')}
                      </button>
                    )}
                  </td>
                </tr>
              )}
            </tbody>
          )
        })}
      </table>
    )
  }

  function renderEntranceTable(): ReactElement {
    return (
      <div className={stale ? 'pa-table pa-stale' : 'pa-table'} tabIndex={0}>
        <table aria-label={t('Management domain')}>
          <thead>
            <tr>
              <th scope='col'>{t('Origin')}</th>
              <th scope='col'>{t('Access audience')}</th>
              <th scope='col'>{t('Service ID')}</th>
              <th scope='col'>{t('Enabled')}</th>
              <th scope='col'>{t('Version')}</th>
              <th scope='col' className='pa-num'>
                {t('Action')}
              </th>
            </tr>
          </thead>
          <tbody>
            {data?.rows.map((row) => (
              <tr key={String(row.origin)}>
                <td>{String(row.origin ?? '—')}</td>
                <td>{String(row.audience ?? '—')}</td>
                <td>{String(row.service_id ?? '—')}</td>
                <td>{row.enabled ? t('Yes') : t('No')}</td>
                <td>{String(row.version ?? '—')}</td>
                <td className='pa-num'>
                  <button
                    type='button'
                    className='pa-btn pa-quiet'
                    disabled={stale}
                    onClick={() => setEditingEntrance(true)}
                  >
                    {t('Edit')}
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    )
  }

  return (
    <>
      <div className='pa-line pa-bar'>
        {canSearch && (
          <form
            className='pa-search-box'
            onSubmit={(e) => {
              e.preventDefault()
              const trimmed = searchText.trim()
              setFilter((prev) => {
                const next = { ...prev }
                if (trimmed) next.q = trimmed
                else delete next.q
                return next
              })
              setPage(1)
            }}
          >
            <Search aria-hidden='true' />
            <input
              name='q'
              value={searchText}
              onChange={(e) => setSearchText(e.target.value)}
              placeholder={searchPlaceholder}
              aria-label={t('Search')}
            />
          </form>
        )}

        {hasAdvancedFilters && (
          <button
            type='button'
            className={extraCount > 0 ? 'pa-btn pa-tint' : 'pa-btn'}
            aria-expanded={filtersOpen}
            onClick={() => setFiltersOpen((v) => !v)}
          >
            <SlidersHorizontal />
            {t('Filters')}
            {extraCount > 0 ? ` (${extraCount})` : ''}
          </button>
        )}

        <span className='pa-flex' />

        {list === 'accounts' && data && (
          <span className='pa-muted pa-total'>
            {t('{{count}} accounts').replace('{{count}}', String(data.total))}
          </span>
        )}

        <button
          type='button'
          className='pa-square'
          onClick={reload}
          title={t('Refresh')}
          aria-label={t('Refresh')}
        >
          <RefreshCw />
        </button>

        {ledger && (
          <button
            type='button'
            className='pa-btn pa-quiet'
            disabled={!canExport}
            onClick={() => data && exportParentPage(data.rows, columns, list)}
          >
            <Download />
            {t('Export page')}
          </button>
        )}

        {account &&
          summary &&
          list === 'keys' &&
          !account.frozen &&
          !account.tokens_disabled && (
            <button
              type='button'
              className='pa-btn pa-primary'
              disabled={
                stale ||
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
      </div>

      {hasAdvancedFilters && filtersOpen && (
        <form
          key={`${list}-${parentID ?? 0}-${JSON.stringify(filter)}`}
          className='pa-filter-panel'
          onReset={resetFilters}
          onSubmit={(e) => {
            e.preventDefault()
            applyFilters(new FormData(e.currentTarget))
          }}
        >
          {statusOptions[list] && (
            <label className='pa-field'>
              <span>{list === 'entries' ? t('Action') : t('Status')}</span>
              <select
                name='status'
                defaultValue={filter.status ?? ''}
                aria-label={list === 'entries' ? t('Action') : t('Status')}
              >
                <option value=''>{t('All')}</option>
                {statusOptions[list].map((item) => (
                  <option key={item} value={item}>
                    {recordLabel(item, t, list)}
                  </option>
                ))}
              </select>
            </label>
          )}

          {assets && (
            <label className='pa-field'>
              <span>{t('Batch')}</span>
              <input
                name='batch'
                defaultValue={filter.batch ?? ''}
                placeholder={t('Batch')}
              />
            </label>
          )}

          {ledger && !parentID && (
            <label className='pa-field'>
              <span>{t('Parent ID')}</span>
              <input
                type='number'
                min='1'
                name='parent_id'
                defaultValue={filter.parent_id ?? ''}
                placeholder={t('Parent ID')}
              />
            </label>
          )}

          {['keys', 'tasks', 'orders', 'codes'].includes(list) && (
            <label className='pa-field'>
              <span>{t('Token ID')}</span>
              <input
                name='token_id'
                defaultValue={filter.token_id ?? ''}
                type='number'
                min='1'
                placeholder={t('Token ID')}
              />
            </label>
          )}

          {list === 'tasks' && (
            <label className='pa-field'>
              <span>{t('Model')}</span>
              <input
                name='model'
                defaultValue={filter.model ?? ''}
                placeholder={t('Model')}
              />
            </label>
          )}

          {list === 'keys' && (
            <>
              <label className='pa-field'>
                <span>{t('Minimum balance (USD)')}</span>
                <input
                  inputMode='decimal'
                  name='min_usd'
                  defaultValue={filter.min_usd ?? ''}
                  placeholder='0'
                />
              </label>
              <label className='pa-field'>
                <span>{t('Maximum balance (USD)')}</span>
                <input
                  inputMode='decimal'
                  name='max_usd'
                  defaultValue={filter.max_usd ?? ''}
                  placeholder='100'
                />
              </label>
            </>
          )}

          <label className='pa-field'>
            <span>{t('Start time')} (UTC+8)</span>
            <input
              type='datetime-local'
              name='from'
              defaultValue={filter.from ?? ''}
              aria-label={t('Start time')}
            />
          </label>
          <label className='pa-field'>
            <span>{t('End time')} (UTC+8)</span>
            <input
              type='datetime-local'
              name='to'
              defaultValue={filter.to ?? ''}
              aria-label={t('End time')}
            />
          </label>

          {list === 'keys' && (
            <div className='pa-row pa-span'>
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
            </div>
          )}

          <div className='pa-row pa-span'>
            <button type='submit' className='pa-btn pa-primary'>
              <Search />
              {t('Search')}
            </button>
            <button type='reset' className='pa-btn pa-quiet'>
              {t('Reset filters')}
            </button>
          </div>
        </form>
      )}

      {error && (
        <p role='alert'>
          {t('Could not load records. Refresh to retry.')}{' '}
          <button type='button' className='pa-btn' onClick={reload}>
            {t('Refresh')}
          </button>
        </p>
      )}
      {!params && <p role='alert'>{t('Check the time and balance ranges.')}</p>}
      {params && loading && !data && !error && (
        <p className='pa-muted' role='status'>
          {t('Loading...')}
        </p>
      )}
      {loading && data && (
        <p className='pa-muted pa-updating' role='status'>
          {t('Updating...')}
        </p>
      )}
      {data?.rows.length === 0 && list !== 'entrances' && (
        <p className='pa-muted'>{t('No results')}</p>
      )}

      {data && data.rows.length > 0 && (
        <>
          {list === 'accounts' && renderAccountsRows()}
          {assets && renderAssetRows()}
          {list === 'entries' && (
            <LedgerTable rows={data.rows} rate={rate} t={t} stale={stale} />
          )}
          {list === 'entrances' && renderEntranceTable()}
          {(list === 'orders' ||
            list === 'tasks' ||
            list === 'channels' ||
            list === 'audit') && (
            <ReportTable
              list={list}
              rows={data.rows}
              parentID={parentID}
              t={t}
              rate={rate}
              stale={stale}
              onSelect={props.select}
              onBind={bind}
              onCheckOrder={
                account && summary
                  ? (id, status) => setSelection({ kind: 'order', id, status })
                  : undefined
              }
            />
          )}
        </>
      )}

      {data?.origin !== undefined &&
        (editingEntrance || data.rows.length === 0) &&
        props.renderEntrance(data.origin, data.rows[0])}

      {data && data.total > pageSize && (
        <div className='pa-pager'>
          <button
            type='button'
            className='pa-btn'
            disabled={page <= 1 || loading}
            onClick={() => setPage((p) => p - 1)}
            aria-label={t('Previous page')}
          >
            <ChevronLeft />
            {t('Previous page')}
          </button>
          <span className='pa-muted'>
            {page} / {Math.ceil(data.total / pageSize)}
          </span>
          <button
            type='button'
            className='pa-btn'
            disabled={page * pageSize >= data.total || loading}
            onClick={() => setPage((p) => p + 1)}
            aria-label={t('Next page')}
          >
            {t('Next page')}
            <ChevronRight />
          </button>
        </div>
      )}
    </>
  )
}
