import { Check, KeyRound, RefreshCw } from 'lucide-react'
import { useState, type ReactElement } from 'react'

import { FundingFields } from './amount'
import {
  canRetrySync,
  type Account,
  type Body,
  type ParentAPI,
  type Submit,
  type Summary,
  type Text,
} from './api'
import { ChannelChoice, type ChannelOption } from './channel-choice'
import { syncLabel } from './labels'
import { limitQuota, limitUSD, unitOf } from './money'
import { fundingLabel, useFunding } from './use-funding'

type FormProps = { t: Text; submit: Submit }

export function ProfileForm(
  props: FormProps & {
    api: ParentAPI['api']
    account?: Account
    unit?: bigint
    onSaved: (id: number) => void
  }
): ReactElement {
  const { account: a, t, unit } = props
  const [disabled, setDisabled] = useState(a?.tokens_disabled ?? false)
  const [frozen, setFrozen] = useState(a?.frozen ?? false)
  const keepDisabled = !!a?.tokens_disabled && (a.frozen || frozen)
  const [channel, setChannel] = useState<ChannelOption>()
  const [error, setError] = useState('')
  const limits = [
    ['max_order_quota', t('Per-order quota')],
    ['daily_quota', t('Daily quota')],
  ] as const
  function save(form: FormData): void {
    const profile: Body = {
      name: String(form.get('name')).trim(),
      email: String(form.get('email')).trim(),
      max_batch: Number(form.get('max_batch')),
    }
    if (
      !profile.name ||
      !profile.email ||
      !Number.isInteger(profile.max_batch)
    ) {
      setError(t('Check the account details and limits.'))
      return
    }
    const lines = [
      String(profile.name),
      String(profile.email),
      `${t('Maximum batch size')} ${profile.max_batch}`,
    ]
    for (const [name, label] of limits) {
      const original = a?.[name] ?? '0'
      const raw = unit
        ? limitQuota(String(form.get(name)), unit, original)
        : original
      if (raw === undefined) {
        setError(
          `${label} · ${t('The limit must convert to a whole quota amount.')}`
        )
        return
      }
      profile[name] = raw
      const amount = unit ? `$${limitUSD(raw, unit)}` : `${raw} quota`
      lines.push(`${label} ${raw === '0' ? t('Unlimited') : amount}`)
    }
    if (channel) {
      if (form.has('frozen')) {
        setError(t('Check the account details and limits.'))
        return
      }
      profile.channel_id = channel.channel_id
      profile.channel_version = channel.version
      lines.push(t('Bind'), channel.name, channel.channel_id)
    }
    if (a) {
      Object.assign(profile, {
        parent_id: a.id,
        version: a.version,
        frozen: form.has('frozen'),
        tokens_disabled: keepDisabled || disabled,
        confirm_disable: form.has('confirm_disable'),
      })
      lines.push(
        form.has('frozen') ? t('Management frozen') : t('Management enabled'),
        keepDisabled || disabled
          ? t('All child keys disabled')
          : t('Child keys enabled')
      )
    }
    props.submit(a ? 'update' : 'create', profile, lines.join(' · '), (row) =>
      props.onSaved(Number(row.id))
    )
  }
  return (
    <form
      className='pa-form'
      onSubmit={(e) => {
        e.preventDefault()
        save(new FormData(e.currentTarget))
      }}
    >
      <label>
        {t('Account name')}
        <input required name='name' defaultValue={a?.name} maxLength={120} />
      </label>
      <label>
        {t('Trusted email')}
        <input
          required
          name='email'
          type='email'
          defaultValue={a?.email}
          maxLength={254}
        />
      </label>
      <label>
        {t('Maximum batch size')}
        <input
          required
          type='number'
          step='1'
          name='max_batch'
          min='1'
          max='100'
          defaultValue={a?.max_batch ?? 100}
        />
      </label>
      {limits.map(([name, label]) => {
        const raw = a?.[name] ?? '0'
        return (
          <label key={`${name}-${unit}`}>
            {label} ({unit ? 'USD' : 'quota'})
            <input
              required
              inputMode='decimal'
              name={name}
              disabled={!unit}
              defaultValue={unit ? limitUSD(raw, unit) : raw}
              onChange={() => setError('')}
            />
          </label>
        )
      })}
      <p className='pa-muted'>{t('Zero quota means no limit.')}</p>
      <ChannelChoice
        t={t}
        api={props.api}
        selected={channel}
        onSelect={setChannel}
      />
      {a && (
        <>
          <label className='pa-check'>
            <input
              name='frozen'
              type='checkbox'
              checked={frozen}
              onChange={(e) => setFrozen(e.target.checked)}
            />
            {t('Freeze management only')}
          </label>
          <label className='pa-check'>
            <input
              type='checkbox'
              name='tokens_disabled'
              disabled={keepDisabled}
              checked={keepDisabled || disabled}
              onChange={(e) => setDisabled(e.target.checked)}
            />
            {t('Disable all child keys')}
          </label>
          {disabled && !a.tokens_disabled && (
            <label className='pa-check pa-danger'>
              <input required name='confirm_disable' type='checkbox' />
              {t('I confirm that all customer keys will stop working.')}
            </label>
          )}
          <p className='pa-span'>
            {t(
              'Saving revokes current management sessions. A new email requires a new funds password.'
            )}
          </p>
        </>
      )}
      {error && <p role='alert'>{error}</p>}
      <div className='pa-row pa-span'>
        <button type='submit' disabled={!a && !unit} className='pa-primary'>
          <Check />
          {a ? t('Save changes') : t('Create parent account')}
        </button>
      </div>
    </form>
  )
}

export function AccessPanel(
  props: FormProps & { account: Account; review: () => void }
): ReactElement {
  const { account: a, t, submit } = props
  return (
    <section>
      <div className='pa-row'>
        <span>
          {t('Email access')} ·{' '}
          {a.email_version === a.version ? t('Synced') : t('Pending')}
        </span>
        <span>
          {t('Channel permissions')} · {syncLabel(a, t, 'channel')}
        </span>
        {a.pending_channel_id && (
          <span className='pa-danger'>
            {t('Bind')} · {a.pending_channel_id} ·{' '}
            {a.channel_conflict
              ? t('Channel ownership changed. Review the current binding.')
              : t('Pending')}
          </span>
        )}
        {a.channel_conflict && (
          <button type='button' onClick={props.review}>
            <RefreshCw />
            {t('Client channels')}
          </button>
        )}
        {canRetrySync(a) && (
          <button
            type='button'
            onClick={() =>
              submit(
                'sync',
                { parent_id: a.id, version: a.version },
                `${t('Retry sync')} · ${a.name}`
              )
            }
          >
            <RefreshCw />
            {t('Retry sync')}
          </button>
        )}
      </div>
      <form
        className='pa-row'
        onSubmit={(e) => {
          e.preventDefault()
          const form = e.currentTarget
          submit(
            'setup-code',
            { parent_id: a.id, version: a.version, verified: true },
            `${t('Issue setup code')} · ${a.name} · #${a.id} · ${a.email}`,
            () => form.reset()
          )
        }}
      >
        <label className='pa-check'>
          <input required type='checkbox' name='verified' />
          {t('I verified the recipient independently of email.')}
        </label>
        <button type='submit' disabled={a.frozen}>
          <KeyRound />
          {t('Issue setup code')}
        </button>
      </form>
    </section>
  )
}

export function Adjustment(
  props: FormProps & { account: Account; summary: Summary }
): ReactElement {
  const { account: a, t, submit, summary } = props
  const perUnit = summary.points_per_unit
  const unavailable = summary.blocked || !unitOf(summary) || !perUnit
  const options = {
    deposit: t('Payment received'),
    credit: t('Credit adjustment'),
    debit: t('Debit adjustment'),
  }
  const [action, setAction] = useState<keyof typeof options>('deposit')
  const funding = useFunding(summary)
  const amount = funding.amount
  const change = amount
    ? `${action === 'debit' ? '−' : '+'}${fundingLabel(amount.raw, amount.points, summary, t)}`
    : ''
  return (
    <form
      className='pa-form'
      onSubmit={(e) => {
        e.preventDefault()
        const data = new FormData(e.currentTarget)
        const reference = String(data.get('reference'))
        const reason = String(data.get('reason'))
        if (unavailable || !funding.validate() || !amount) return
        submit(
          'adjust',
          {
            parent_id: a.id,
            action,
            points: amount.points,
            reference,
            reason,
            rate_version: summary.rate_version,
          },
          [a.name, `#${a.id}`, options[action], change, reference, reason].join(
            ' · '
          )
        )
      }}
    >
      <label>
        {t('Transaction type')}
        <select
          name='action'
          value={action}
          onChange={(e) => setAction(e.target.value as keyof typeof options)}
        >
          {Object.entries(options).map(([value, label]) => (
            <option key={value} value={value}>
              {label}
            </option>
          ))}
        </select>
      </label>
      <FundingFields t={t} funding={funding} disabled={unavailable} />
      <ReferenceFields t={t} />
      <div className='pa-span pa-row pa-confirm'>
        <button className='pa-primary' type='submit' disabled={unavailable}>
          <Check />
          {action === 'deposit'
            ? options[action]
            : `${t('Confirm')} · ${options[action]}`}
          {change && ` · ${change}`}
        </button>
      </div>
    </form>
  )
}

function ReferenceFields(props: { t: Text }): ReactElement {
  return (
    <>
      <label>
        {props.t('Original reference')}
        <input
          name='reference'
          required
          maxLength={64}
          pattern='(?:[A-Za-z0-9_]|-){8,64}'
          title={props.t('8 to 64 letters, digits, hyphens or underscores')}
        />
      </label>
      <label>
        {props.t('Reason')}
        <input name='reason' required maxLength={160} />
      </label>
    </>
  )
}

export function Exceptions(
  props: FormProps & { account: Account }
): ReactElement {
  const { account: a, t, submit } = props
  return (
    <div className='pa-row'>
      <button
        type='button'
        onClick={() =>
          submit(
            'reconcile',
            { parent_id: a.id },
            `${t('Reconcile balances')} · ${a.name}`
          )
        }
      >
        <RefreshCw />
        {t('Reconcile balances')}
      </button>
    </div>
  )
}
