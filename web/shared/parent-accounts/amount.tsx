import type { ReactElement, RefObject } from 'react'

import type { Text } from './api'
import { amountDisplay, type Rate } from './money'
import type { useFunding } from './use-funding'

export function Amount(props: {
  raw: string | bigint
  rate?: Rate
  t: Text
  compact?: boolean
  signed?: boolean
}): ReactElement {
  const { raw, rate, t, compact, signed } = props
  const view = amountDisplay(raw, rate)
  if (!view) return <span>{String(raw)} quota</span>
  const numeric = BigInt(raw)
  const positive = signed && numeric > 0n
  const usdText = positive ? `+${view.usd}` : view.usd
  const pointsText =
    view.points && positive ? `+${view.points}` : view.points
  const title = pointsText ? `${pointsText} ${t('Points')}` : undefined
  return (
    <span
      className={positive ? 'pa-amount pa-positive' : 'pa-amount'}
      title={compact ? title : undefined}
    >
      <span>{usdText}</span>
      {!compact && pointsText && (
        <small>
          {pointsText} {t('Points')}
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
  amountInputRef?: RefObject<HTMLInputElement | null>
}): ReactElement {
  const { t, funding, disabled, amountInputRef } = props
  const { input, amount, invalid } = funding
  const micro = amount?.usd.startsWith('<')
  const hint = t('Use up to 3 decimals and at least 0.01 points.')
  function field(usd: boolean, converted: string): ReactElement {
    const active = input.usd === usd
    return (
      <input
        ref={usd ? amountInputRef : undefined}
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
      <label className={input.usd ? 'pa-field pa-field-active' : 'pa-field'}>
        <span>
          {t('Billing amount (USD)')}
          {amount?.approximate && !micro && ' ≈'}
        </span>
        {field(true, micro ? '' : (amount?.usd ?? ''))}
      </label>
      <label className={!input.usd ? 'pa-field pa-field-active' : 'pa-field'}>
        <span>{props.add ? t('Points to add') : t('Points')}</span>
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
