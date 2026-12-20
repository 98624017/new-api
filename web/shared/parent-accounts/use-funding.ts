import { useState } from 'react'

import type { Text } from './api'
import {
  amountDisplay,
  fundingAmount,
  type FundingAmount,
  type Rate,
} from './money'

export function fundingLabel(
  raw: string,
  points: string,
  rate: Rate,
  t: Text
): string {
  const usd = amountDisplay(raw, rate)?.usd ?? `${raw} quota`
  return `${usd} · ${points} ${t('Points')}`
}

export function useFunding(rate: Rate) {
  const [input, setInput] = useState({ usd: true, value: '', edited: false })
  const [finished, setFinished] = useState(false)
  const amount = fundingAmount(input, rate)
  const validate = (): FundingAmount | undefined => {
    setFinished(true)
    return amount
  }
  return {
    amount,
    validate,
    invalid: finished && !amount,
    input,
    edit(usd: boolean, value: string): void {
      setInput({ usd, value, edited: true })
      setFinished(false)
    },
    reset(): void {
      setInput({ usd: true, value: '', edited: false })
      setFinished(false)
    },
  }
}
