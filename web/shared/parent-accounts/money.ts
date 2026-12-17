import { balance, quota, type Summary } from './api'

export type Rate = Pick<Summary, 'quota_per_unit' | 'points_per_unit'>

// 历史订单的美元比例以原单为准，无法换算时只展示原始 quota。
export function orderRateOf(version: unknown, rate?: Rate): Rate {
  return {
    quota_per_unit: typeof version === 'string' ? version : '',
    points_per_unit: rate?.points_per_unit,
  }
}

export function unitOf(rate?: Rate): bigint | undefined {
  const unit = rate?.quota_per_unit
  if (!unit || !/^[1-9]\d{0,15}$/.test(unit)) return
  const value = BigInt(unit)
  if (value <= BigInt(Number.MAX_SAFE_INTEGER)) return value
}

const scale = 1000n
const minFunding = 10n // 0.01 积分

function parseMilli(value: string): bigint | undefined {
  if (!/^(?:0|[1-9]\d{0,18})(?:\.\d{1,3})?$/.test(value)) return
  const [whole, fraction = ''] = value.split('.')
  return BigInt(whole + fraction.padEnd(3, '0'))
}

function decimal(value: bigint, group: boolean, trim: boolean): string {
  const whole = value / scale
  const milli = String(value % scale).padStart(3, '0')
  const fraction = trim ? milli.replace(/0+$/, '') : milli
  return (
    (group ? whole.toLocaleString('en-US') : String(whole)) +
    (fraction ? '.' + fraction : '')
  )
}

export function amountDisplay(
  raw: string | bigint,
  rate?: Rate
): { usd: string; points?: string } | undefined {
  const unit = unitOf(rate)
  if (!unit || !balance.safeParse(String(raw)).success) return
  const value = BigInt(raw)
  const sign = value < 0n ? '−' : ''
  const magnitude = value < 0n ? -value : value
  const milliUSD = (magnitude * scale + unit / 2n) / unit
  const usd =
    sign +
    (magnitude && !milliUSD ? '<$0.001' : '$' + decimal(milliUSD, true, false))
  if (!rate?.points_per_unit) return { usd }
  const points =
    (magnitude * BigInt(rate.points_per_unit) * scale + unit / 2n) / unit
  return {
    usd,
    points:
      sign + (magnitude && !points ? '<0.001' : decimal(points, true, true)),
  }
}

export type FundingInput = { usd: boolean; value: string }
export type FundingAmount = {
  points: string
  usd: string
  approximate: boolean
  raw: string
}

// 只从主动编辑的一侧换算。辅助美元数最多三位，不能反算提交面额。
export function fundingAmount(
  input: FundingInput,
  rate: Rate
): FundingAmount | undefined {
  const unit = unitOf(rate)
  const perUnit = rate.points_per_unit
  const value = parseMilli(
    input.usd ? input.value.replace(',', '.') : input.value
  )
  if (
    !unit ||
    !perUnit ||
    !Number.isSafeInteger(perUnit) ||
    perUnit < 1 ||
    value === undefined
  ) {
    return
  }
  const base = BigInt(perUnit)
  const milliPoints = input.usd ? value * base : value
  if (milliPoints < minFunding) return
  const points = decimal(milliPoints, false, true)
  if (points.length > 20) return
  const divisor = scale * base
  const raw = String((milliPoints * unit + divisor / 2n) / divisor)
  if (raw === '0' || !quota.safeParse(raw).success) return
  const milliUSD = (milliPoints + base / 2n) / base
  return {
    points,
    raw,
    usd: milliUSD ? decimal(milliUSD, false, false) : '<0.001',
    approximate: milliPoints % base !== 0n,
  }
}

export function validReceiptPoints(text: string): boolean {
  const value = parseMilli(text)
  return text.length <= 20 && value !== undefined && value > 0n
}

export function usdBound(text: string, rate?: Rate): string | undefined {
  const unit = unitOf(rate)
  const negative = text.startsWith('-')
  const value = parseMilli((negative ? text.slice(1) : text).replace(',', '.'))
  if (!unit || value === undefined || (negative && !value)) return
  const magnitude = (value * unit + scale / 2n) / scale
  const result = balance.safeParse(String(negative ? -magnitude : magnitude))
  if (result.success) return result.data
}

// 限额直接存 quota。保留细到 1 quota 的旧上限，不能用报表的舍入值回填。
export function limitUSD(raw: string, unit: bigint): string {
  const value = BigInt(raw)
  const fraction = String(((value % unit) * 10n ** 16n + unit / 2n) / unit)
    .padStart(16, '0')
    .replace(/0+$/, '')
  return String(value / unit) + (fraction ? '.' + fraction.padEnd(2, '0') : '')
}

export function limitQuota(
  usd: string,
  unit: bigint,
  original: string
): string | undefined {
  if (usd === limitUSD(original, unit)) return original
  if (!/^(?:0|[1-9]\d{0,18})(?:[.,]\d{0,16})?$/.test(usd)) return
  const [whole, fraction = ''] = usd.split(/[.,]/)
  const scaled = BigInt(whole + fraction) * unit
  const divisor = 10n ** BigInt(fraction.length)
  if (scaled % divisor) return
  const parsed = quota.safeParse(String(scaled / divisor))
  if (parsed.success) return parsed.data
}
