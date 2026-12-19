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
import { useTranslation } from 'react-i18next'

import type { PricingModel } from '../types'

export function VideoReferencePrices(props: {
  model: PricingModel
  formatPrice: (model: PricingModel) => string
}) {
  const { t } = useTranslation()
  const rates = [
    { label: t('Without reference video'), price: props.model.model_price },
    { label: t('With reference video'), price: props.model.video_reference_price },
  ]
  return (
    <span className='grid w-full gap-1 text-xs font-normal whitespace-normal'>
      {rates.map(({ label, price }) => (
        <span key={label} className='flex flex-wrap items-baseline justify-between gap-x-2'>
          <span className='text-muted-foreground font-sans'>{label}</span>
          <span className='text-foreground font-mono font-semibold whitespace-nowrap tabular-nums'>
            {price == null ? t('Unset price') : `${props.formatPrice({ ...props.model, model_price: price })} / ${t('s')}`}
          </span>
        </span>
      ))}
    </span>
  )
}
