import {
  Archive,
  ArchiveRestore,
  ArrowLeft,
  Check,
  KeyRound,
  Pause,
  Play,
  Plus,
  RefreshCw,
  X,
} from 'lucide-react'
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type ReactElement,
} from 'react'

import { Amount, FundingFields } from './amount'
import {
  readParent,
  verifiedRequest,
  type Account,
  type ParentAPI,
  type Summary,
} from './api'
import { CurrentKey } from './current-key'
import { KeyOrderSummary } from './key-order-summary'
import {
  canCopyReceipt,
  keyActions,
  parseKeyOrder,
  prepareKeyOrder,
  type ChildKey,
  type KeyAction,
  type KeyDraft,
  type KeyOrder,
} from './key-orders'
import { recordLabel } from './labels'
import { fundingAmount, orderRateOf, unitOf } from './money'
import { OrderNumber } from './order-number'
import { fundingLabel, useFunding } from './use-funding'

export type KeySelection =
  | { kind: 'issue' }
  | { kind: 'manage'; key: ChildKey }
  | { kind: 'order'; id: string; status: string }

type Props = ParentAPI & {
  account: Account
  summary: Summary
  selection: KeySelection
  onBack: (status?: KeyOrder['status']) => void
  onPosted: () => void
}

const icons = {
  issue_key: KeyRound,
  add: Plus,
  pause: Pause,
  resume: Play,
  reset: RefreshCw,
  archive: Archive,
  unarchive: ArchiveRestore,
}

export function KeyManager(props: Props): ReactElement {
  const { t, api, account, summary, selection } = props
  const key = selection.kind === 'manage' ? selection.key : undefined
  const [action, setAction] = useState<KeyAction | null>(
    selection.kind === 'issue' ? 'issue_key' : null
  )
  const [order, setOrder] = useState<KeyOrder>()
  const [unknown, setUnknown] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const request = useRef<AbortController | null>(null)
  const draft = useRef<KeyDraft | null>(null)
  const funding = useFunding(summary)
  const blocked = account.frozen || account.tokens_disabled
  const canFund =
    !!summary.issuance_enabled &&
    !!unitOf(summary) &&
    !!summary.points_per_unit &&
    !summary.blocked &&
    !blocked
  const canCopy =
    key &&
    !blocked &&
    ['active', 'exhausted', 'paused'].includes(key.status) &&
    (!key.expires_at || key.expires_at > Date.now() / 1000)
  // 只有单项订单可以用当前的验证摘要提交、关闭或取密。
  const item = order?.count === 1 ? order.items[0] : undefined
  const orderRate = order ? orderRateOf(order.rate_version, summary) : summary
  const parent = { parent_id: account.id, version: account.version }
  const accountLabel = `${account.name} · #${account.id}`
  const orderID =
    order?.order_id ?? (selection.kind === 'order' ? selection.id : '')

  function requestSignal(): AbortSignal {
    request.current?.abort()
    request.current = new AbortController()
    setError('')
    return request.current.signal
  }

  useEffect(() => () => request.current?.abort(), [])

  async function prepare(
    nextAction: KeyAction,
    form?: FormData
  ): Promise<void> {
    if (busy) return
    const needsAmount = nextAction === 'issue_key' || nextAction === 'add'
    const amount = needsAmount ? funding.validate() : undefined
    if (needsAmount && (!amount || !canFund)) return
    setAction(nextAction)
    const fields = {
      ...parent,
      action: nextAction,
      rate_version: summary.rate_version,
      items: [
        {
          ...(key
            ? { token_id: key.id }
            : { note: String(form?.get('note') ?? '').trim() }),
          ...(nextAction === 'reset' && key
            ? { config_version: key.config_version }
            : {}),
          ...(amount ? { points: amount.points } : {}),
        },
      ],
    }
    if (
      !draft.current ||
      JSON.stringify({ ...draft.current, request_id: undefined }) !==
        JSON.stringify(fields)
    ) {
      draft.current = { ...fields, request_id: crypto.randomUUID() }
    }
    const signal = requestSignal()
    setBusy(true)
    try {
      const next = await prepareKeyOrder(api, draft.current, signal)
      if (amount && next.total_quota !== amount.raw) {
        throw new Error('Unexpected key order amount')
      }
      if (!signal.aborted) setOrder(next)
    } catch {
      if (!signal.aborted) {
        if (!form) setAction(null)
        setError(
          t(
            'Could not prepare order. Check the amount and available quota, then refresh.'
          )
        )
      }
    } finally {
      if (!signal.aborted) setBusy(false)
    }
  }

  const lookup = useCallback(
    async (onRecovered?: () => void) => {
      if (!orderID) return
      const signal = requestSignal()
      setBusy(true)
      try {
        const raw = await readParent(
          api,
          'order',
          { parent_id: account.id, order_id: orderID },
          signal
        )
        if (signal.aborted) return
        const result = parseKeyOrder(raw, account.id, orderID)
        setOrder(result)
        setUnknown(false)
        if (result.status === 'posted') onRecovered?.()
      } catch {
        if (!signal.aborted) {
          setError(t('Could not load records. Refresh to retry.'))
        }
      } finally {
        if (!signal.aborted) setBusy(false)
      }
    },
    [api, orderID, account.id, t]
  )

  useEffect(() => {
    if (selection.kind === 'order') void lookup()
  }, [selection, lookup])

  const debit =
    order && item?.points
      ? fundingLabel(order.total_quota, item.points, orderRate, t)
      : ''
  function finish(operation: 'order-commit' | 'order-close'): void {
    if (!order || !item || busy || unknown || document.hidden) return
    const signal = requestSignal()
    const text =
      operation === 'order-close'
        ? t('Close order')
        : recordLabel(order.action, t)
    const description = [
      text,
      accountLabel,
      item.mask,
      item.note,
      item.token_id ? `${t('Token ID')} ${item.token_id}` : '',
      debit && operation === 'order-commit' ? `−${debit}` : '',
      orderID,
    ]
      .filter(Boolean)
      .join(' · ')
    void props
      .verify(
        async () => {
          if (signal.aborted || document.hidden) return
          setBusy(true)
          try {
            const raw = await verifiedRequest(
              api,
              operation,
              { ...parent, order_id: orderID },
              signal
            )
            if (signal.aborted) return
            const result = parseKeyOrder(raw, account.id, orderID)
            if (
              result.count !== 1 ||
              result.action !== order.action ||
              result.total_quota !== order.total_quota ||
              result.items[0].points !== item.points ||
              (item.token_id && result.items[0].token_id !== item.token_id) ||
              (debit && result.rate_version !== order.rate_version)
            ) {
              throw new Error('Unexpected order response')
            }
            setOrder(result)
            if (result.status === 'posted') props.onPosted()
          } catch {
            if (signal.aborted) return
            setUnknown(true)
            setError(t('Check the original transaction before retrying.'))
          } finally {
            if (!signal.aborted) setBusy(false)
          }
        },
        { title: t('Security verification'), description }
      )
      .catch(() => {
        if (!signal.aborted) {
          setError(t('Operation expired. Please verify again.'))
        }
      })
  }

  const posted = order?.status === 'posted'
  const exactQuote =
    item?.points &&
    fundingAmount({ usd: false, value: item.points }, orderRate)?.raw ===
      item.quota
  const maySubmit =
    order?.status === 'prepared' &&
    !unknown &&
    (!blocked || order.action === 'pause') &&
    ((canFund && exactQuote && order.rate_version === summary.rate_version) ||
      !['add', 'issue_key'].includes(order.action))
  const title = action ?? order?.action
  return (
    <section className='pa-key'>
      <div className='pa-row'>
        <button
          type='button'
          onClick={() => props.onBack(order?.status)}
          aria-label={t('Back')}
          title={t('Back')}
        >
          <ArrowLeft />
        </button>
        <strong>{title ? recordLabel(title, t) : t('Child keys')}</strong>
        <span className='pa-muted'>{accountLabel}</span>
      </div>
      {key && !posted && (
        <div className='pa-row'>
          <strong>{key.note}</strong>
          <span>
            #{key.id} · {key.mask}
          </span>
          <span>{recordLabel(key.status, t)}</span>
          {key.archived && <span>{t('Archived')}</span>}
          <span>
            {t('Remaining quota')} ·{' '}
            <Amount raw={key.remain_quota} rate={summary} t={t} />
          </span>
        </div>
      )}
      {key && !action && !order && (
        <>
          {key.status === 'lost' && (
            <p className='pa-danger'>
              {t('Reset this key before resuming it.')}
            </p>
          )}
          <div className='pa-row'>
            {canCopy && <CurrentKey {...props} target={key} />}
            {keyActions(account, key, canFund).map((next) => {
              const Icon = icons[next]
              return (
                <button
                  type='button'
                  key={next}
                  className={next === 'reset' ? 'pa-danger' : ''}
                  onClick={() => {
                    setError('')
                    if (next === 'add') setAction(next)
                    else void prepare(next)
                  }}
                >
                  <Icon />
                  {recordLabel(next, t)}
                </button>
              )
            })}
          </div>
        </>
      )}
      {(action === 'issue_key' || action === 'add') && !order && (
        <form
          className='pa-form'
          onSubmit={(e) => {
            e.preventDefault()
            void prepare(action, new FormData(e.currentTarget))
          }}
        >
          <FundingFields
            t={t}
            funding={funding}
            add={action === 'add'}
            disabled={busy || !canFund}
          />
          {!key && (
            <label>
              {t('Note')}
              <input name='note' disabled={busy} maxLength={80} />
            </label>
          )}
          <div className='pa-row pa-span'>
            <button
              type='submit'
              className='pa-primary'
              disabled={busy || !canFund}
            >
              {t('Review order')}
            </button>
          </div>
        </form>
      )}
      {orderID && (
        <div className='pa-row'>
          <OrderNumber key={orderID} value={orderID} t={t} label />
          {!unknown && order && <strong>{recordLabel(order.status, t)}</strong>}
          <button
            type='button'
            onClick={() => void lookup(posted ? undefined : props.onPosted)}
            disabled={busy}
          >
            <RefreshCw />
            {t('Check order')}
          </button>
        </div>
      )}
      {order && (
        <KeyOrderSummary
          accountLabel={accountLabel}
          order={order}
          rate={orderRate}
          t={t}
        />
      )}
      {order && item && (
        <>
          {order.action === 'reset' && maySubmit && (
            <p className='pa-danger'>
              {t(
                'The old key will stop working immediately. Update all devices.'
              )}
            </p>
          )}
          <div className={maySubmit ? 'pa-row pa-confirm' : 'pa-row'}>
            {maySubmit && (
              <button
                type='button'
                className='pa-primary'
                disabled={busy}
                onClick={() => finish('order-commit')}
              >
                <Check />
                {t('Confirm')} · {recordLabel(order.action, t)}
                {debit && ` × ${order.count} · −${debit}`}
              </button>
            )}
            {!blocked && order.status === 'prepared' && !unknown && (
              <button
                type='button'
                disabled={busy}
                onClick={() => finish('order-close')}
              >
                <X />
                {t('Close order')}
              </button>
            )}
            {canCopyReceipt(order, Date.now() / 1000) &&
              !busy &&
              !blocked &&
              !!item.config_version && (
                <CurrentKey
                  {...props}
                  deliveryUntil={
                    order.action === 'issue_key'
                      ? item.delivery_until
                      : undefined
                  }
                  target={{
                    id: item.token_id,
                    config_version: item.config_version,
                    mask: item.mask,
                  }}
                />
              )}
          </div>
        </>
      )}
      {busy && <p role='status'>{t('Loading...')}</p>}
      {error && <p role='alert'>{error}</p>}
    </section>
  )
}
