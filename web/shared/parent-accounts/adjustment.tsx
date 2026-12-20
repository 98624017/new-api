import {
  AlertCircle,
  AlertTriangle,
  ArrowRight,
  Check,
  Pencil,
  RefreshCw,
  Search,
  ShieldCheck,
} from 'lucide-react'
import { useEffect, useRef, useState, type ReactElement } from 'react'

import { Amount, FundingFields } from './amount'
import {
  balance,
  generateAdjustmentReference,
  type AccountRow,
  type ParentAPI,
  type Summary,
  type Text,
} from './api'
import { beijingTime } from './billing-time'
import { recordLabel } from './labels'
import { amountDisplay, unitOf } from './money'
import { OrderNumber } from './order-number'
import { Tabs } from './tabs'
import {
  referencePattern,
  type AdjustmentOrder,
  type useAdjustment,
} from './use-adjustment'
import { fundingLabel, useFunding } from './use-funding'

type Props = {
  account: AccountRow
  t: Text
  verify: ParentAPI['verify']
  adjustment: ReturnType<typeof useAdjustment>
  summary?: Summary
  summaryError?: boolean
  summaryLoading: boolean
  onRefresh: () => void
  autoFocusAmount?: boolean
  onFocusedAmount?: () => void
}

export function Adjustment(props: Props): ReactElement {
  const { account, t, summary, adjustment } = props
  const { pending, receipt, busy, error } = adjustment
  const generation = useRef(0)
  const [verificationError, setVerificationError] = useState('')
  const entry = pending?.entry
  const delta = balance.safeParse(entry?.available_delta)

  useEffect(() => {
    const bump = () => {
      generation.current++
    }
    const hide = () => {
      if (document.hidden) bump()
    }
    document.addEventListener('visibilitychange', hide)
    window.addEventListener('pagehide', bump)
    return () => {
      bump()
      document.removeEventListener('visibilitychange', hide)
      window.removeEventListener('pagehide', bump)
    }
  }, [])

  function verifyOrder(order: AdjustmentOrder): void {
    if (busy) return
    setVerificationError('')
    const version = ++generation.current
    const description = [
      account.name,
      `#${account.id}`,
      recordLabel(order.body.action, t),
      order.changeText,
      order.body.reference,
      order.body.reason,
    ].join(' · ')
    void props
      .verify(
        async () => {
          if (version !== generation.current || document.hidden) {
            throw new Error(t('Operation expired. Please verify again.'))
          }
          await adjustment.submit(order)
        },
        { title: t('Security verification'), description }
      )
      .catch(() => {
        if (version === generation.current) {
          setVerificationError(t('Operation expired. Please verify again.'))
        }
      })
  }

  return (
    <div className='pa-fundform'>
      <div className='pa-line pa-fundform-head'>
        <h2>{t('Adjust balance')}</h2>
        <span className='pa-flex' />
        <span className='pa-foraccount'>
          {account.name} · #{account.id}
        </span>
      </div>
      {pending && (
        <section className='pa-pending-box' role='alert'>
          <div className='pa-line'>
            <AlertCircle />
            <strong>{t('Adjustment outcome pending verification')}</strong>
          </div>
          <OrderNumber value={pending.reference} label t={t} />
          {adjustment.memoryOnly && (
            <p>
              {t(
                'This reference is only available on this page. Copy it before leaving.'
              )}
            </p>
          )}
          {pending.order && (
            <p>
              {recordLabel(pending.order.body.action, t)} ·{' '}
              {pending.order.changeText} · {pending.order.body.reason}
            </p>
          )}
          {entry && (
            <div className='pa-pending-entry'>
              <strong>
                {pending.order
                  ? t(
                      'This reference has different ledger details. Check the original transaction.'
                    )
                  : t('Check the original transaction before retrying.')}
              </strong>
              <span>
                {recordLabel(String(entry.action ?? ''), t)} ·{' '}
                {delta.success && (
                  <Amount
                    raw={delta.data}
                    rate={summary}
                    t={t}
                    compact
                    signed
                  />
                )}{' '}
                · {String(entry.note ?? '')} · {beijingTime(entry.created_at)}
              </span>
            </div>
          )}
          {pending.missing && (
            <p role='status'>
              {t(
                'No matching entry was found yet. Do not assume failure; verify before retrying with the same reference.'
              )}
            </p>
          )}
          <div className='pa-row'>
            <button
              type='button'
              className='pa-btn'
              disabled={!!busy}
              onClick={() => void adjustment.lookup()}
            >
              <Search />
              {busy === 'lookup'
                ? t('Loading...')
                : t('Check ledger by reference')}
            </button>
            {pending.order && pending.missing && (
              <button
                type='button'
                className='pa-btn pa-quiet'
                disabled={
                  !!busy || !summary || summary.blocked || props.summaryLoading
                }
                onClick={() => pending.order && verifyOrder(pending.order)}
              >
                <RefreshCw />
                {t('Retry with same reference')}
              </button>
            )}
            {entry && (
              <button
                type='button'
                className='pa-btn pa-quiet'
                disabled={!!busy}
                onClick={() => adjustment.resolve()}
              >
                <Check />
                {t('I have checked the original transaction')}
              </button>
            )}
          </div>
        </section>
      )}
      {receipt && !busy && !pending && !error && (
        <section
          className={
            props.summaryError
              ? 'pa-banner pa-banner-warn'
              : 'pa-banner pa-banner-ok'
          }
          role='status'
        >
          <Check />
          <div className='pa-flex'>
            <strong>
              {props.summaryError
                ? t('Posted to ledger, but balance refresh failed.')
                : `${recordLabel(receipt.body.action, t)} · ${receipt.changeText}`}
            </strong>
            <div>
              <OrderNumber value={receipt.body.reference} label t={t} />
            </div>
          </div>
        </section>
      )}
      {props.summaryError && (
        <button
          type='button'
          className='pa-btn'
          disabled={props.summaryLoading}
          onClick={props.onRefresh}
        >
          <RefreshCw />
          {t('Refresh balance')}
        </button>
      )}
      {(verificationError || error) && (
        <p role='alert'>{verificationError || error}</p>
      )}
      {summary && !pending && (
        <AdjustmentForm
          key={receipt?.body.reference}
          t={t}
          account={account}
          summary={summary}
          memoryOnly={adjustment.memoryOnly}
          submitting={!!busy || props.summaryLoading}
          onSubmit={verifyOrder}
          autoFocusAmount={props.autoFocusAmount}
          onFocusedAmount={props.onFocusedAmount}
        />
      )}
    </div>
  )
}

function AdjustmentForm(props: {
  t: Text
  account: AccountRow
  summary: Summary
  memoryOnly: boolean
  submitting: boolean
  onSubmit: (order: AdjustmentOrder) => void
  autoFocusAmount?: boolean
  onFocusedAmount?: () => void
}): ReactElement {
  const { account: a, t, summary, submitting } = props
  const perUnit = summary.points_per_unit
  const unavailable = summary.blocked || !unitOf(summary) || !perUnit
  const defaultDepositReason = t('Agent payment received')
  const options = {
    deposit: t('Payment received'),
    credit: t('Credit adjustment'),
    debit: t('Debit adjustment'),
  } as const

  const [action, setAction] = useState<'deposit' | 'credit' | 'debit'>(
    'deposit'
  )
  const [autoRef] = useState<string>(() => generateAdjustmentReference())
  const [manualRefMode, setManualRefMode] = useState(false)
  const [manualRef, setManualRef] = useState('')
  const [reason, setReason] = useState(defaultDepositReason)
  const [reasonTouched, setReasonTouched] = useState(false)
  const [error, setError] = useState('')
  const amountInputRef = useRef<HTMLInputElement | null>(null)
  const funding = useFunding(summary)
  const { autoFocusAmount, onFocusedAmount } = props

  useEffect(() => {
    if (autoFocusAmount && !submitting && amountInputRef.current) {
      amountInputRef.current.focus()
      onFocusedAmount?.()
    }
  }, [autoFocusAmount, onFocusedAmount, submitting])

  function switchAction(next: 'deposit' | 'credit' | 'debit'): void {
    if (submitting || next === action) return
    setAction(next)
    setError('')
    if (next === 'deposit') {
      if (!reason.trim()) {
        setReason(defaultDepositReason)
        setReasonTouched(false)
      }
    } else if (!reasonTouched || reason === defaultDepositReason) {
      setReason('')
      setReasonTouched(false)
    }
  }

  const amount = funding.amount
  const activeReference = manualRefMode ? manualRef.trim() : autoRef
  const quota = BigInt(amount?.raw ?? '0')
  const deltaQuota = action === 'debit' ? -quota : quota
  const currentAvail = BigInt(summary.available_quota)
  const projectedAvail = amount ? currentAvail + deltaQuota : currentAvail
  const debitShortfall = amount !== undefined && projectedAvail < 0n
  let changeColor = ''
  if (deltaQuota > 0n) changeColor = 'pa-positive'
  if (debitShortfall) changeColor = 'pa-danger'
  const change = amount
    ? `${action === 'debit' ? '−' : '+'}${fundingLabel(amount.raw, amount.points, summary, t)}`
    : ''
  const changeUsd = amount
    ? (amountDisplay(amount.raw, summary)?.usd ?? `${amount.raw} quota`)
    : ''

  function handleSubmit(e: React.FormEvent<HTMLFormElement>): void {
    e.preventDefault()
    if (unavailable || submitting) return
    setError('')
    const validated = funding.validate()
    if (!validated) return
    if (!referencePattern.test(activeReference)) {
      setError(t('8 to 64 letters, digits, hyphens or underscores'))
      return
    }
    const trimmedReason = reason.trim()
    if (!trimmedReason) {
      setError(t('Enter a reason for this transaction.'))
      return
    }
    if (debitShortfall) {
      setError(t('Available quota is insufficient for this debit.'))
      return
    }
    props.onSubmit({
      body: {
        parent_id: a.id,
        action,
        points: validated.points,
        reference: activeReference,
        reason: trimmedReason,
        rate_version: summary.rate_version,
      },
      delta: String(deltaQuota),
      changeText: change,
    })
  }

  const buttonLabel =
    action === 'deposit'
      ? `${t('Confirm deposit')}${changeUsd ? ` ${changeUsd}` : ''}`
      : `${t('Confirm')} · ${options[action]}${changeUsd ? ` ${action === 'debit' ? '−' : '+'}${changeUsd}` : ''}`

  return (
    <Tabs
      label={t('Transaction type')}
      options={options}
      value={action}
      onChange={switchAction}
      disabled={submitting}
      segmented
    >
      <form className='pa-fund-fields' onSubmit={handleSubmit}>
        <div className='pa-pair'>
          <FundingFields
            t={t}
            funding={funding}
            disabled={unavailable || submitting}
            amountInputRef={amountInputRef}
          />
        </div>

        <div className='pa-ref-head'>
          <span className='pa-field-label'>{t('Original reference')}</span>
          <span className='pa-flex' />
          <button
            type='button'
            className='pa-textlink'
            disabled={submitting}
            onClick={() => {
              setManualRefMode((prev) => !prev)
              setError('')
            }}
          >
            <Pencil />
            {manualRefMode ? t('Use auto reference') : t('Manual reference')}
          </button>
        </div>

        {manualRefMode ? (
          <input
            name='reference'
            required
            maxLength={64}
            pattern='(?:[A-Za-z0-9_]|-){8,64}'
            title={t('8 to 64 letters, digits, hyphens or underscores')}
            placeholder={t('Enter payment or adjustment reference')}
            aria-label={t('Original reference')}
            disabled={unavailable || submitting}
            value={manualRef}
            onChange={(e) => {
              setManualRef(e.target.value)
              setError('')
            }}
          />
        ) : (
          <div className='pa-refbox'>
            <code>{autoRef}</code>
            <span className='pa-flex' />
            <span className='pa-muted'>{t('Auto-generated')}</span>
          </div>
        )}

        {props.memoryOnly && referencePattern.test(activeReference) && (
          <div className='pa-pending-box' role='alert' key={activeReference}>
            <span>
              {t(
                'This browser cannot save the reference. Copy it before submitting.'
              )}
            </span>
            <OrderNumber value={activeReference} t={t} />
            <label className='pa-check'>
              <input type='checkbox' required disabled={submitting} />
              {t('I have saved this reference.')}
            </label>
          </div>
        )}

        <label className='pa-field'>
          <span>
            {action === 'deposit' ? t('Deposit reason') : t('Reason')}
          </span>
          <input
            name='reason'
            required
            maxLength={160}
            disabled={unavailable || submitting}
            value={reason}
            placeholder={
              action === 'deposit'
                ? defaultDepositReason
                : t('Enter adjustment reason')
            }
            onChange={(e) => {
              setReason(e.target.value)
              setReasonTouched(true)
              setError('')
            }}
          />
        </label>

        <div className='pa-pre'>
          <div className='pa-line'>
            <span className='pa-muted'>
              {action === 'debit' ? t('This debit') : t('This credit')}
            </span>
            <span className='pa-flex' />
            <b className={changeColor}>{change || '—'}</b>
          </div>
          <div className='pa-line'>
            <span className='pa-muted'>{t('Available quota')}</span>
            <span className='pa-flex' />
            <span className='pa-pre-val'>
              <Amount
                raw={summary.available_quota}
                rate={summary}
                t={t}
                compact
              />
            </span>
            {amount && (
              <>
                <ArrowRight className='pa-arrow' />
                <b className={debitShortfall ? 'pa-danger' : ''}>
                  <Amount raw={projectedAvail} rate={summary} t={t} compact />
                </b>
              </>
            )}
          </div>
        </div>

        {debitShortfall && (
          <p role='alert'>
            <AlertTriangle />{' '}
            {t('Available quota is insufficient for this debit.')}
          </p>
        )}
        {error && <p role='alert'>{error}</p>}

        <div className='pa-confirm'>
          <button
            className='pa-btn pa-primary pa-fill'
            type='submit'
            disabled={unavailable || submitting || debitShortfall}
          >
            <ShieldCheck />
            {submitting ? t('Loading...') : buttonLabel}
          </button>
        </div>
      </form>
    </Tabs>
  )
}
