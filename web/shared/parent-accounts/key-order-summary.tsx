import type { ReactElement } from 'react'

import { Amount } from './amount'
import type { Text } from './api'
import type { KeyOrder } from './key-orders'
import type { Rate } from './money'

export function KeyOrderSummary(props: {
  accountLabel: string
  order: KeyOrder
  rate: Rate
  t: Text
}): ReactElement {
  const { order, rate, t } = props
  const item = order.count === 1 ? order.items[0] : undefined
  return (
    <>
      <dl className='pa-summary'>
        <div>
          <dt>{t('Parent account')}</dt>
          <dd>{props.accountLabel}</dd>
        </div>
        <div>
          <dt>{t('Super administrator')}</dt>
          <dd>#{order.actor_id}</dd>
        </div>
        {item ? (
          <div>
            <dt>{t('Token ID')}</dt>
            <dd>
              {[item.token_id || '', item.mask, item.note]
                .filter(Boolean)
                .join(' · ') || '—'}
            </dd>
          </div>
        ) : (
          <div>
            <dt>{t('Quantity')}</dt>
            <dd>{order.count}</dd>
          </div>
        )}
        {(!item || !!item.points) && (
          <>
            <div>
              <dt>{t('Total quota')}</dt>
              <dd>
                <Amount raw={order.total_quota} rate={rate} t={t} />
              </dd>
            </div>
            <div>
              <dt>{t('Available quota')}</dt>
              <dd className='pa-transition'>
                <Amount raw={order.available_before} rate={rate} t={t} /> →
                <Amount raw={order.available_after} rate={rate} t={t} />
              </dd>
            </div>
          </>
        )}
        {item && order.action === 'add' && order.status === 'prepared' && (
          <div>
            <dt>{t('Estimated key balance')}</dt>
            <dd className='pa-transition'>
              <Amount raw={item.remain_quota} rate={rate} t={t} /> →
              <Amount
                raw={BigInt(item.remain_quota) + BigInt(item.quota)}
                rate={rate}
                t={t}
              />
            </dd>
          </div>
        )}
      </dl>
      {!item && (
        <div className='pa-table' tabIndex={0}>
          <table aria-label={t('Check order')}>
            <thead>
              <tr>
                <th scope='col'>{t('Token ID')}</th>
                <th scope='col'>{t('Masked credential')}</th>
                <th scope='col'>{t('Note')}</th>
                <th scope='col'>{t('Quota')}</th>
              </tr>
            </thead>
            <tbody>
              {order.items.map((line, index) => (
                <tr key={line.token_id || `unissued-${index}`}>
                  <td>{line.token_id || '—'}</td>
                  <td>{line.mask || '—'}</td>
                  <td>{line.note || '—'}</td>
                  <td>
                    <Amount raw={line.quota} rate={rate} t={t} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </>
  )
}
