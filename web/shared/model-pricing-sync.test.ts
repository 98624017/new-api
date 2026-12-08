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
