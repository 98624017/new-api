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
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import i18next from 'i18next'
import { initReactI18next } from 'react-i18next'

import { getVideoCharge, getVideoProbeRows } from '../../../../../shared/video-billing'
import { VideoReferencePrices } from '../components/video-reference-prices'
import { filterByQuotaType } from './filters'

test('public price rows display both zero and paid rates with the same group conversion', async () => {
  await i18next.createInstance().use(initReactI18next).init({ lng: 'en', resources: {} })
  const html = renderToStaticMarkup(createElement(VideoReferencePrices, {
    model: {
      id: 1, model_name: 'movie', quota_type: 1, model_ratio: 0, completion_ratio: 0,
      enable_groups: ['default'], billing_mode: 'video_reference_price',
      model_price: 0, video_reference_price: 0.15,
    },
    formatPrice: (model) => `$${(Number(model.model_price) * 2).toFixed(2)}`,
  }))
  assert.match(html, /Without reference video.*\$0\.00 \/ s/)
  assert.match(html, /With reference video.*\$0\.30 \/ s/)
})

test('separates per-second and per-request listings, even at the same price', () => {
  const base = {
    id: 1, model_name: 'fixed', quota_type: 1, model_price: 0.1,
    model_ratio: 0, completion_ratio: 0, enable_groups: ['default'],
  }
  const video = { ...base, model_name: 'video', billing_mode: 'video_seconds' }
  const token = { ...base, model_name: 'text', quota_type: 0 }
  const models = [base, video, token]
  assert.deepEqual(filterByQuotaType(models, 'request'), [base])
  assert.deepEqual(filterByQuotaType(models, 'second'), [video])
  assert.deepEqual(filterByQuotaType(models, 'token'), [token])
  assert.deepEqual(filterByQuotaType(models, 'all'), models)
})

test('two-rate video models use seconds and display the charged tier even at zero price', () => {
  const model = {
    id: 1, model_name: 'movie', quota_type: 1, model_price: 0.1,
    model_ratio: 0, completion_ratio: 0, enable_groups: ['default'],
    billing_mode: 'video_reference_price', video_reference_price: 0,
  }
  assert.deepEqual(filterByQuotaType([model], 'second'), [model])
  for (const hasReference of [true, false]) {
    const price = hasReference ? 0 : 0.1
    assert.deepEqual(getVideoCharge({
      model_price: price,
      video_seconds: { generation_seconds: 10, reference_seconds: 0, has_reference: hasReference },
    }), { generation: 10, hasReference, total: 10, price })
  }
})

test('uses the submitted duration snapshot for paid and zero-price log entries', () => {
  const video_seconds = { generation_seconds: 3, reference_seconds: 5 }
  for (const price of [0.1, 0]) {
    assert.deepEqual(getVideoCharge({ model_price: price, video_seconds }), {
      generation: 3, reference: 5, ratio: 1, total: 8, price,
    })
  }

  for (const [ratio, total] of [[0, 3], [0.5, 5.5], [2, 13]]) {
    assert.deepEqual(getVideoCharge({
      model_price: 0.1, video_seconds: { ...video_seconds, reference_ratio: ratio },
    }), { generation: 3, reference: 5, ratio, total, price: 0.1 })
  }
  assert.equal(getVideoCharge({ model_price: 0.1 }), null)
  assert.equal(getVideoCharge({ model_price: 0.1, video_seconds: { generation_seconds: 3 } }), null)
})

test('shows the recorded read method in reference order and tolerates older logs', () => {
  const t = (key: string, values: Record<string, number>) =>
    key.replaceAll(/{{(\w+)}}/g, (_, name: string) => String(values[name]))
  assert.deepEqual(getVideoProbeRows({ generation_seconds: 3, reference_seconds: 5 }, t), [])
  assert.deepEqual(getVideoProbeRows({ reference_probes: [
    { method: 'header_probe', duration_seconds: 1.2 },
    { method: 'full_download', duration_seconds: 2.2 },
    { method: 'full_download', duration_seconds: 2.2, reused_from: 2 },
  ] }, t), [
    { label: 'Reference video #1', value: 'Header probe succeeded (1.2 s)' },
    { label: 'Reference video #2', value: 'Full download fallback succeeded (2.2 s)' },
    { label: 'Reference video #3', value: 'Full download fallback succeeded (2.2 s) · Reused result from #2' },
  ])
})
