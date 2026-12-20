import { useState, type ReactElement } from 'react'

import { Amount } from './amount'
import { entryDeltaQuota, type RecordRow, type Text } from './api'
import { beijingShortTime, beijingTime } from './billing-time'
import { actorLabel, recordLabel } from './labels'
import type { Rate } from './money'
import { OrderNumber } from './order-number'

export function LedgerTable(props: {
  rows: RecordRow[]
  t: Text
  rate?: Rate
  recent?: boolean
  stale?: boolean
}): ReactElement {
  const { rows, t, rate, recent } = props
  const [expanded, setExpanded] = useState<string>()
  const layout = recent ? 'pa-recent2' : 'pa-all2'
  return (
    <table
      className={props.stale ? 'pa-dense pa-stale' : 'pa-dense'}
      aria-label={recent ? t('Recent ledger') : t('Ledger')}
    >
      <thead>
        <tr className={`pa-lineitem pa-book ${layout} pa-cols`}>
          <th scope='col' className='pa-col pa-time2'>
            {t('Time')}
          </th>
          <th scope='col' className='pa-col pa-biz'>
            {t('Action')}
          </th>
          {!recent && (
            <th scope='col' className='pa-col pa-payid'>
              {t('Original reference')}
            </th>
          )}
          <th scope='col' className='pa-col pa-by2'>
            {t('Operator')}
          </th>
          <th scope='col' className='pa-col pa-amt'>
            {t('Available delta')}
          </th>
          <th scope='col' className='pa-col pa-after2'>
            {t('Balance after')}
          </th>
        </tr>
      </thead>
      {rows.map((row, index) => {
        const id = String(row.id ?? row.order_id ?? index)
        const open = expanded === id
        const action =
          typeof row.action === 'string' ? recordLabel(row.action, t) : '—'
        const note = typeof row.note === 'string' ? row.note.trim() : ''
        const reference = typeof row.order_id === 'string' && row.order_id
        const toggle = () => setExpanded(open ? undefined : id)
        return (
          <tbody key={id}>
            <tr
              className={`pa-lineitem pa-book ${layout} pa-row-item`}
              onClick={(event) => {
                if (!(event.target as Element).closest('button')) toggle()
              }}
            >
              <td
                className='pa-col pa-time2'
                title={beijingTime(row.created_at) || undefined}
              >
                {beijingShortTime(row.created_at) || '—'}
              </td>
              <td className='pa-col pa-biz'>
                <button
                  type='button'
                  className='pa-biz'
                  aria-expanded={open}
                  onClick={toggle}
                  title={note ? `${action} · ${note}` : action}
                >
                  <b>{action}</b>
                  {note && <em> · {note}</em>}
                </button>
              </td>
              {!recent && (
                <td className='pa-col pa-payid'>
                  {reference ? <OrderNumber value={reference} t={t} /> : '—'}
                </td>
              )}
              <td className='pa-col pa-by2'>{actorLabel(row, t)}</td>
              <td className='pa-col pa-amt'>
                <Amount
                  raw={entryDeltaQuota(row)}
                  rate={rate}
                  t={t}
                  compact
                  signed
                />
              </td>
              <td className='pa-col pa-after2'>
                {typeof row.available_quota === 'string' ? (
                  <Amount raw={row.available_quota} rate={rate} t={t} compact />
                ) : (
                  '—'
                )}
              </td>
            </tr>
            {open && (
              <tr>
                <td colSpan={recent ? 5 : 6} className='pa-row-detail'>
                  {reference && <OrderNumber value={reference} label t={t} />}
                  <span>
                    {t('Time')}: {beijingTime(row.created_at) || '—'}
                  </span>
                  {typeof row.quota === 'string' && (
                    <span>
                      {t('Quota')}:{' '}
                      <Amount
                        raw={row.quota}
                        rate={rate}
                        t={t}
                        compact
                        signed
                      />
                    </span>
                  )}
                  {row.token_id ? (
                    <span>
                      {t('Token ID')}: #{String(row.token_id)}
                    </span>
                  ) : null}
                  {row.code_id ? (
                    <span>
                      {t('Code ID')}: #{String(row.code_id)}
                    </span>
                  ) : null}
                  <span>
                    {t('Operator')}: {actorLabel(row, t)}
                    {row.actor_id ? ` #${row.actor_id}` : ''}
                  </span>
                  {note && (
                    <span>
                      {t('Note')}: {note}
                    </span>
                  )}
                </td>
              </tr>
            )}
          </tbody>
        )
      })}
    </table>
  )
}
