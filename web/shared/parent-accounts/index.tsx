import {
  ArrowLeft,
  Check,
  Plus,
  Settings,
  Wallet,
  X,
} from 'lucide-react'
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type ReactElement,
  type ReactNode,
} from 'react'

import {
  accountReady,
  accountRowSchema,
  accountSchema,
  pageSchema,
  ParentWriteError,
  readParent,
  readSiteUnit,
  summarySchema,
  writeParent,
  type AccountRow,
  type ParentAPI,
  type RecordRow,
  type Submit,
  type Summary,
  type Text,
} from './api'
import { beijingTime } from './billing-time'
import { CreateAccountForm, SecurityPanel } from './forms'
import { syncLabel } from './labels'
import { unitOf } from './money'
import { Records } from './records'
import { Tabs } from './tabs'
import { useAdjustment } from './use-adjustment'
import { BalanceBreakdown, Workbench } from './workbench'

import './style.css'

type GlobalView = 'accounts' | 'managed' | 'audit' | 'entrances' | 'create'
type DetailTab = 'desk' | 'assets' | 'ledger' | 'security'
type AssetSub = 'keys' | 'codes'
type LedgerSub = 'entries' | 'orders' | 'tasks'
type SecuritySub = 'profile' | 'channels' | 'audit'

type NavigationIntent = {
  parentID: number
  tab: DetailTab
  assetSub?: AssetSub
  assetFilter?: Record<string, string>
  ledgerSub?: LedgerSub
  focusFunding?: boolean
  returnToGlobal?: GlobalView
}

export type ParentAccountsShellSlots = {
  single: boolean
  title: ReactNode
  actions?: ReactNode
  content: ReactNode
}

function EntranceForm(props: {
  origin: string
  entry?: RecordRow
  submit: Submit
  t: Text
}): ReactElement {
  const { origin, t } = props
  if (!origin) {
    return (
      <p role='alert'>
        {t('Set PARENT_MANAGE_ORIGIN to a valid HTTPS origin on the server.')}
      </p>
    )
  }
  return (
    <form
      className='pa-form'
      key={`${origin}-${props.entry?.version ?? 0}`}
      onSubmit={(e) => {
        e.preventDefault()
        const form = new FormData(e.currentTarget)
        const enabled = form.has('enabled')
        const audience = String(form.get('audience'))
        const service_id = String(form.get('service_id'))
        props.submit(
          'entrance',
          {
            origin,
            enabled,
            audience,
            service_id,
            version: Number(props.entry?.version ?? 0),
          },
          [
            origin,
            enabled ? t('Enable') : t('Disable'),
            audience,
            service_id,
          ].join(' · ')
        )
      }}
    >
      <label className='pa-field'>
        <span>{t('Origin')}</span>
        <input readOnly name='origin' value={origin} />
      </label>
      <label className='pa-field'>
        <span>{t('Access audience')}</span>
        <input
          required
          name='audience'
          maxLength={128}
          defaultValue={String(props.entry?.audience ?? '')}
        />
      </label>
      <label className='pa-field'>
        <span>{t('Service ID')}</span>
        <input
          required
          name='service_id'
          maxLength={128}
          defaultValue={String(props.entry?.service_id ?? '')}
        />
      </label>
      <label className='pa-check'>
        <input
          type='checkbox'
          name='enabled'
          defaultChecked={Boolean(props.entry?.enabled)}
        />
        {t('Enabled')}
      </label>
      <div className='pa-span'>
        <button className='pa-btn pa-primary' type='submit'>
          <Check />
          {t('Save changes')}
        </button>
      </div>
    </form>
  )
}

export function ParentAccounts(
  props: ParentAPI & {
    operatorID: number
    initialID?: number
    onSelect: (id?: number) => void
    classic?: boolean
    renderShell?: (slots: ParentAccountsShellSlots) => ReactElement
  }
): ReactElement {
  const { t, api, initialID } = props
  const [globalView, setGlobalView] = useState<GlobalView>('accounts')
  const [managedSub, setManagedSub] = useState<AssetSub>('keys')
  const [detailTab, setDetailTab] = useState<DetailTab>('desk')
  const [assetSub, setAssetSub] = useState<AssetSub>('keys')
  const [ledgerSub, setLedgerSub] = useState<LedgerSub>('entries')
  const [securitySub, setSecuritySub] = useState<SecuritySub>('profile')
  const [securitySection, setSecuritySection] = useState<'setup' | null>(null)
  const [assetInitialFilter, setAssetInitialFilter] = useState<
    Record<string, string> | undefined
  >()

  const [refresh, setRefresh] = useState(0)
  const [account, setAccount] = useState<AccountRow>()
  const [summary, setSummary] = useState<Summary>()
  const [summaryError, setSummaryError] = useState(false)
  const [summaryLoading, setSummaryLoading] = useState(false)
  const [siteUnit, setSiteUnit] = useState('')
  const [showRaw, setShowRaw] = useState(false)
  const [showBreakdown, setShowBreakdown] = useState(false)
  const [mobileFunding, setMobileFunding] = useState(false)
  const [focusFunding, setFocusFunding] = useState(false)
  const [secret, setSecret] = useState<{ code: string; expiresAt?: number }>()
  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')
  const [posting, setPosting] = useState(false)

  const [accountNames, setAccountNames] = useState<Map<number, string>>(
    () => new Map()
  )
  const [restoreAccountID, setRestoreAccountID] = useState<number>()
  const returnGlobalRef = useRef<GlobalView>('accounts')
  const savedAccountsState = useRef<{
    filter: Record<string, string>
    page: number
  }>({ filter: {}, page: 1 })
  const savedManagedState = useRef<
    Record<AssetSub, { filter: Record<string, string>; page: number }>
  >({
    keys: { filter: {}, page: 1 },
    codes: { filter: {}, page: 1 },
  })
  const pendingIntentRef = useRef<NavigationIntent | null>(null)
  const generation = useRef(0)
  const adjustment = useAdjustment(api, props.operatorID, initialID, t, refreshAccount)

  function refreshAccount(): void {
    setSummaryLoading(true)
    setRefresh((v) => v + 1)
  }

  useEffect(() => {
    const clear = () => {
      generation.current++
      setSecret(undefined)
    }
    const hide = () => {
      if (document.hidden) clear()
    }
    document.addEventListener('visibilitychange', hide)
    window.addEventListener('pagehide', clear)
    return () => {
      clear()
      document.removeEventListener('visibilitychange', hide)
      window.removeEventListener('pagehide', clear)
    }
  }, [])

  useEffect(() => {
    if (!secret) return
    const timer = window.setTimeout(() => setSecret(undefined), 60_000)
    return () => window.clearTimeout(timer)
  }, [secret])

  useEffect(() => {
    generation.current++
    setNotice('')
    setError('')
    setSecret(undefined)
    setAccount(undefined)
    setSummary(undefined)
    setSummaryError(false)
    setShowBreakdown(false)
    setSecuritySection(null)
    setAssetInitialFilter(undefined)

    if (!initialID) {
      setMobileFunding(false)
      setFocusFunding(false)
      return
    }

    const intent = pendingIntentRef.current
    pendingIntentRef.current = null
    if (intent && intent.parentID === initialID) {
      setDetailTab(intent.tab)
      if (intent.assetSub) setAssetSub(intent.assetSub)
      if (intent.assetFilter) setAssetInitialFilter(intent.assetFilter)
      if (intent.ledgerSub) setLedgerSub(intent.ledgerSub)
      setSecuritySub('profile')
      if (intent.returnToGlobal) returnGlobalRef.current = intent.returnToGlobal
      setMobileFunding(!!intent.focusFunding)
      setFocusFunding(!!intent.focusFunding)
    } else {
      setDetailTab('desk')
      setAssetSub('keys')
      setLedgerSub('entries')
      setSecuritySub('profile')
      setMobileFunding(false)
      setFocusFunding(false)
    }
  }, [initialID])

  useEffect(() => {
    const controller = new AbortController()
    if (!initialID) {
      setSiteUnit('')
      readSiteUnit(api, controller.signal)
        .then((unit) => {
          if (!controller.signal.aborted) setSiteUnit(unit)
        })
        .catch(() => {
          if (!controller.signal.aborted) {
            setError(t('Could not load records. Refresh to retry.'))
          }
        })
      return () => controller.abort()
    }
    const params = { parent_id: initialID }
    setSummaryLoading(true)
    readParent(api, 'accounts', params, controller.signal)
      .then((result) => {
        const parsed = pageSchema.parse(result)
        if (!parsed.items.length) throw new Error('Account not found')
        const a = accountRowSchema.parse(parsed.items[0])
        if (a.id !== initialID) throw new Error('Unexpected parent account')
        if (!controller.signal.aborted) {
          setAccount(a)
          setAccountNames((prev) => {
            if (prev.get(a.id) === a.name) return prev
            const next = new Map(prev)
            next.set(a.id, a.name)
            return next
          })
        }
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setError(t('Could not load records. Refresh to retry.'))
        }
      })
    readParent(api, 'summary', params, controller.signal)
      .then((result) => {
        const data = summarySchema.parse(result)
        if (data.parent_id !== undefined && data.parent_id !== initialID) {
          throw new Error('Unexpected parent summary')
        }
        if (!controller.signal.aborted) {
          setSummary(data)
          setSummaryError(false)
          setSummaryLoading(false)
        }
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setSummary(undefined)
          setSummaryError(true)
          setSummaryLoading(false)
        }
      })
    return () => controller.abort()
  }, [initialID, api, refresh, t])

  const handleAccountsLoaded = useCallback((rows: AccountRow[]) => {
    setAccountNames((prev) => {
      let changed = false
      const next = new Map(prev)
      for (const row of rows) {
        if (next.get(row.id) !== row.name) {
          next.set(row.id, row.name)
          changed = true
        }
      }
      return changed ? next : prev
    })
  }, [])

  const handleAccountsStateChange = useCallback(
    (state: { filter: Record<string, string>; page: number }) => {
      savedAccountsState.current = state
    },
    []
  )

  const handleManagedStateChange = useCallback(
    (sub: AssetSub) =>
      (state: { filter: Record<string, string>; page: number }) => {
        savedManagedState.current[sub] = state
      },
    []
  )

  function chooseSecuritySub(next: SecuritySub): void {
    generation.current++
    setSecret(undefined)
    setSecuritySection(null)
    setSecuritySub(next)
  }

  function chooseDetailTab(next: DetailTab): void {
    generation.current++
    setSecret(undefined)
    setNotice('')
    setError('')
    setMobileFunding(false)
    setSecuritySection(null)
    setDetailTab(next)
  }

  function chooseGlobalView(next: GlobalView): void {
    generation.current++
    setSecret(undefined)
    setNotice('')
    setError('')
    setGlobalView(next)
  }

  function openAccount(
    id: number,
    options?: Partial<Omit<NavigationIntent, 'parentID'>>
  ): void {
    setRestoreAccountID(id)
    returnGlobalRef.current =
      options?.returnToGlobal ??
      (globalView === 'managed' ? 'managed' : 'accounts')
    pendingIntentRef.current = {
      parentID: id,
      tab: options?.tab ?? 'desk',
      assetSub: options?.assetSub,
      assetFilter: options?.assetFilter,
      ledgerSub: options?.ledgerSub,
      focusFunding: options?.focusFunding,
      returnToGlobal: returnGlobalRef.current,
    }
    props.onSelect(id)
  }

  function backToGlobal(): void {
    const target = returnGlobalRef.current
    setGlobalView(
      target === 'managed' || target === 'audit' ? target : 'accounts'
    )
    props.onSelect(undefined)
  }

  const submit: Submit = (action, body, description, done, conflict) => {
    if (posting) return
    setSecret(undefined)
    setNotice('')
    setError('')
    const version = ++generation.current
    void props.verify(
      async () => {
        if (version !== generation.current || document.hidden) {
          throw new Error(t('Operation expired. Please verify again.'))
        }
        setPosting(true)
        try {
          const result = await writeParent(api, action, body)
          setRefresh((v) => v + 1)
          if (version !== generation.current) return
          if (typeof result.code === 'string') {
            setSecret({
              code: result.code,
              expiresAt:
                typeof result.expires_at === 'number'
                  ? result.expires_at
                  : undefined,
            })
          }
          const updated = ['create', 'update', 'sync'].includes(action)
            ? accountSchema.parse(result)
            : undefined
          if (updated && updated.id === initialID) {
            setAccount((prev) => ({
              ...updated,
              available_quota: prev?.available_quota,
              funds_ready:
                action === 'update' &&
                prev &&
                prev.email.toLowerCase() !== updated.email.toLowerCase()
                  ? false
                  : prev?.funds_ready,
            }))
          }
          setNotice(
            updated && !accountReady(updated)
              ? `${t('Sync status')} · ${syncLabel(updated, t)}`
              : t('Operation completed')
          )
          done?.(result)
        } catch (err) {
          if (version === generation.current) {
            if (
              action === 'binding' &&
              err instanceof ParentWriteError &&
              err.kind === 'conflict'
            ) {
              conflict?.()
              setRefresh((v) => v + 1)
              setError(
                t('Channel ownership changed. Review the current binding.')
              )
            } else if (
              err instanceof ParentWriteError &&
              (err.stage === 'authorize' || err.kind !== 'uncertain') &&
              err.message
            ) {
              setError(err.message)
            } else {
              setError(t('Check the original transaction before retrying.'))
            }
          }
        } finally {
          setPosting(false)
        }
      },
      { title: t('Security verification'), description }
    )
  }

  const globalActions =
    !initialID && globalView === 'accounts' ? (
      <div className='pa-header-actions'>
        <button
          type='button'
          className='pa-btn pa-quiet'
          onClick={() => chooseGlobalView('entrances')}
        >
          <Settings />
          <span>{t('Management domain')}</span>
        </button>
        <button
          type='button'
          className='pa-btn pa-primary'
          onClick={() => chooseGlobalView('create')}
        >
          <Plus />
          <span>{t('New agent')}</span>
        </button>
      </div>
    ) : undefined

  const renderGlobalBody = (): ReactElement => {
    if (globalView === 'create') {
      return (
        <CreateAccountForm
          api={api}
          unit={unitOf({ quota_per_unit: siteUnit })}
          t={t}
          submit={submit}
          onCancel={() => chooseGlobalView('accounts')}
          onSaved={(newId) => {
            setGlobalView('accounts')
            openAccount(newId, { tab: 'desk', returnToGlobal: 'accounts' })
          }}
        />
      )
    }

    if (globalView === 'entrances') {
      return (
        <>
          <div className='pa-line pa-back-head'>
            <button
              type='button'
              className='pa-square'
              onClick={() => chooseGlobalView('accounts')}
              aria-label={t('Back')}
              title={t('Back')}
            >
              <ArrowLeft />
            </button>
            <h2>{t('Management domain')}</h2>
          </div>
          <Records
            key='global-entrances'
            t={t}
            api={api}
            list='entrances'
            siteUnit={siteUnit}
            verify={props.verify}
            onPosted={() => setRefresh((v) => v + 1)}
            refresh={refresh}
            select={(id) => openAccount(id)}
            submit={submit}
            renderEntrance={(origin, entry) => (
              <EntranceForm
                origin={origin}
                entry={entry}
                submit={submit}
                t={t}
              />
            )}
          />
        </>
      )
    }

    return (
      <>
        <nav className='pa-nav' aria-label={t('Parent accounts')}>
          <button
            type='button'
            aria-pressed={globalView === 'accounts'}
            onClick={() => chooseGlobalView('accounts')}
          >
            {t('Agents')}
          </button>
          <button
            type='button'
            aria-pressed={globalView === 'managed'}
            onClick={() => chooseGlobalView('managed')}
          >
            {t('Managed assets')}
          </button>
          <button
            type='button'
            aria-pressed={globalView === 'audit'}
            onClick={() => chooseGlobalView('audit')}
          >
            {t('Audit log')}
          </button>
        </nav>

        {globalView === 'accounts' && (
          <Records
            key='global-accounts'
            t={t}
            api={api}
            list='accounts'
            initialFilter={savedAccountsState.current.filter}
            initialPage={savedAccountsState.current.page}
            restoreAccountID={restoreAccountID}
            onStateChange={handleAccountsStateChange}
            onAccountsLoaded={handleAccountsLoaded}
            siteUnit={siteUnit}
            verify={props.verify}
            onPosted={() => setRefresh((v) => v + 1)}
            refresh={refresh}
            select={(id) => openAccount(id, { tab: 'desk' })}
            onQuickDeposit={(id) =>
              openAccount(id, { tab: 'desk', focusFunding: true })
            }
            onQuickLedger={(id) =>
              openAccount(id, { tab: 'ledger', ledgerSub: 'entries' })
            }
            submit={submit}
            renderEntrance={(origin, entry) => (
              <EntranceForm
                origin={origin}
                entry={entry}
                submit={submit}
                t={t}
              />
            )}
          />
        )}

        {globalView === 'managed' && (
          <Tabs
            label={t('Managed assets')}
            options={{ keys: t('Child keys'), codes: t('Redemption codes') }}
            value={managedSub}
            onChange={setManagedSub}
            extra={
              <label className='pa-check pa-unit-inline'>
                <input
                  type='checkbox'
                  checked={showRaw}
                  onChange={(e) => setShowRaw(e.target.checked)}
                />
                {t('Show raw quota')}
              </label>
            }
          >
            <Records
              key={`global-managed-${managedSub}`}
              t={t}
              api={api}
              list={managedSub}
              initialFilter={savedManagedState.current[managedSub].filter}
              initialPage={savedManagedState.current[managedSub].page}
              onStateChange={handleManagedStateChange(managedSub)}
              accountNames={accountNames}
              siteUnit={siteUnit}
              verify={props.verify}
              onPosted={() => setRefresh((v) => v + 1)}
              refresh={refresh}
              select={(id, assetFilter) =>
                openAccount(id, {
                  tab: 'assets',
                  assetSub: managedSub,
                  assetFilter,
                  returnToGlobal: 'managed',
                })
              }
              submit={submit}
              renderEntrance={(origin, entry) => (
                <EntranceForm
                  origin={origin}
                  entry={entry}
                  submit={submit}
                  t={t}
                />
              )}
            />
          </Tabs>
        )}

        {globalView === 'audit' && (
          <Records
            key='global-audit'
            t={t}
            api={api}
            list='audit'
            siteUnit={siteUnit}
            verify={props.verify}
            onPosted={() => setRefresh((v) => v + 1)}
            refresh={refresh}
            select={(id) =>
              openAccount(id, { tab: 'desk', returnToGlobal: 'audit' })
            }
            submit={submit}
            renderEntrance={(origin, entry) => (
              <EntranceForm
                origin={origin}
                entry={entry}
                submit={submit}
                t={t}
              />
            )}
          />
        )}
      </>
    )
  }

  const renderDetailBody = (): ReactElement => {
    const readyAccount =
      initialID && account?.id === initialID ? account : undefined
    return (
      <>
        <div className='pa-profile'>
          <button
            type='button'
            className='pa-square'
            onClick={backToGlobal}
            aria-label={t('Back')}
            title={t('Back')}
          >
            <ArrowLeft />
          </button>
          {readyAccount ? (
            <div className='pa-name'>
              <strong title={readyAccount.name}>{readyAccount.name}</strong>
              <span className='pa-id'>#{readyAccount.id}</span>
              <span className='pa-mail' title={readyAccount.email}>
                {readyAccount.email}
              </span>
            </div>
          ) : (
            <div className='pa-name'>
              <strong>#{initialID}</strong>
            </div>
          )}
          {readyAccount && summary && (
            <div className='pa-toolbar'>
              <button
                type='button'
                className={showBreakdown ? 'pa-btn pa-tint' : 'pa-btn pa-quiet'}
                aria-expanded={showBreakdown}
                onClick={() => setShowBreakdown((v) => !v)}
              >
                <Wallet />
                <span>{t('Balance details')}</span>
              </button>
            </div>
          )}
        </div>

        <nav className='pa-nav' aria-label={t('Parent accounts')}>
          <button
            type='button'
            aria-pressed={detailTab === 'desk'}
            onClick={() => chooseDetailTab('desk')}
          >
            {t('Workbench')}
          </button>
          <button
            type='button'
            aria-pressed={detailTab === 'assets'}
            onClick={() => chooseDetailTab('assets')}
          >
            {t('Assets')}
          </button>
          <button
            type='button'
            aria-pressed={detailTab === 'ledger'}
            onClick={() => chooseDetailTab('ledger')}
          >
            {t('Accounting')}
          </button>
          <button
            type='button'
            aria-pressed={detailTab === 'security'}
            onClick={() => chooseDetailTab('security')}
          >
            {t('Account & security')}
          </button>
        </nav>

        {showBreakdown && readyAccount && summary && detailTab !== 'desk' && (
          <BalanceBreakdown
            account={readyAccount}
            summary={summary}
            showRaw={showRaw}
            onShowRawChange={setShowRaw}
            submit={submit}
            t={t}
          />
        )}

        {initialID && !readyAccount && !error && (
          <p className='pa-muted' role='status'>
            {t('Loading...')}
          </p>
        )}

        {readyAccount && summaryError && detailTab !== 'desk' && (
          <p className='pa-feedback-alert' role='alert'>
            {t('Could not load the account summary.')}
            <button
              type='button'
              className='pa-btn'
              disabled={summaryLoading}
              onClick={refreshAccount}
            >
              {t('Refresh balance')}
            </button>
          </p>
        )}

        {readyAccount && detailTab === 'desk' && (
          <Workbench
            api={api}
            t={t}
            account={readyAccount}
            summary={summary}
            summaryError={summaryError}
            refresh={refresh}
            submit={submit}
            verify={props.verify}
            onRefresh={refreshAccount}
            summaryLoading={summaryLoading}
            adjustment={adjustment}
            onOpenLedger={() => {
              setLedgerSub('entries')
              chooseDetailTab('ledger')
            }}
            onOpenAssets={() => {
              setAssetSub('keys')
              chooseDetailTab('assets')
            }}
            onOpenChannels={() => {
              setSecuritySub('channels')
              chooseDetailTab('security')
            }}
            onOpenSetupCode={() => {
              setSecuritySub('profile')
              chooseDetailTab('security')
              setSecuritySection('setup')
            }}
            focusFunding={focusFunding}
            onFocusedFunding={() => setFocusFunding(false)}
            mobileFunding={mobileFunding}
            onMobileFundingChange={(open) => {
              setMobileFunding(open)
              setFocusFunding(open)
            }}
            showBreakdown={showBreakdown}
            showRaw={showRaw}
            onShowRawChange={setShowRaw}
          />
        )}

        {readyAccount && detailTab === 'assets' && (
          <Tabs
            label={t('Assets')}
            options={{ keys: t('Child keys'), codes: t('Redemption codes') }}
            value={assetSub}
            onChange={(next) => {
              setAssetInitialFilter(undefined)
              setAssetSub(next)
            }}
          >
            <Records
              key={`detail-asset-${readyAccount.id}-${assetSub}-${readyAccount.version}-${JSON.stringify(assetInitialFilter ?? {})}`}
              t={t}
              api={api}
              list={assetSub}
              onRetrySummary={summaryError ? refreshAccount : undefined}
              parentID={readyAccount.id}
              account={readyAccount}
              summary={summary}
              siteUnit={siteUnit}
              initialFilter={assetInitialFilter}
              verify={props.verify}
              onPosted={() => setRefresh((v) => v + 1)}
              refresh={refresh}
              select={(id) => openAccount(id)}
              submit={submit}
              renderEntrance={(origin, entry) => (
                <EntranceForm
                  origin={origin}
                  entry={entry}
                  submit={submit}
                  t={t}
                />
              )}
            />
          </Tabs>
        )}

        {readyAccount && detailTab === 'ledger' && (
          <Tabs
            label={t('Accounting')}
            options={{
              entries: t('Ledger'),
              orders: t('Orders'),
              tasks: t('Usage and tasks'),
            }}
            value={ledgerSub}
            onChange={setLedgerSub}
          >
            <Records
              key={`detail-ledger-${readyAccount.id}-${ledgerSub}-${readyAccount.version}`}
              t={t}
              api={api}
              list={ledgerSub}
              onRetrySummary={summaryError ? refreshAccount : undefined}
              parentID={readyAccount.id}
              account={readyAccount}
              summary={summary}
              siteUnit={siteUnit}
              verify={props.verify}
              onPosted={() => setRefresh((v) => v + 1)}
              refresh={refresh}
              select={(id) => openAccount(id)}
              submit={submit}
              renderEntrance={(origin, entry) => (
                <EntranceForm
                  origin={origin}
                  entry={entry}
                  submit={submit}
                  t={t}
                />
              )}
            />
          </Tabs>
        )}

        {readyAccount && detailTab === 'security' && (
          <Tabs
            label={t('Account & security')}
            options={{
              profile: t('Profile & permissions'),
              channels: t('Client channels'),
              audit: t('Audit log'),
            }}
            value={securitySub}
            onChange={chooseSecuritySub}
          >
            {securitySub === 'profile' ? (
              <SecurityPanel
                key={`sec-${readyAccount.id}-${readyAccount.version}`}
                account={readyAccount}
                unit={unitOf(summary)}
                initialSection={securitySection}
                onReviewChannels={() => chooseSecuritySub('channels')}
                onSaved={() => setRefresh((v) => v + 1)}
                t={t}
                submit={submit}
              />
            ) : (
              <Records
                key={`detail-sec-${readyAccount.id}-${securitySub}-${readyAccount.version}`}
                t={t}
                api={api}
                list={securitySub}
                onRetrySummary={summaryError ? refreshAccount : undefined}
                parentID={readyAccount.id}
                account={readyAccount}
                summary={summary}
                siteUnit={siteUnit}
                initialSearch={
                  securitySub === 'channels' && readyAccount.channel_conflict
                    ? readyAccount.pending_channel_id
                    : undefined
                }
                verify={props.verify}
                onPosted={() => setRefresh((v) => v + 1)}
                refresh={refresh}
                select={(id) => openAccount(id)}
                submit={submit}
                renderEntrance={(origin, entry) => (
                  <EntranceForm
                    origin={origin}
                    entry={entry}
                    submit={submit}
                    t={t}
                  />
                )}
              />
            )}
          </Tabs>
        )}
      </>
    )
  }

  const feedback = (
    <>
      {error && (
        <p className='pa-feedback-alert' role='alert'>
          {error}{' '}
          <button
            type='button'
            className='pa-btn'
            onClick={() => {
              setError('')
              setRefresh((v) => v + 1)
            }}
          >
            {t('Refresh')}
          </button>
        </p>
      )}
      {notice && (
        <p className='pa-feedback-status' role='status'>
          {notice}
        </p>
      )}
      {secret && initialID === account?.id && detailTab === 'security' && securitySub === 'profile' && (
        <section className='pa-reveal'>
          <span>
            {t('Shown once. Deliver privately to the verified recipient.')}
            {secret.expiresAt
              ? ` (${t('Expires at')} ${beijingTime(secret.expiresAt)})`
              : ''}
          </span>
          <input
            aria-label={t('One-time code')}
            readOnly
            value={secret.code}
            onFocus={(e) => e.target.select()}
          />
          <button
            type='button'
            className='pa-btn'
            onClick={() => setSecret(undefined)}
            title={t('Hide')}
            aria-label={t('Hide')}
          >
            <X />
          </button>
        </section>
      )}
    </>
  )

  const content = (
    <div className='pa-main'>
      {!props.renderShell && !initialID && globalView !== 'create' && globalView !== 'entrances' && (
        <div className='pa-line pa-title-row'>
          <h1>{t('Parent accounts')}</h1>
          <span className='pa-flex' />
          {globalActions}
        </div>
      )}
      {feedback}
      <fieldset disabled={posting}>
        {initialID ? renderDetailBody() : renderGlobalBody()}
      </fieldset>
    </div>
  )

  const shellClass = props.classic
    ? 'pa-admin pa-classic'
    : 'pa-admin pa-default-shell'

  if (props.renderShell) {
    return (
      <div className={shellClass} data-raw={showRaw}>
        {props.renderShell({
          single: Boolean(
            initialID || globalView === 'create' || globalView === 'entrances'
          ),
          title: t('Parent accounts'),
          actions: globalActions,
          content,
        })}
      </div>
    )
  }

  return (
    <div className={shellClass} data-raw={showRaw}>
      {content}
    </div>
  )
}
