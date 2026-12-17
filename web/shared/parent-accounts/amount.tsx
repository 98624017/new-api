import type { ReactElement } from 'react'

import type { Text } from './api'
import { amountDisplay, type Rate } from './money'
import type { useFunding } from './use-funding'

export function Amount(props: {
  raw: string | bigint
  rate?: Rate
  t: Text
}): ReactElement {
  const { raw, rate, t } = props
  const view = amountDisplay(raw, rate)
  if (!view) return <span>{String(raw)} quota</span>
  return (
    <span className='pa-amount'>
      <span>{view.usd}</span>
      {view.points && (
        <small>
          {view.points} {t('Points')}
        </small>
      )}
      <small className='pa-raw'>{String(raw)} quota</small>
    </span>
  )
}

export function FundingFields(props: {
  t: Text
  funding: ReturnType<typeof useFunding>
  add?: boolean
  disabled?: boolean
}): ReactElement {
  const { t, funding, disabled } = props
  const { input, amount, invalid } = funding
  const micro = amount?.usd.startsWith('<')
  const hint = t('Use up to 3 decimals and at least 0.01 points.')
  function field(usd: boolean, converted: string): ReactElement {
    const active = input.usd === usd
    return (
      <input
        name={usd ? 'usd' : 'points'}
        inputMode='decimal'
        value={active ? input.value : converted}
        placeholder={usd && micro ? amount?.usd : undefined}
        onChange={(e) => funding.edit(usd, e.target.value)}
        onBlur={() => {
          if (active && input.edited) funding.validate()
        }}
        onInvalid={funding.validate}
        required={active}
        disabled={disabled}
        aria-invalid={active && invalid}
      />
    )
  }
  return (
    <>
      <label>
        <span>
          {t('Billing amount (USD)')}
          {amount?.approximate && !micro && ' ≈'}
        </span>
        {field(true, micro ? '' : (amount?.usd ?? ''))}
      </label>
      <label>
        {props.add ? t('Points to add') : t('Points')}
        {field(false, amount?.points ?? '')}
      </label>
      {invalid && (
        <div role='alert' className='pa-span'>
          {hint}
        </div>
      )}
    </>
  )
}
