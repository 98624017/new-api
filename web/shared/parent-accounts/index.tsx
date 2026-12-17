import { ArrowLeft, Check, Plus, X } from 'lucide-react'
import { useEffect, useRef, useState, type ReactElement } from 'react'

import { Amount } from './amount'
import {
  accountReady,
  accountSchema,
  pageSchema,
  readParent,
  readSiteUnit,
  summarySchema,
  writeParent,
  type Account,
  type ParentAPI,
  type RecordRow,
  type Submit,
  type Summary,
  type Text,
} from './api'
import { AccessPanel, Adjustment, Exceptions, ProfileForm } from './forms'
import { syncLabel } from './labels'
import { unitOf } from './money'
import { Records, type Listing } from './records'

import './style.css'

const tabLabels = {
  accounts: 'Parent accounts',
  create: 'New account',
  profile: 'Account details',
  keys: 'Child keys',
  codes: 'Redemption codes',
  tasks: 'Usage and tasks',
  orders: 'Orders',
  entries: 'Ledger',
  channels: 'Client channels',
  audit: 'Audit log',
  adjust: 'Adjust balance',
  exceptions: 'Manual review',
  entrances: 'Management domain',
}
type Tab = keyof typeof tabLabels
const overview: Tab[] = [
  'accounts',
  'keys',
  'codes',
  'audit',
  'entrances',
  'create',
]
const details: Tab[] = [
  'profile',
  'adjust',
  'keys',
  'codes',
  'orders',
  'entries',
  'tasks',
  'exceptions',
  'channels',
  'audit',
]

function SummaryStrip(props: { summary: Summary; t: Text }): ReactElement {
  const amounts = [
    [props.t('Available quota'), props.summary.available_quota],
    [props.t('Wallet quota'), props.summary.wallet_quota],
    [props.t('Child key balance'), props.summary.key_quota],
    [props.t('Usable quota'), props.summary.usable_quota],
    [props.t('Pending redemption'), props.summary.pending_quota],
    [props.t('Held quota'), props.summary.held_quota],
    [props.t('Net quota'), props.summary.used_quota],
  ]
  return (
    <>
      <dl className='pa-summary'>
        {amounts.map(([name, value]) => (
          <div key={name}>
            <dt>{name}</dt>
            <dd>
              <Amount raw={value} rate={props.summary} t={props.t} />
            </dd>
          </div>
        ))}
      </dl>
      {props.summary.blocked && (
        <p role='alert'>
          {props.t('Balance discrepancy. Funding operations are suspended.')}
        </p>
      )}
    </>
  )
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
        const audience = String(form.get('audience')),
          service_id = String(form.get('service_id'))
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
      <label>
        {t('Origin')}
        <input readOnly name='origin' value={origin} />
      </label>
      <label>
        {t('Access audience')}
        <input
          required
          name='audience'
          maxLength={128}
          defaultValue={String(props.entry?.audience ?? '')}
        />
      </label>
      <label>
        {t('Service ID')}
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
        <button className='pa-primary' type='submit'>
          <Check />
          {t('Save changes')}
        </button>
      </div>
    </form>
  )
}

export function ParentAccounts(
  props: ParentAPI & {
    initialID?: number
    onSelect: (id?: number) => void
    classic?: boolean
  }
): ReactElement {
  const { t, api, initialID } = props
  const [tab, setTab] = useState<Tab>(initialID ? 'profile' : 'accounts')
  const [refresh, setRefresh] = useState(0)
  const [account, setAccount] = useState<Account>()
  const [summary, setSummary] = useState<Summary>()
  const [siteUnit, setSiteUnit] = useState('')
  const [showRaw, setShowRaw] = useState(false)
  const [secret, setSecret] = useState('')
  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')
  const [posting, setPosting] = useState(false)
  const generation = useRef(0)
  const tabs = initialID ? details : overview
  useEffect(() => {
    const clear = () => {
      generation.current++
      setSecret('')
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
    const timer = setTimeout(() => setSecret(''), 60_000)
    return () => clearTimeout(timer)
  }, [secret])
  useEffect(() => {
    setTab(initialID ? 'profile' : 'accounts')
    setNotice('')
    setError('')
    setSecret('')
    setAccount(undefined)
    setSummary(undefined)
    generation.current++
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
    readParent(api, 'accounts', params, controller.signal)
      .then((result) => {
        const a = accountSchema.parse(pageSchema.parse(result).items[0])
        if (!controller.signal.aborted) setAccount(a)
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setError(t('Could not load records. Refresh to retry.'))
        }
      })
    readParent(api, 'summary', params, controller.signal)
      .then((result) => {
        const data = summarySchema.parse(result)
        if (!controller.signal.aborted) setSummary(data)
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setSummary(undefined)
          setError(t('Could not load records. Refresh to retry.'))
        }
      })
    return () => controller.abort()
  }, [initialID, api, refresh, t])
  function choose(next: Tab): void {
    generation.current++
    setSecret('')
    setNotice('')
    setError('')
    setTab(next)
  }
  const submit: Submit = (action, body, description, done, conflict) => {
    if (posting) return
    setSecret('')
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
          if (typeof result.code === 'string') setSecret(result.code)
          const updated = ['create', 'update', 'sync'].includes(action)
            ? accountSchema.parse(result)
            : undefined
          if (updated && updated.id === initialID) setAccount(updated)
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
              err instanceof Error &&
              'response' in err &&
              err.response &&
              typeof err.response === 'object' &&
              'status' in err.response &&
              err.response.status === 409
            ) {
              conflict?.()
              setRefresh((v) => v + 1)
              setError(
                t('Channel ownership changed. Review the current binding.')
              )
            } else {
              setError(t('Check the original transaction before retrying.'))
            }
          }
          throw err
        } finally {
          setPosting(false)
        }
      },
      { title: t('Security verification'), description }
    )
  }
  function panel(): ReactElement | null {
    if (initialID && account?.id !== initialID) return null
    if (tab === 'profile' && account) {
      return (
        <>
          <AccessPanel
            key={account.version}
            account={account}
            review={() => setTab('channels')}
            t={t}
            submit={submit}
          />
          <ProfileForm
            key={`profile-${account.version}`}
            api={api}
            account={account}
            unit={unitOf(summary)}
            t={t}
            submit={submit}
            onSaved={() => setRefresh((v) => v + 1)}
          />
        </>
      )
    }
    if (tab === 'create') {
      return (
        <ProfileForm
          api={api}
          unit={unitOf({ quota_per_unit: siteUnit })}
          t={t}
          submit={submit}
          onSaved={props.onSelect}
        />
      )
    }
    if (tab === 'adjust') {
      return account && summary ? (
        <Adjustment t={t} account={account} summary={summary} submit={submit} />
      ) : null
    }
    if (tab === 'exceptions') {
      return account ? (
        <Exceptions account={account} t={t} submit={submit} />
      ) : null
    }
    if (tab === 'profile') return null
    return (
      <Records
        key={`${tab}-${initialID}-${account?.version}`}
        t={t}
        api={api}
        list={tab satisfies Listing}
        parentID={initialID}
        account={account}
        summary={summary}
        siteUnit={siteUnit}
        verify={props.verify}
        onPosted={() => setRefresh((v) => v + 1)}
        initialSearch={
          tab === 'channels' && account?.channel_conflict
            ? account.pending_channel_id
            : undefined
        }
        refresh={refresh}
        select={props.onSelect}
        submit={submit}
        renderEntrance={(origin, entry) => (
          <EntranceForm origin={origin} entry={entry} submit={submit} t={t} />
        )}
      />
    )
  }
  return (
    <div
      className={props.classic ? 'pa-admin pa-classic' : 'pa-admin'}
      data-raw={showRaw}
    >
      {initialID && (
        <div className='pa-row'>
          <button
            type='button'
            onClick={() => props.onSelect()}
            aria-label={t('Back')}
            title={t('Back')}
          >
            <ArrowLeft />
          </button>
          {account?.id === initialID && (
            <>
              <strong>{account.name}</strong>
              <span className='pa-muted'>
                #{account.id} · {account.email}
              </span>
              <label className='pa-check pa-unit'>
                <input
                  type='checkbox'
                  checked={showRaw}
                  onChange={(e) => setShowRaw(e.target.checked)}
                />
                {t('Show raw quota')}
              </label>
            </>
          )}
        </div>
      )}
      {initialID && summary && account?.id === initialID && (
        <SummaryStrip summary={summary} t={t} />
      )}
      {account?.id === initialID && account?.frozen && (
        <p className='pa-danger'>{t('Management frozen')}</p>
      )}
      <nav aria-label={t('Parent accounts')}>
        {tabs.map((item) => (
          <button
            type='button'
            key={item}
            aria-pressed={tab === item}
            onClick={() => choose(item)}
          >
            {item === 'create' && <Plus />}
            {t(tabLabels[item])}
          </button>
        ))}
        {!initialID && (tab === 'keys' || tab === 'codes') && (
          <label className='pa-check pa-unit'>
            <input
              type='checkbox'
              checked={showRaw}
              onChange={(e) => setShowRaw(e.target.checked)}
            />
            {t('Show raw quota')}
          </label>
        )}
      </nav>
      {error && (
        <p role='alert'>
          {error}{' '}
          <button
            type='button'
            onClick={() => {
              setError('')
              setRefresh((v) => v + 1)
            }}
          >
            {t('Refresh')}
          </button>
        </p>
      )}
      {notice && <p role='status'>{notice}</p>}
      {secret && (
        <section className='pa-reveal'>
          <span>
            {t('Shown once. Deliver privately to the verified recipient.')}
          </span>
          <input
            aria-label={t('One-time code')}
            readOnly
            value={secret}
            onFocus={(e) => e.target.select()}
          />
          <button
            type='button'
            onClick={() => setSecret('')}
            title={t('Hide')}
            aria-label={t('Hide')}
          >
            <X />
          </button>
        </section>
      )}
      <fieldset disabled={posting}>
        {initialID && !account && !error && (
          <p role='status'>{t('Loading...')}</p>
        )}
        {panel()}
      </fieldset>
    </div>
  )
}
