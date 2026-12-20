// 账务日与 026 的 parentDay 一样，固定使用 UTC+8。
const beijingOffset = 8 * 3600

export function beijingTime(seconds: unknown): string {
  if (typeof seconds !== 'number' && typeof seconds !== 'string') return ''
  const value = Number(seconds)
  if (!Number.isSafeInteger(value) || value <= 0 || value > 253402300799) {
    return ''
  }
  return new Date((value + beijingOffset) * 1000)
    .toISOString()
    .slice(0, 19)
    .replace('T', ' ')
}

export function beijingShortTime(seconds: unknown): string {
  const full = beijingTime(seconds)
  return full ? full.slice(5, 16) : ''
}

export function billingTimestamp(
  value: string,
  end: boolean
): number | undefined {
  if (!/^\d{4}-\d\d-\d\dT\d\d:\d\d$/.test(value)) return
  const seconds = Date.parse(`${value}:00+08:00`) / 1000
  if (beijingTime(seconds).replace(' ', 'T').slice(0, 16) !== value) return
  // 日期控件只选到分钟，结束分钟的最后一秒也在区间内。
  return seconds + (end ? 59 : 0)
}
