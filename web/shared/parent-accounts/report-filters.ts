import type { Body } from './api'
import { billingTimestamp } from './billing-time'
import { usdBound, type Rate } from './money'

export function reportParams(
  filters: Record<string, string>,
  rate?: Rate
): Body | undefined {
  const { from, to, min_usd, max_usd, ...other } = filters
  const params: Body = { ...other }
  const start = from ? billingTimestamp(from, false) : undefined
  const end = to ? billingTimestamp(to, true) : undefined
  if ((from && !start) || (to && !end) || (start && end && start > end)) return
  if (start) params.from = start
  if (end) params.to = end
  const min = min_usd ? usdBound(min_usd, rate) : undefined
  const max = max_usd ? usdBound(max_usd, rate) : undefined
  if (
    (min_usd && !min) ||
    (max_usd && !max) ||
    (min && max && BigInt(min) > BigInt(max))
  ) {
    return
  }
  if (min) params.min_quota = min
  if (max) params.max_quota = max
  return params
}
