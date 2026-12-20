import {
  ArrowLeft,
  Check,
  KeyRound,
  Link2,
  Lock,
  RefreshCw,
  ShieldAlert,
  SlidersHorizontal,
  UserPlus,
} from 'lucide-react'
import { useEffect, useState, type ReactElement } from 'react'

import {
  canRetrySync,
  type AccountRow,
  type Body,
  type ParentAPI,
  type Submit,
  type Text,
} from './api'
import { ChannelChoice, type ChannelOption } from './channel-choice'
import { syncLabel } from './labels'
import { limitQuota, limitUSD } from './money'

type FormProps = { t: Text; submit: Submit }

function formatLimitSummary(
  maxOrderRaw: string,
  dailyRaw: string,
  maxBatch: number,
  unit: bigint | undefined,
  t: Text
): string {
  const formatOne = (raw: string): string => {
    if (raw === '0') return t('Unlimited')
    if (!unit) return `${raw} quota`
    return `$${limitUSD(raw, unit)}`
  }
  const perOrder = formatOne(maxOrderRaw)
  const daily = formatOne(dailyRaw)
  if (maxOrderRaw === '0' && dailyRaw === '0') {
    return t('No per-order or daily limit, up to {{count}} per batch').replace(
      '{{count}}',
      String(maxBatch)
    )
  }
  return `${t('Per-order quota')} ${perOrder} · ${t('Daily quota')} ${daily} · ${t('Maximum batch size')} ${maxBatch}`
}

export function CreateAccountForm(
  props: FormProps & {
    api: ParentAPI['api']
    unit?: bigint
    onSaved: (id: number) => void
    onCancel: () => void
  }
): ReactElement {
  const { t, unit } = props
  const [name, setName] = useState('')
  const [email, setEmail] = useState('')
  const [showLimits, setShowLimits] = useState(false)
  const [showChannel, setShowChannel] = useState(false)
  const [maxBatch, setMaxBatch] = useState('100')
  const [maxOrderUsd, setMaxOrderUsd] = useState('0')
  const [dailyUsd, setDailyUsd] = useState('0')
  const [channel, setChannel] = useState<ChannelOption>()
  const [error, setError] = useState('')

  const maxBatchNum = Number(maxBatch)
  const resolvedOrder = unit
    ? (limitQuota(maxOrderUsd.trim() || '0', unit, '0') ?? '0')
    : '0'
  const resolvedDaily = unit
    ? (limitQuota(dailyUsd.trim() || '0', unit, '0') ?? '0')
    : '0'
  const limitsSummary = formatLimitSummary(
    resolvedOrder,
    resolvedDaily,
    Number.isInteger(maxBatchNum) && maxBatchNum >= 1 ? maxBatchNum : 100,
    unit,
    t
  )

  function handleSubmit(e: React.FormEvent<HTMLFormElement>): void {
    e.preventDefault()
    setError('')
    const trimmedName = name.trim()
    const trimmedEmail = email.trim()
    const batch = Number(maxBatch)
    if (
      !trimmedName ||
      !trimmedEmail ||
      !Number.isInteger(batch) ||
      batch < 1 ||
      batch > 100
    ) {
      setError(t('Check the account details and limits.'))
      return
    }
    if (!unit) {
      setError(t('Could not load records. Refresh to retry.'))
      return
    }
    const maxOrderQuota = limitQuota(maxOrderUsd.trim() || '0', unit, '0')
    if (maxOrderQuota === undefined) {
      setShowLimits(true)
      setError(
        `${t('Per-order quota')} · ${t('The limit must convert to a whole quota amount.')}`
      )
      return
    }
    const dailyQuota = limitQuota(dailyUsd.trim() || '0', unit, '0')
    if (dailyQuota === undefined) {
      setShowLimits(true)
      setError(
        `${t('Daily quota')} · ${t('The limit must convert to a whole quota amount.')}`
      )
      return
    }
    const profile: Body = {
      name: trimmedName,
      email: trimmedEmail,
      max_batch: batch,
      max_order_quota: maxOrderQuota,
      daily_quota: dailyQuota,
    }
    const lines = [
      trimmedName,
      trimmedEmail,
      formatLimitSummary(maxOrderQuota, dailyQuota, batch, unit, t),
    ]
    if (channel) {
      profile.channel_id = channel.channel_id
      profile.channel_version = channel.version
      lines.push(t('Bind'), channel.name, channel.channel_id)
    }
    props.submit('create', profile, lines.join(' · '), (row) => {
      const id = Number(row.id)
      if (Number.isInteger(id) && id > 0) props.onSaved(id)
    })
  }

  return (
    <form className='pa-narrow pa-create' onSubmit={handleSubmit}>
      <div className='pa-line pa-create-head'>
        <button
          type='button'
          className='pa-square'
          onClick={props.onCancel}
          aria-label={t('Back')}
          title={t('Back')}
        >
          <ArrowLeft />
        </button>
        <h2>{t('New agent')}</h2>
      </div>

      <label className='pa-field'>
        <span>{t('Agent name')}</span>
        <input
          required
          name='name'
          maxLength={120}
          value={name}
          onChange={(e) => {
            setName(e.target.value)
            setError('')
          }}
        />
      </label>

      <label className='pa-field'>
        <span>{t('Login email')}</span>
        <input
          required
          name='email'
          type='email'
          maxLength={254}
          value={email}
          onChange={(e) => {
            setEmail(e.target.value)
            setError('')
          }}
        />
      </label>
      <p className='pa-muted pa-helper'>
        {t('The agent uses this email to receive sign-in verification codes.')}
      </p>

      <div className='pa-fields'>
        <div className='pa-item'>
          <span className='pa-symbol' aria-hidden='true'>
            <SlidersHorizontal />
          </span>
          <div className='pa-item-body'>
            <b>{t('Issuance limits')}</b>
            <small>{limitsSummary}</small>
          </div>
          <span className='pa-flex' />
          <button
            type='button'
            className='pa-btn pa-quiet'
            aria-expanded={showLimits}
            onClick={() => setShowLimits((v) => !v)}
          >
            {showLimits ? t('Done') : t('Edit')}
          </button>
        </div>

        {showLimits && (
          <div className='pa-subform'>
            <label className='pa-field'>
              <span>{t('Maximum batch size')}</span>
              <input
                required
                type='number'
                step='1'
                name='max_batch'
                min='1'
                max='100'
                value={maxBatch}
                onChange={(e) => {
                  setMaxBatch(e.target.value)
                  setError('')
                }}
              />
            </label>
            <label className='pa-field'>
              <span>
                {t('Per-order quota')} ({unit ? 'USD' : 'quota'})
              </span>
              <input
                required
                inputMode='decimal'
                name='max_order_quota'
                disabled={!unit}
                value={maxOrderUsd}
                onChange={(e) => {
                  setMaxOrderUsd(e.target.value)
                  setError('')
                }}
              />
            </label>
            <label className='pa-field'>
              <span>
                {t('Daily quota')} ({unit ? 'USD' : 'quota'})
              </span>
              <input
                required
                inputMode='decimal'
                name='daily_quota'
                disabled={!unit}
                value={dailyUsd}
                onChange={(e) => {
                  setDailyUsd(e.target.value)
                  setError('')
                }}
              />
            </label>
            <p className='pa-muted pa-span'>{t('Zero quota means no limit.')}</p>
          </div>
        )}

        <div className='pa-item'>
          <span className='pa-symbol' aria-hidden='true'>
            <Link2 />
          </span>
          <div className='pa-item-body'>
            <b>{t('Client channels')}</b>
            <small>
              {channel
                ? `${channel.name} · ${channel.channel_id}`
                : t('Do not bind yet')}
            </small>
          </div>
          <span className='pa-flex' />
          <button
            type='button'
            className='pa-btn pa-quiet'
            aria-expanded={showChannel}
            onClick={() => setShowChannel((v) => !v)}
          >
            {showChannel ? t('Done') : t('Select')}
          </button>
        </div>

        {showChannel && (
          <div className='pa-subform'>
            <ChannelChoice
              t={t}
              api={props.api}
              selected={channel}
              onSelect={setChannel}
            />
          </div>
        )}
      </div>

      {error && <p role='alert'>{error}</p>}

      <button
        type='submit'
        disabled={!unit}
        className='pa-btn pa-primary pa-fill'
      >
        <UserPlus />
        {t('Create parent account')}
      </button>
    </form>
  )
}

type SecuritySection =
  | null
  | 'profile'
  | 'limits'
  | 'setup'
  | 'freeze'
  | 'disable-keys'

export function SecurityPanel(
  props: FormProps & {
    account: AccountRow
    unit?: bigint
    initialSection?: SecuritySection
    onReviewChannels: () => void
    onSaved: () => void
  }
): ReactElement {
  const { account: a, t, submit, unit } = props
  const [open, setOpen] = useState<SecuritySection>(
    props.initialSection ?? null
  )
  const [error, setError] = useState('')
  const accessImpact = t(
    'Saving revokes current management sessions and invalidates unused setup codes.'
  )

  useEffect(() => {
    if (props.initialSection) setOpen(props.initialSection)
  }, [props.initialSection])

  const basePayload = (): Body => ({
    parent_id: a.id,
    version: a.version,
    name: a.name,
    email: a.email,
    max_batch: a.max_batch,
    max_order_quota: a.max_order_quota,
    daily_quota: a.daily_quota,
    frozen: a.frozen,
    tokens_disabled: a.tokens_disabled,
    confirm_disable: false,
  })

  function submitProfile(e: React.FormEvent<HTMLFormElement>): void {
    e.preventDefault()
    setError('')
    const form = new FormData(e.currentTarget)
    const trimmedName = String(form.get('name') ?? '').trim()
    const trimmedEmail = String(form.get('email') ?? '').trim()
    if (!trimmedName || !trimmedEmail) {
      setError(t('Check the account details and limits.'))
      return
    }
    const emailChanged =
      trimmedEmail.toLowerCase() !== a.email.trim().toLowerCase()
    const payload: Body = {
      ...basePayload(),
      name: trimmedName,
      email: trimmedEmail,
    }
    const description = [
      t('Edit profile'),
      `${trimmedName} (#${a.id})`,
      trimmedEmail,
      accessImpact,
      ...(emailChanged ? [t('New email clears funds password')] : []),
    ].join(' · ')
    submit('update', payload, description, () => {
      setOpen(null)
      props.onSaved()
    })
  }

  function submitLimits(e: React.FormEvent<HTMLFormElement>): void {
    e.preventDefault()
    setError('')
    const form = new FormData(e.currentTarget)
    const batch = Number(form.get('max_batch'))
    if (!Number.isInteger(batch) || batch < 1 || batch > 100) {
      setError(t('Check the account details and limits.'))
      return
    }
    const maxOrderQuota = unit
      ? limitQuota(
          String(form.get('max_order_quota') ?? '').trim(),
          unit,
          a.max_order_quota
        )
      : a.max_order_quota
    if (maxOrderQuota === undefined) {
      setError(
        `${t('Per-order quota')} · ${t('The limit must convert to a whole quota amount.')}`
      )
      return
    }
    const dailyQuota = unit
      ? limitQuota(
          String(form.get('daily_quota') ?? '').trim(),
          unit,
          a.daily_quota
        )
      : a.daily_quota
    if (dailyQuota === undefined) {
      setError(
        `${t('Daily quota')} · ${t('The limit must convert to a whole quota amount.')}`
      )
      return
    }
    const payload: Body = {
      ...basePayload(),
      max_batch: batch,
      max_order_quota: maxOrderQuota,
      daily_quota: dailyQuota,
    }
    const description = [
      t('Edit limits'),
      `${a.name} (#${a.id})`,
      formatLimitSummary(maxOrderQuota, dailyQuota, batch, unit, t),
      accessImpact,
    ].join(' · ')
    submit('update', payload, description, () => {
      setOpen(null)
      props.onSaved()
    })
  }

  function submitFreeze(nextFrozen: boolean): void {
    const payload: Body = {
      ...basePayload(),
      frozen: nextFrozen,
      tokens_disabled: a.tokens_disabled,
      confirm_disable: false,
    }
    const description = [
      nextFrozen ? t('Freeze management') : t('Unfreeze management'),
      `${a.name} (#${a.id})`,
      a.tokens_disabled
        ? t('All child keys disabled')
        : t('Child keys enabled'),
      accessImpact,
    ].join(' · ')
    submit('update', payload, description, () => {
      setOpen(null)
      props.onSaved()
    })
  }

  function submitKeysDisable(
    e: React.FormEvent<HTMLFormElement>,
    nextDisabled: boolean
  ): void {
    e.preventDefault()
    if (!nextDisabled && a.frozen) return
    const form = new FormData(e.currentTarget)
    const payload: Body = {
      ...basePayload(),
      tokens_disabled: nextDisabled,
      confirm_disable: nextDisabled ? form.has('confirm_disable') : false,
    }
    const description = [
      nextDisabled ? t('Disable all child keys') : t('Restore child keys'),
      `${a.name} (#${a.id})`,
      accessImpact,
    ].join(' · ')
    submit('update', payload, description, () => {
      setOpen(null)
      props.onSaved()
    })
  }

  const limitsSummary = formatLimitSummary(
    a.max_order_quota,
    a.daily_quota,
    a.max_batch,
    unit,
    t
  )
  let fundsTitle = t('Funds password')
  if (a.funds_ready === true) fundsTitle = t('Funds password set')
  if (a.funds_ready === false) fundsTitle = t('Funds password not set')
  const freezeAction = a.frozen ? t('Unfreeze management') : t('Freeze management')
  const keysAction = a.tokens_disabled ? t('Restore child keys') : t('Disable all child keys')
  let keysImpact = t('Disabling all child keys immediately blocks every customer key under this agent.')
  if (a.tokens_disabled) {
    keysImpact = a.frozen
      ? t('Unfreeze management before restoring child keys for this account.')
      : t('Restoring removes the account-wide block; individually paused keys remain paused.')
  }

  return (
    <div className='pa-settings'>
      <h2>{t('Account details')}</h2>

      <div className='pa-item'>
        <div className='pa-item-body'>
          <b>
            {a.name} · #{a.id}
          </b>
          <small>
            {t('Login email')} · {a.email}
          </small>
        </div>
        <span className='pa-flex' />
        <button
          type='button'
          className='pa-btn pa-quiet'
          aria-expanded={open === 'profile'}
          onClick={() => {
            setError('')
            setOpen(open === 'profile' ? null : 'profile')
          }}
        >
          {open === 'profile' ? t('Cancel') : t('Edit profile')}
        </button>
      </div>
      {open === 'profile' && (
        <form
          className='pa-subform pa-form'
          onSubmit={submitProfile}
          onChange={() => setError('')}
        >
          <label className='pa-field'>
            <span>{t('Account name')}</span>
            <input required name='name' maxLength={120} defaultValue={a.name} />
          </label>
          <label className='pa-field'>
            <span>{t('Trusted email')}</span>
            <input
              required
              name='email'
              type='email'
              maxLength={254}
              defaultValue={a.email}
            />
          </label>
          <p className='pa-muted pa-span'>
            {t(
              'Saving revokes current management sessions and invalidates unused setup codes. Changing the email also clears the funds password.'
            )}
          </p>
          {error && (
            <p role='alert' className='pa-span'>
              {error}
            </p>
          )}
          <div className='pa-row pa-span'>
            <button type='submit' className='pa-btn pa-primary'>
              <Check />
              {t('Save changes')}
            </button>
          </div>
        </form>
      )}

      <div className='pa-item'>
        <div className='pa-item-body'>
          <b>{t('Issuance limits')}</b>
          <small>{limitsSummary}</small>
        </div>
        <span className='pa-flex' />
        <button
          type='button'
          className='pa-btn pa-quiet'
          aria-expanded={open === 'limits'}
          onClick={() => {
            setError('')
            setOpen(open === 'limits' ? null : 'limits')
          }}
        >
          {open === 'limits' ? t('Cancel') : t('Edit limits')}
        </button>
      </div>
      {open === 'limits' && (
        <form
          className='pa-subform pa-form'
          onSubmit={submitLimits}
          onChange={() => setError('')}
        >
          <label className='pa-field'>
            <span>{t('Maximum batch size')}</span>
            <input
              required
              type='number'
              step='1'
              name='max_batch'
              min='1'
              max='100'
              defaultValue={a.max_batch}
            />
          </label>
          <label className='pa-field'>
            <span>
              {t('Per-order quota')} ({unit ? 'USD' : 'quota'})
            </span>
            <input
              required
              inputMode='decimal'
              name='max_order_quota'
              disabled={!unit}
              key={String(unit)}
              defaultValue={
                unit ? limitUSD(a.max_order_quota, unit) : a.max_order_quota
              }
            />
          </label>
          <label className='pa-field'>
            <span>
              {t('Daily quota')} ({unit ? 'USD' : 'quota'})
            </span>
            <input
              required
              inputMode='decimal'
              name='daily_quota'
              disabled={!unit}
              key={String(unit)}
              defaultValue={
                unit ? limitUSD(a.daily_quota, unit) : a.daily_quota
              }
            />
          </label>
          <p className='pa-muted pa-span'>{t('Zero quota means no limit.')}</p>
          <p className='pa-muted pa-span'>{accessImpact}</p>
          {error && (
            <p role='alert' className='pa-span'>
              {error}
            </p>
          )}
          <div className='pa-row pa-span'>
            <button type='submit' className='pa-btn pa-primary'>
              <Check />
              {t('Save changes')}
            </button>
          </div>
        </form>
      )}

      <div className='pa-item'>
        <div className='pa-item-body'>
          <b>{fundsTitle}</b>
          <small>
            {a.funds_ready === false
              ? t(
                  'Verify the recipient independently of email before issuing a one-time setup code.'
                )
              : t(
                  'If forgotten, verify the recipient before issuing a new setup code. Re-issuing invalidates older codes.'
                )}
          </small>
        </div>
        <span className='pa-flex' />
        <button
          type='button'
          className='pa-btn pa-quiet'
          disabled={a.frozen}
          aria-expanded={open === 'setup'}
          onClick={() => setOpen(open === 'setup' ? null : 'setup')}
        >
          <KeyRound />
          {open === 'setup' ? t('Cancel') : t('Issue setup code')}
        </button>
      </div>
      {open === 'setup' && (
        <form
          className='pa-subform pa-stack'
          onSubmit={(e) => {
            e.preventDefault()
            const form = e.currentTarget
            submit(
              'setup-code',
              { parent_id: a.id, version: a.version, verified: true },
              `${t('Issue setup code')} · ${a.name} · #${a.id} · ${a.email}`,
              () => {
                form.reset()
                setOpen(null)
              }
            )
          }}
        >
          <p className='pa-muted'>
            {t(
              'Valid for one use within 30 minutes and shown on this page for 60 seconds. Issuing a code does not mean the agent has finished setting the password.'
            )}
          </p>
          <label className='pa-check'>
            <input required type='checkbox' name='verified' />
            {t('I verified the recipient independently of email.')}
          </label>
          <div className='pa-row'>
            <button
              type='submit'
              className='pa-btn pa-primary'
              disabled={a.frozen}
            >
              <KeyRound />
              {t('Issue setup code')}
            </button>
          </div>
        </form>
      )}

      <h2>{t('Sync status')}</h2>
      <div className='pa-item'>
        <div className='pa-item-body'>
          <b>
            {t('Email access')} ·{' '}
            {a.email_version === a.version ? t('Synced') : t('Pending')}
          </b>
          <small>
            {t('Channel permissions')} · {syncLabel(a, t, 'channel')}
            {a.pending_channel_id
              ? ` · ${t('Bind')} ${a.pending_channel_id} (${
                  a.channel_conflict
                    ? t('Channel ownership changed. Review the current binding.')
                    : t('Pending')
                })`
              : ''}
          </small>
        </div>
        <span className='pa-flex' />
        <div className='pa-inline-acts'>
          {a.channel_conflict && (
            <button
              type='button'
              className='pa-btn pa-quiet'
              onClick={props.onReviewChannels}
            >
              {t('Client channels')}
            </button>
          )}
          {canRetrySync(a) && (
            <button
              type='button'
              className='pa-btn pa-quiet'
              onClick={() =>
                submit(
                  'sync',
                  { parent_id: a.id, version: a.version },
                  `${t('Retry sync')} · ${a.name} · #${a.id}`
                )
              }
            >
              <RefreshCw />
              {t('Retry sync')}
            </button>
          )}
        </div>
      </div>

      <h2>{t('Access control')}</h2>
      <div className='pa-item'>
        <div className='pa-item-body'>
          <b>
            {a.frozen ? t('Management frozen') : t('Management enabled')}
          </b>
          <small>
            {a.frozen
              ? t(
                  'Unfreezing restores agent portal access. Disabled child keys are not re-enabled automatically.'
                )
              : t(
                  'Freezing signs the agent out of the portal. Existing customer keys keep their current status.'
                )}
          </small>
        </div>
        <span className='pa-flex' />
        <button
          type='button'
          className={a.frozen ? 'pa-btn pa-quiet' : 'pa-btn pa-quiet pa-danger'}
          aria-expanded={open === 'freeze'}
          onClick={() => setOpen(open === 'freeze' ? null : 'freeze')}
        >
          <Lock />
          {open === 'freeze' ? t('Cancel') : freezeAction}
        </button>
      </div>
      {open === 'freeze' && (
        <div className='pa-subform pa-stack'>
          <p className='pa-muted'>
            {a.frozen
              ? t(
                  'Confirm restoring portal management for {{name}} (#{{id}}). Customer key status will remain unchanged.'
                )
                  .replace('{{name}}', a.name)
                  .replace('{{id}}', String(a.id))
              : t(
                  'Confirm freezing portal management for {{name}} (#{{id}}). Active portal sessions will be revoked immediately.'
                )
                  .replace('{{name}}', a.name)
                  .replace('{{id}}', String(a.id))}
          </p>
          <p className='pa-muted'>{accessImpact}</p>
          <div className='pa-row'>
            <button
              type='button'
              className='pa-btn pa-primary'
              onClick={() => submitFreeze(!a.frozen)}
            >
              <Check />
              {freezeAction}
            </button>
          </div>
        </div>
      )}

      <div className='pa-item'>
        <div className='pa-item-body'>
          <b>
            {a.tokens_disabled
              ? t('All child keys disabled')
              : t('Child keys active individually')}
          </b>
          <small>{keysImpact}</small>
        </div>
        <span className='pa-flex' />
        <button
          type='button'
          className={
            a.tokens_disabled ? 'pa-btn pa-quiet' : 'pa-btn pa-quiet pa-danger'
          }
          disabled={a.tokens_disabled && a.frozen}
          aria-expanded={open === 'disable-keys'}
          onClick={() =>
            setOpen(open === 'disable-keys' ? null : 'disable-keys')
          }
        >
          <ShieldAlert />
          {open === 'disable-keys' ? t('Cancel') : keysAction}
        </button>
      </div>
      {open === 'disable-keys' && (
        <form
          className='pa-subform pa-stack'
          onSubmit={(e) => submitKeysDisable(e, !a.tokens_disabled)}
        >
          <p className='pa-muted'>{accessImpact}</p>
          {!a.tokens_disabled && (
            <label className='pa-check pa-danger'>
              <input required name='confirm_disable' type='checkbox' />
              {t('I confirm that all customer keys will stop working.')}
            </label>
          )}
          <div className='pa-row'>
            <button
              type='submit'
              className='pa-btn pa-primary'
              disabled={a.tokens_disabled && a.frozen}
            >
              <Check />
              {keysAction}
            </button>
          </div>
        </form>
      )}
    </div>
  )
}
