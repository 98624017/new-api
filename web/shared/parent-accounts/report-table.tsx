import { ChevronDown, ChevronRight, Link2, Unlink2 } from 'lucide-react'
import { useState, type ReactElement, type ReactNode } from 'react'

import { Amount } from './amount'
import type { RecordRow, Text } from './api'
import { beijingShortTime, beijingTime } from './billing-time'
import { actorLabel, recordLabel, statusTone } from './labels'
import { orderRateOf, type Rate } from './money'
import { OrderNumber } from './order-number'

type Column = [
  label: string,
  layout: string,
  render: (row: RecordRow) => ReactNode,
]

function taskChargeStatus(row: RecordRow, t: Text): string {
  if (row.status === 'failed' && 'net_quota' in row) return t('No charge')
  return typeof row.status === 'string' && row.status
    ? recordLabel(row.status, t, 'tasks')
    : '—'
}

export function ReportTable(props: {
  list: 'orders' | 'tasks' | 'channels' | 'audit'
  rows: RecordRow[]
  t: Text
  parentID?: number
  rate?: Rate
  stale: boolean
  onSelect: (id: number) => void
  onBind: (row: RecordRow) => void
  onCheckOrder?: (id: string, status: string) => void
}): ReactElement {
  const { list, rows, parentID, rate, stale, t } = props
  const [expanded, setExpanded] = useState<string>()
  const time: Column = [
    t('Time'),
    'pa-report-time',
    (row) => (
      <span title={beijingTime(row.created_at) || undefined}>
        {beijingShortTime(row.created_at) || '—'}
      </span>
    ),
  ]
  const actor: Column = [
    t('Operator'),
    'pa-more',
    (row) => (
      <>
        {actorLabel(row, t)}
        {row.actor_id ? ` #${row.actor_id}` : ''}
      </>
    ),
  ]
  const action: Column = [
    t('Action'),
    'pa-report-title',
    (row) =>
      typeof row.action === 'string' ? recordLabel(row.action, t) : '—',
  ]
  const order: Column = [
    t('Order ID'),
    'pa-more',
    (row) =>
      typeof row.order_id === 'string' && row.order_id ? (
        <OrderNumber value={row.order_id} t={t} />
      ) : (
        '—'
      ),
  ]
  const columns: Column[] = []
  let title: string
  switch (list) {
    case 'orders':
      title = t('Orders')
      columns.push(
        time,
        order,
        action,
        [t('Quantity'), 'pa-more', (row) => row.count ?? '—'],
        actor,
        [
          t('Total quota'),
          'pa-num',
          (row) =>
            typeof row.total_quota === 'string' ? (
              <Amount
                raw={row.total_quota}
                rate={orderRateOf(row.rate_version, rate)}
                t={t}
                compact
              />
            ) : (
              '—'
            ),
        ],
        [
          t('Status'),
          'pa-report-status',
          (row) => (
            <span className={`pa-tag ${statusTone(String(row.status ?? ''))}`}>
              {typeof row.status === 'string'
                ? recordLabel(row.status, t)
                : '—'}
            </span>
          ),
        ]
      )
      if (props.onCheckOrder) {
        columns.push([
          t('Action'),
          'pa-report-act',
          (row) =>
            row.actor_type === 'root' &&
            row.parent_id === parentID &&
            typeof row.order_id === 'string' ? (
              <button
                type='button'
                className='pa-btn pa-quiet'
                disabled={stale}
                onClick={() =>
                  props.onCheckOrder?.(String(row.order_id), String(row.status))
                }
              >
                {t('Check order')}
              </button>
            ) : (
              '—'
            ),
        ])
      }
      break
    case 'tasks':
      title = t('Usage and tasks')
      columns.push(
        time,
        order,
        [t('Model'), 'pa-report-title', (row) => row.model ?? '—'],
        [
          t('Token ID'),
          'pa-more',
          (row) => (row.token_id ? `#${row.token_id}` : '—'),
        ],
        [
          t('Result'),
          'pa-report-result',
          (row) =>
            typeof row.result === 'string' && row.result
              ? recordLabel(row.result, t)
              : '—',
        ],
        [
          t('Reason'),
          'pa-more',
          (row) =>
            typeof row.failure_reason === 'string' && row.failure_reason
              ? recordLabel(row.failure_reason, t)
              : '—',
        ],
        [
          t('Status'),
          'pa-report-status',
          (row) => (
            <span className={`pa-tag ${statusTone(String(row.status ?? ''))}`}>
              {taskChargeStatus(row, t)}
            </span>
          ),
        ],
        [
          t('Net quota'),
          'pa-num',
          (row) =>
            typeof row.net_quota === 'string' ? (
              <Amount raw={row.net_quota} rate={rate} t={t} compact />
            ) : (
              '—'
            ),
        ],
        [
          t('Refunded quota'),
          'pa-more pa-num',
          (row) =>
            typeof row.refunded_quota === 'string' ? (
              <Amount raw={row.refunded_quota} rate={rate} t={t} compact />
            ) : (
              '—'
            ),
        ]
      )
      break
    case 'channels':
      title = t('Client channels')
      columns.push(
        [t('Channel ID'), 'pa-more', (row) => row.channel_id ?? '—'],
        [t('Name'), 'pa-report-title', (row) => row.name ?? '—'],
        [
          t('Enabled'),
          'pa-report-status',
          (row) => (row.enabled ? t('Yes') : t('No')),
        ],
        [
          t('Parent ID'),
          'pa-report-owner',
          (row) => (row.parent_id ? `#${row.parent_id}` : '—'),
        ],
        [t('Version'), 'pa-more', (row) => row.version ?? '—'],
        [
          t('Action'),
          'pa-report-act',
          (row) => (
            <button
              type='button'
              className='pa-btn pa-quiet'
              disabled={stale || (!row.enabled && row.parent_id !== parentID)}
              onClick={() => props.onBind(row)}
            >
              {row.parent_id === parentID ? (
                <>
                  <Unlink2 />
                  {t('Unbind')}
                </>
              ) : (
                <>
                  <Link2 />
                  {row.parent_id ? t('Transfer binding') : t('Bind')}
                </>
              )}
            </button>
          ),
        ]
      )
      break
    case 'audit':
      title = t('Audit log')
      columns.push(time)
      if (!parentID) {
        columns.push([
          t('Parent ID'),
          'pa-report-owner',
          (row) =>
            Number(row.parent_id) > 0 ? (
              <button
                type='button'
                className='pa-link'
                onClick={() => props.onSelect(Number(row.parent_id))}
              >
                #{String(row.parent_id)}
              </button>
            ) : (
              '—'
            ),
        ])
      }
      columns.push(
        actor,
        action,
        [t('Target'), 'pa-more', (row) => row.target ?? '—'],
        [
          t('Result'),
          'pa-report-status',
          (row) => (
            <span className={`pa-tag ${statusTone(String(row.result ?? ''))}`}>
              {typeof row.result === 'string'
                ? recordLabel(row.result, t)
                : '—'}
            </span>
          ),
        ]
      )
  }
  const details = columns.filter(([, layout]) => layout.startsWith('pa-more'))
  return (
    <div className={stale ? 'pa-table pa-stale' : 'pa-table'}>
      <table className='pa-report' data-list={list} aria-label={title}>
        <thead>
          <tr>
            {columns.map(([label, layout]) => (
              <th key={layout + label} scope='col' className={layout}>
                {label}
              </th>
            ))}
            <th scope='col' className='pa-details-toggle'>
              {t('Details')}
            </th>
          </tr>
        </thead>
        {rows.map((row, index) => {
          const id =
            list === 'tasks'
              ? `${row.token_id}-${row.order_id ?? index}`
              : String(row.id ?? row.order_id ?? row.channel_id ?? index)
          const open = expanded === id
          return (
            <tbody key={id}>
              <tr>
                {columns.map(([label, layout, render]) => (
                  <td key={layout + label} className={layout}>
                    <span
                      className='pa-field-name'
                      aria-hidden='true'
                      data-label={label}
                    />
                    {render(row)}
                  </td>
                ))}
                <td className='pa-details-toggle'>
                  <button
                    type='button'
                    className='pa-icon-btn'
                    aria-label={t('Details')}
                    title={t('Details')}
                    aria-expanded={open}
                    onClick={() => setExpanded(open ? undefined : id)}
                  >
                    {open ? <ChevronDown /> : <ChevronRight />}
                  </button>
                </td>
              </tr>
              {open && (
                <tr className='pa-report-detail'>
                  <td colSpan={columns.length - details.length + 1}>
                    <dl>
                      {details.map(([label, , render]) => (
                        <div key={label}>
                          <dt>{label}</dt>
                          <dd>{render(row)}</dd>
                        </div>
                      ))}
                    </dl>
                  </td>
                </tr>
              )}
            </tbody>
          )
        })}
      </table>
    </div>
  )
}
