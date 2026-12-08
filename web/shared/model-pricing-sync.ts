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

const ratioOptions = {
  model_ratio: 'ModelRatio',
  completion_ratio: 'CompletionRatio',
  cache_ratio: 'CacheRatio',
  create_cache_ratio: 'CreateCacheRatio',
  image_ratio: 'ImageRatio',
  audio_ratio: 'AudioRatio',
  audio_completion_ratio: 'AudioCompletionRatio',
}

export const ratioSyncFields = Object.keys(ratioOptions)
const modeKey = 'billing_setting.billing_mode'
const exprKey = 'billing_setting.billing_expr'
type Value = number | string
type Fields = Record<string, Value>
type Difference = {
  current: Value | null
  upstreams: Record<string, Value | null>
}
type Differences = Partial<Record<string, Difference>>

function sourceValue(difference: Difference | undefined, source: string) {
  const value = difference?.upstreams[source]
  return value === 'same' ? difference?.current : value
}

export function preferredUpstreamField<Field extends string>(
  differences: Differences,
  field: Field,
  source: string
): Field | 'billing_expr' | 'model_price' {
  const expr = differences.billing_expr?.upstreams[source]
  if (expr != null && expr !== 'same') return 'billing_expr'
  if (
    sourceValue(differences.billing_mode, source) === 'video_seconds' &&
    ratioSyncFields.includes(field)
  ) {
    return 'model_price'
  }
  return field
}

export function selectUpstreamPricing(
  current: Fields,
  differences: Differences,
  source: string,
  field: string,
  value: Value
): Fields {
  const mode = sourceValue(differences.billing_mode, source)
  const selection: Fields = { [field]: value }
  if (mode === 'video_seconds' || mode === 'ratio' || mode === 'tiered_expr') {
    selection.billing_mode = mode
  }

  if (field === 'billing_expr' || mode === 'tiered_expr') {
    selection.billing_mode = 'tiered_expr'
    const expr = sourceValue(differences.billing_expr, source)
    if (typeof expr === 'string') selection.billing_expr = expr
  } else if (
    field === 'billing_mode' ||
    (mode && mode !== differences.billing_mode?.current)
  ) {
    const price = sourceValue(differences.model_price, source)
    const ratio = sourceValue(differences.model_ratio, source)
    if (price != null) selection.model_price = price
    else if (mode === 'ratio' && ratio != null) selection.model_ratio = ratio
  }

  const next = { ...current }
  if (mode !== 'tiered_expr' && field !== 'billing_expr') {
    delete next.billing_expr
    delete next.billing_mode
  }
  if ('model_price' in selection || mode === 'video_seconds') {
    for (const key of ratioSyncFields) delete next[key]
    if (field === 'billing_mode') delete next.model_price
  } else if (ratioSyncFields.some((key) => key in selection)) {
    delete next.model_price
  }
  return { ...next, ...selection }
}

export function isUpstreamPricingSelected(
  selected: Fields | undefined,
  differences: Differences,
  source: string,
  field: string,
  value: Value | null | undefined
) {
  if (!selected || value == null || value === 'same') return false
  const unit = sourceValue(differences.billing_mode, source)
  if (unit && unit !== selected.billing_mode) return false
  if (field === 'billing_mode' && unit !== 'tiered_expr') {
    for (const base of ['model_price', 'model_ratio']) {
      const quote = sourceValue(differences[base], source)
      if (quote != null) {
        return (
          selected[field] === value && Number(selected[base]) === Number(quote)
        )
      }
    }
  }
  if (field === 'model_price' || ratioSyncFields.includes(field)) {
    return (
      selected[field] != null &&
      Number.isFinite(Number(value)) &&
      Number(selected[field]) === Number(value)
    )
  }
  return selected[field] === value
}

export function removeUpstreamPricing(current: Fields, field: string): Fields {
  const next = { ...current }
  delete next[field]
  if (field === 'billing_mode') {
    delete next.billing_expr
    if (current.billing_mode !== 'tiered_expr') {
      delete next.model_price
      for (const key of ratioSyncFields) delete next[key]
    }
  } else if (
    field === 'billing_expr' ||
    (next.billing_mode !== 'tiered_expr' &&
      !('model_price' in next) &&
      !ratioSyncFields.some((key) => key in next))
  ) {
    delete next.billing_mode
  }
  return next
}

export function buildSyncedPricingOptions(
  currentOptions: Record<string, Fields>,
  resolutions: Record<string, Fields>
) {
  const options = Object.fromEntries(
    Object.entries(currentOptions).map(([key, values]) => [key, { ...values }])
  )
  for (const [model, fields] of Object.entries(resolutions)) {
    const hasRatios = ratioSyncFields.some((field) => field in fields)
    if ('model_price' in fields || fields.billing_mode === 'video_seconds') {
      for (const key of Object.values(ratioOptions)) delete options[key][model]
    } else if (hasRatios) {
      delete options.ModelPrice[model]
    }

    if (
      fields.billing_mode === 'ratio' ||
      (!fields.billing_mode &&
        hasRatios &&
        options[modeKey][model] === 'video_seconds')
    ) {
      delete options[modeKey][model]
      delete options[exprKey][model]
    } else if (fields.billing_mode != null) {
      options[modeKey][model] = fields.billing_mode
      if (fields.billing_mode === 'video_seconds') {
        delete options[exprKey][model]
      }
    }
    if ('billing_expr' in fields) options[exprKey][model] = fields.billing_expr
    if ('model_price' in fields) {
      options.ModelPrice[model] = Number(fields.model_price)
    }
    for (const [field, option] of Object.entries(ratioOptions)) {
      if (field in fields) options[option][model] = Number(fields[field])
    }
  }
  return options
}
