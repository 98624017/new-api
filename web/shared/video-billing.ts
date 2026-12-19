/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/

export function parseVideoSecondPrice(draft: string | undefined): number | null {
  if (!draft?.trim()) return null
  const price = Number(draft)
  return Number.isFinite(price) && price >= 0 ? price : null
}

export function videoRatePreview(rate: number | null, unit: string, empty: string) {
  if (rate === null) return empty
  const seconds = 10
  const total = Number((seconds * rate).toPrecision(12))
  return `${seconds} ${unit} × $${rate} = $${total}`
}

export function videoPricingExample(price: number, ratio: number) {
  const seconds = 3 + 5 * ratio
  return {
    price: String(price),
    ratio: String(ratio),
    seconds: String(seconds),
    total: String(Number((seconds * price).toPrecision(12))),
  }
}

export function isVideoSecondMode(mode: unknown): mode is 'video_seconds' | 'video_reference_price' {
  return mode === 'video_seconds' || mode === 'video_reference_price'
}

export function getModelBillingUnit(model: {
  quota_type: number
  billing_mode?: string
}): 'token' | 'request' | 'second' | undefined {
  if (model.quota_type === 0) return 'token'
  if (model.quota_type === 1) {
    return isVideoSecondMode(model.billing_mode) ? 'second' : 'request'
  }
}

export function getVideoCharge(other: {
  video_seconds?: unknown
  model_price?: number
} | null) {
  const seconds = other?.video_seconds
  const price = other?.model_price
  if (
    !seconds ||
    typeof seconds !== 'object' ||
    !('generation_seconds' in seconds) ||
    !('reference_seconds' in seconds) ||
    typeof price !== 'number' ||
    !Number.isFinite(price) ||
    price < 0
  ) {
    return null
  }

  const { generation_seconds: generation, reference_seconds: reference } = seconds
  if (
    typeof generation !== 'number' ||
    !Number.isSafeInteger(generation) ||
    generation < 1 ||
    typeof reference !== 'number' ||
    !Number.isSafeInteger(reference) ||
    reference < 0
  ) {
    return null
  }

  if ('has_reference' in seconds) {
    if (typeof seconds.has_reference !== 'boolean') return null
    return { generation, hasReference: seconds.has_reference, total: generation, price }
  }
  const ratio = 'reference_ratio' in seconds ? seconds.reference_ratio : 1
  if (typeof ratio !== 'number' || !Number.isFinite(ratio) || ratio < 0) return null
  const total = generation + reference * ratio
  if (!Number.isFinite(total)) return null
  return { generation, reference, ratio, total, price }
}

export function getVideoProbeRows(
  seconds: unknown,
  t: (key: string, values: Record<string, number>) => string
): Array<{ label: string; value: string }> {
  if (!seconds || typeof seconds !== 'object' || !('reference_probes' in seconds) ||
    !Array.isArray(seconds.reference_probes)) {
    return []
  }
  return seconds.reference_probes.flatMap((probe, index) => {
    if (!probe || !Number.isFinite(probe.duration_seconds) || probe.duration_seconds <= 0) {
      return []
    }
    const duration = { seconds: probe.duration_seconds }
    let value: string
    switch (probe.method) {
      case 'header_probe':
        value = t('Header probe succeeded ({{seconds}} s)', duration)
        break
      case 'full_download':
        value = t('Full download fallback succeeded ({{seconds}} s)', duration)
        break
      default:
        return []
    }
    if (Number.isSafeInteger(probe.reused_from) && probe.reused_from > 0 && probe.reused_from <= index) {
      value += ' · ' + t('Reused result from #{{index}}', { index: probe.reused_from })
    }
    return [{ label: t('Reference video #{{index}}', { index: index + 1 }), value }]
  })
}
