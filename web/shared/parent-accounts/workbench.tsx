import {
  AlertCircle,
  AlertTriangle,
  ArrowLeft,
  ChevronRight,
  KeyRound,
  RefreshCw,
  ShieldCheck,
  Wallet,
} from 'lucide-react'
import { useEffect, useState, type ReactElement } from 'react'

import { Adjustment } from './adjustment'
import { Amount } from './amount'
import {
  accountReady,
  canRetrySync,
  pageSchema,
  readParent,
  safeRow,
  type AccountRow,
  type ParentAPI,
  type RecordRow,
  type Submit,
  type Summary,
  type Text,
} from './api'
import { syncLabel } from './labels'
import { LedgerTable } from './ledger-table'
import type { useAdjustment } from './use-adjustment'

type WorkbenchProps = {
  api: ParentAPI['api']
  t: Text
  account: AccountRow
  summary?: Summary
  summaryError?: boolean
  refresh: number
  submit: Submit
  verify: ParentAPI['verify']
  onRefresh: () => void
  adjustment: ReturnType<typeof useAdjustment>
  summaryLoading: boolean
  onOpenLedger: () => void
  onOpenAssets: () => void
  onOpenChannels: () => void
  onOpenSetupCode: () => void
  focusFunding?: boolean
  onFocusedFunding?: () => void
  mobileFunding: boolean
  onMobileFundingChange: (open: boolean) => void
  showBreakdown: boolean
  showRaw: boolean
  onShowRawChange: (next: boolean) => void
}

export function BalanceBreakdown(props: {
  account: AccountRow
  summary: Summary
  showRaw: boolean
  onShowRawChange: (next: boolean) => void
  submit: Submit
  t: Text
}): ReactElement {
  const { account, summary, t } = props
  const items: [string, string][] = [
    [t('Wallet quota'), summary.wallet_quota],
    [t('Usable quota'), summary.usable_quota],
    [t('Held quota'), summary.held_quota],
    [t('Cumulative net usage'), summary.used_quota],
  ]
  return (
    <section
      className='pa-breakdown'
      aria-label={t('Balance details')}
    >
      <dl className='pa-summary pa-summary-compact'>
        {items.map(([label, raw]) => (
          <div key={label}>
            <dt>{label}</dt>
            <dd>
              <Amount raw={raw} rate={summary} t={t} />
            </dd>
          </div>
        ))}
      </dl>
      <div className='pa-breakdown-foot'>
        <label className='pa-check'>
          <input
            type='checkbox'
            checked={props.showRaw}
            onChange={(e) => props.onShowRawChange(e.target.checked)}
          />
          {t('Show raw quota')}
        </label>
        <button
          type='button'
          className='pa-btn pa-quiet'
          onClick={() =>
            props.submit(
              'reconcile',
              { parent_id: account.id },
              `${t('Reconcile balances')} · ${account.name} · #${account.id}`
            )
          }
        >
          <RefreshCw />
          {t('Reconcile balances')}
        </button>
      </div>
    </section>
  )
}

export function Workbench(props: WorkbenchProps): ReactElement {
  const { api, t, account, summary } = props
  const [recent, setRecent] = useState<RecordRow[]>()
  const [recentError, setRecentError] = useState(false)
  const [recentRetry, setRecentRetry] = useState(0)
  const [lastAccountId, setLastAccountId] = useState(account.id)

  if (lastAccountId !== account.id) {
    setLastAccountId(account.id)
    setRecent(undefined)
    setRecentError(false)
  }

  useEffect(() => {
    setRecent(undefined)
    setRecentError(false)
    const controller = new AbortController()
    readParent(
      api,
      'entries',
      { parent_id: account.id, page: 1, limit: 5 },
      controller.signal
    )
      .then((raw) => {
        if (controller.signal.aborted) return
        const parsed = pageSchema.parse(raw)
        setRecent(parsed.items.map((item) => safeRow(item)))
      })
      .catch(() => {
        if (!controller.signal.aborted) setRecentError(true)
      })
    return () => controller.abort()
  }, [api, account.id, props.refresh, recentRetry])

  const alerts: ReactElement[] = []
  if (summary?.blocked) {
    alerts.push(
      <div key='blocked' className='pa-banner pa-banner-danger' role='alert'>
        <AlertTriangle />
        <span className='pa-flex'>
          {t('Balance discrepancy. Funding operations are suspended.')}
        </span>
        <button
          type='button'
          className='pa-btn'
          onClick={() =>
            props.submit(
              'reconcile',
              { parent_id: account.id },
              `${t('Reconcile balances')} · ${account.name} · #${account.id}`
            )
          }
        >
          <RefreshCw />
          {t('Reconcile balances')}
        </button>
      </div>
    )
  }
  if (account.frozen) {
    alerts.push(
      <div key='frozen' className='pa-banner pa-banner-danger' role='alert'>
        <AlertTriangle />
        <span className='pa-flex'>
          {canRetrySync(account)
            ? syncLabel(account, t)
            : t('Management frozen')}
        </span>
        {canRetrySync(account) && (
          <button
            type='button'
            className='pa-btn'
            onClick={() =>
              props.submit(
                'sync',
                { parent_id: account.id, version: account.version },
                `${t('Retry sync')} · ${account.name}`
              )
            }
          >
            <RefreshCw />
            {t('Retry sync')}
          </button>
        )}
      </div>
    )
  }
  if (account.tokens_disabled) {
    alerts.push(
      <div key='tokens' className='pa-banner pa-banner-danger' role='alert'>
        <AlertTriangle />
        <span className='pa-flex'>{t('All child keys disabled')}</span>
      </div>
    )
  }
  if (account.channel_conflict) {
    alerts.push(
      <div key='conflict' className='pa-banner pa-banner-warn' role='alert'>
        <AlertCircle />
        <span className='pa-flex'>
          {t('Channel ownership changed. Review the current binding.')}
          {account.pending_channel_id ? ` (${account.pending_channel_id})` : ''}
        </span>
        <button
          type='button'
          className='pa-btn'
          onClick={props.onOpenChannels}
        >
          {t('Review channel')}
        </button>
      </div>
    )
  } else if (!account.frozen && !accountReady(account)) {
    alerts.push(
      <div key='sync' className='pa-banner pa-banner-warn' role='status'>
        <AlertCircle />
        <span className='pa-flex'>
          {t('Sync status')} · {syncLabel(account, t)}
        </span>
        {canRetrySync(account) && (
          <button
            type='button'
            className='pa-btn'
            onClick={() =>
              props.submit(
                'sync',
                { parent_id: account.id, version: account.version },
                `${t('Retry sync')} · ${account.name}`
              )
            }
          >
            <RefreshCw />
            {t('Retry sync')}
          </button>
        )}
      </div>
    )
  }
  if (account.funds_ready === false && !account.frozen) {
    alerts.push(
      <div key='funds' className='pa-banner pa-banner-warn' role='status'>
        <KeyRound />
        <span className='pa-flex'>
          {t(
            'Funds password not set yet. Issue a setup code after verifying the recipient.'
          )}
        </span>
        <button
          type='button'
          className='pa-btn'
          onClick={props.onOpenSetupCode}
        >
          {t('Issue setup code')}
        </button>
      </div>
    )
  }

  const { receipt, pending } = props.adjustment
  const canOpenFunding = Boolean(summary || pending || receipt)
  const funding = canOpenFunding && (
    <Adjustment
      t={t}
      account={account}
      summary={summary}
      summaryLoading={props.summaryLoading}
      summaryError={props.summaryError}
      onRefresh={props.onRefresh}
      verify={props.verify}
      adjustment={props.adjustment}
      autoFocusAmount={props.focusFunding}
      onFocusedAmount={props.onFocusedFunding}
    />
  )

  return (
    <div className='pa-workbench' data-funding={props.mobileFunding && canOpenFunding}>
      {props.showBreakdown && summary && (
        <BalanceBreakdown
          account={account}
          summary={summary}
          showRaw={props.showRaw}
          onShowRawChange={props.onShowRawChange}
          submit={props.submit}
          t={t}
        />
      )}

      {alerts.length > 0 && <div className='pa-banners'>{alerts}</div>}

      {props.summaryError && !canOpenFunding && (
        <p role='alert'>
          {t('Could not load records. Refresh to retry.')}{' '}
          <button type='button' className='pa-btn' onClick={props.onRefresh}>
            {t('Refresh')}
          </button>
        </p>
      )}

      {summary && (
        <dl className='pa-stats pa-summary' aria-label={t('Account summary')}>
          <div>
            <dt>{t('Available quota')}</dt>
            <dd>
              <Amount raw={summary.available_quota} rate={summary} t={t} />
            </dd>
          </div>
          <div>
            <dt>{t('Child key balance')}</dt>
            <dd>
              <Amount raw={summary.key_quota} rate={summary} t={t} />
            </dd>
          </div>
          <div>
            <dt>{t('Pending redemption')}</dt>
            <dd>
              <Amount raw={summary.pending_quota} rate={summary} t={t} />
            </dd>
          </div>
          <div>
            <dt>{t('Today net usage')}</dt>
            <dd>
              {summary.today_used_quota !== undefined ? (
                <Amount raw={summary.today_used_quota} rate={summary} t={t} />
              ) : (
                <span className='pa-muted'>—</span>
              )}
            </dd>
          </div>
        </dl>
      )}

      <div className='pa-mobile-launch'>
        <button
          type='button'
          className='pa-btn pa-primary'
          disabled={!canOpenFunding}
          onClick={() => props.onMobileFundingChange(true)}
        >
          <ShieldCheck />
          {pending ? t('Check ledger by reference') : t('Deposit')}
        </button>
        <button
          type='button'
          className='pa-btn pa-tint'
          onClick={props.onOpenAssets}
        >
          <Wallet />
          {t('View assets')}
        </button>
      </div>

      <div className='pa-dual'>
        <div className='pa-dual-main'>
          <div className='pa-line pa-section-head'>
            <h2>{t('Recent ledger')}</h2>
            <span className='pa-flex' />
            <button
              type='button'
              className='pa-textlink'
              onClick={props.onOpenLedger}
            >
              {t('All ledger')}
              <ChevronRight />
            </button>
          </div>

          {recentError && (
            <p role='alert'>
              {t('Could not load records. Refresh to retry.')}{' '}
              <button
                type='button'
                className='pa-btn'
                onClick={() => setRecentRetry((v) => v + 1)}
              >
                {t('Refresh')}
              </button>
            </p>
          )}
          {!recent && !recentError && (
            <p className='pa-muted' role='status'>
              {t('Loading...')}
            </p>
          )}
          {recent && recent.length === 0 && (
            <p className='pa-muted'>{t('No results')}</p>
          )}
          {recent && recent.length > 0 && (
            <LedgerTable rows={recent} rate={summary} t={t} recent />
          )}
        </div>

        <aside className='pa-dual-rail' aria-label={t('Adjust balance')}>
          <button
            type='button'
            className='pa-textlink pa-fund-back'
            onClick={() => props.onMobileFundingChange(false)}
          >
            <ArrowLeft />
            {t('Back to workbench')}
          </button>
          {funding}
          {!canOpenFunding && props.summaryLoading && (
            <p className='pa-muted' role='status'>
              {t('Loading...')}
            </p>
          )}
        </aside>
      </div>
    </div>
  )
}
