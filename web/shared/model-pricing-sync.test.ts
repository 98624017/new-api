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
import assert from 'node:assert/strict'
import { test } from 'node:test'

import {
  buildSyncedPricingOptions,
  isUpstreamPricingSelected,
  modelPricingPayload,
  removeUpstreamPricing,
  selectUpstreamPricing,
} from './model-pricing-sync'

const modeKey = 'billing_setting.billing_mode'
const exprKey = 'billing_setting.billing_expr'
const options = {
  ModelPrice: { movie: 0.1, other: 2 },
  ModelRatio: { movie: 4 },
  CacheRatio: {},
  CreateCacheRatio: {},
  CompletionRatio: {},
  ImageRatio: {},
  AudioRatio: {},
  AudioCompletionRatio: {},
  [modeKey]: { movie: 'video_seconds' },
  [exprKey]: { movie: 'old expression' },
}
const diffs = {
  model_price: {
    current: 0.1,
    upstreams: { call: 0.1, token: null, seconds: 0.2 },
  },
  model_ratio: {
    current: 4,
    upstreams: { call: null, token: 4, seconds: null },
  },
  billing_mode: {
    current: 'video_seconds',
    upstreams: { call: 'ratio', token: 'ratio', seconds: 'same' },
  },
}

test('a single pricing update preserves explicit zero and accepts maps and JSON drafts', () => {
  assert.deepEqual(modelPricingPayload({
    ModelPrice: '{"movie":0}',
    'billing_setting.video_reference_price': { movie: 0.15 },
    [modeKey]: { movie: 'video_reference_price' },
    ExposeRatioEnabled: false,
  }), {
    ModelPrice: '{"movie":0}',
    'billing_setting.video_reference_price': '{"movie":0.15}',
    [modeKey]: '{"movie":"video_reference_price"}',
    ExposeRatioEnabled: 'false',
  })
})

test('same base price from two sources keeps the selected reference price and can be undone', () => {
  const mode = 'video_reference_price'
  const offers = {
    model_price: { current: 0.1, upstreams: { a: 0.1, b: 0.1, partial: 0.2 } },
    video_reference_price: { current: null, upstreams: { a: 0.15, b: 0 } },
    billing_mode: { current: 'video_seconds', upstreams: { a: mode, b: mode, partial: mode } },
  }
  const first = selectUpstreamPricing({}, offers, 'a', 'billing_mode', mode)
  const second = selectUpstreamPricing(first, offers, 'b', 'video_reference_price', 0)
  assert.deepEqual(second, { billing_mode: mode, model_price: 0.1, video_reference_price: 0 })
  assert.equal(isUpstreamPricingSelected(second, offers, 'a', 'model_price', 0.1), false)
  assert.deepEqual(selectUpstreamPricing(second, offers, 'partial', 'model_price', 0.2), second)
  const result = buildSyncedPricingOptions(options, { movie: second })
  assert.equal(result['billing_setting.video_reference_price'].movie, 0)
  assert.deepEqual(removeUpstreamPricing(second, 'video_reference_price'), {})
})

test('accepting a per-call quote at the same numeric price removes the per-second unit and stale expression', () => {
  const fields = selectUpstreamPricing({}, diffs, 'call', 'model_price', 0.1)
  const result = buildSyncedPricingOptions(options, { movie: fields })
  assert.deepEqual(result.ModelPrice, { movie: 0.1, other: 2 })
  assert.deepEqual(result.ModelRatio, {})
  assert.deepEqual(result[modeKey], {})
  assert.deepEqual(result[exprKey], {})
  assert.equal(options[modeKey].movie, 'video_seconds')
})

test('choosing the ordinary mode from a token source removes the fixed price even when the base ratio is unchanged', () => {
  const fields = selectUpstreamPricing(
    {},
    diffs,
    'token',
    'billing_mode',
    'ratio'
  )
  const result = buildSyncedPricingOptions(options, { movie: fields })
  assert.deepEqual(result.ModelPrice, { other: 2 })
  assert.deepEqual(result.ModelRatio, { movie: 4 })
  assert.deepEqual(result[modeKey], {})
})

test('a per-second selection carries the price from the same source including zero and can be undone', () => {
  const offers = {
    model_price: { current: null, upstreams: { video: 0, call: 0 } },
    billing_mode: {
      current: null,
      upstreams: { video: 'video_seconds', call: 'ratio' },
    },
  }
  const byUnit = selectUpstreamPricing(
    {},
    offers,
    'video',
    'billing_mode',
    'video_seconds'
  )
  const byPrice = selectUpstreamPricing({}, offers, 'video', 'model_price', 0)
  assert.deepEqual(byPrice, byUnit)
  assert.deepEqual(byPrice, { billing_mode: 'video_seconds', model_price: 0 })
  assert.equal(
    isUpstreamPricingSelected(byPrice, offers, 'video', 'model_price', 0),
    true
  )
  assert.equal(
    isUpstreamPricingSelected(byPrice, offers, 'call', 'model_price', 0),
    false
  )
  const result = buildSyncedPricingOptions(options, { movie: byUnit })
  assert.deepEqual(result.ModelPrice, { movie: 0, other: 2 })
  assert.deepEqual(result.ModelRatio, {})
  assert.equal(result[modeKey].movie, 'video_seconds')
  assert.deepEqual(removeUpstreamPricing(byUnit, 'model_price'), {})
  assert.deepEqual(removeUpstreamPricing(byUnit, 'billing_mode'), {})
})
