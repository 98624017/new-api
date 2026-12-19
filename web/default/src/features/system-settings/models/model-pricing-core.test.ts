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

import { parseVideoSecondPrice } from '../../../../../shared/video-billing'
import {
  buildModelPricingDraft,
  buildPreviewRows,
  EMPTY_LANE_ENABLED,
  EMPTY_LANE_PRICES,
} from './model-pricing-core'
import { getPriceSummary } from './model-pricing-snapshots'

test('a video quote accepts a free rate and rejects an unfinished or invalid price', () => {
  assert.equal(parseVideoSecondPrice('0'), 0)
  assert.equal(parseVideoSecondPrice('.2'), 0.2)
  for (const draft of [undefined, '', '.', '-0.1', 'Infinity']) {
    assert.equal(parseVideoSecondPrice(draft), null)
  }
})

test('switching price units persists just the active fields, including explicit zero', () => {
  const values = {
    name: 'video',
    price: '0',
    videoReferenceRatio: '0',
    ratio: '1.5',
    completionRatio: '2',
  }
  assert.deepEqual(buildModelPricingDraft(values, 'per-token', '', ''), {
    name: 'video',
    billingMode: 'per-token',
    ratio: '1.5',
    completionRatio: '2',
  })
  assert.deepEqual(buildModelPricingDraft(values, 'video_seconds', '', ''), {
    name: 'video',
    billingMode: 'video_seconds',
    price: '0',
    videoReferenceRatio: '0',
  })
})

test('two video prices retain zero without carrying the reference duration multiplier', () => {
  const values = { name: 'movie', price: '0', videoReferencePrice: '0.15', videoReferenceRatio: '3' }
  const mode = 'video_reference_price'
  assert.deepEqual(buildModelPricingDraft(values, mode, '', ''), {
    name: 'movie', billingMode: mode, price: '0', videoReferencePrice: '0.15',
  })
  const rows = buildPreviewRows(values, mode, '', '', '', EMPTY_LANE_PRICES, EMPTY_LANE_ENABLED, (key) => key)
  assert.deepEqual(rows.map((row) => row.value), ['10 s × $0 = $0', '10 s × $0.15 = $1.5'])
})

test('the per-second summary distinguishes a missing price from a free rate', () => {
  const video = {
    name: 'video',
    billingMode: 'video_seconds',
    ratio: '1',
    hasConflict: false,
  }
  const t = (key: string) => key
  assert.equal(getPriceSummary({ ...video, price: '' }, t), 'Unset price')
  assert.equal(getPriceSummary({ ...video, price: '0' }, t), '$0 / s')
})

test('the per-second pricing example includes both rounded references, generation and the total at the entered rate', () => {
  const translate = (key: string, data: Record<string, string> = {}) =>
    key.replaceAll(/\{\{(\w+)\}\}/g, (_, name: string) => data[name])
  const rows = buildPreviewRows(
    { name: 'video', price: '0.1', videoReferenceRatio: '0.5' },
    'video_seconds',
    '',
    '',
    '',
    EMPTY_LANE_PRICES,
    EMPTY_LANE_ENABLED,
    translate
  )
  assert.match(
    rows.find((row) => row.label === 'Example')?.value ?? '',
    /3 s generated .*1\.2 s → 2 s, 2\.2 s → 3 s.*× 0\.5 = 5\.5 s.*\$0\.1\/s.*\$0\.55/
  )
})
