import { useEffect, useRef, useState } from 'react'

import {
  pageSchema,
  ParentWriteError,
  readParent,
  safeRow,
  writeParent,
  type ParentAPI,
  type RecordRow,
  type Text,
} from './api'

export const referencePattern = /^[A-Za-z0-9_-]{8,64}$/

export type AdjustmentOrder = {
  body: {
    parent_id: number
    action: 'deposit' | 'credit' | 'debit'
    reference: string
    points: string
    reason: string
    rate_version: string
  }
  delta: string
  changeText: string
}

type Pending = {
  reference: string
  order?: AdjustmentOrder
  entry?: RecordRow
  missing?: boolean
}

export function matchesAdjustment(
  row: RecordRow,
  order: AdjustmentOrder
): boolean {
  const { body, delta } = order
  return (
    row.parent_id === body.parent_id &&
    row.order_id === body.reference &&
    row.action === body.action &&
    row.available_delta === delta &&
    row.note === body.reason
  )
}

// 账务接口仅返回中文 message，未知错误不直接展示服务端原文。
export function adjustmentRejection(error: ParentWriteError, t: Text): string {
  if (error.status === 403) return t('Operation expired. Please verify again.')
  if (error.status === 429) return t('Rate limited')
  if (error.stage === 'authorize') {
    return t('Authorization failed. Verify again to submit this transaction.')
  }
  switch (error.message) {
    case '订单无效或已关闭，请核对原单':
      return t(
        'This reference has different ledger details. Check the original transaction.'
      )
    case '可用额度不足，请刷新余额':
      return t('Available quota is insufficient for this debit.')
    case '账务正在核对，暂不能操作':
      return t('Balance discrepancy. Funding operations are suspended.')
    case '积分换算已更改，请刷新后重新核对':
      return t(
        'The conversion rate changed. Refresh and check the amount again.'
      )
    case '请检查面额、数量和额度上限':
      return t('Check the amount and quota limits.')
    case '请求内容有误，请核对填写的资料':
      return t('Invalid request')
    default:
      return t('Check the original transaction before retrying.')
  }
}

export function useAdjustment(
  api: ParentAPI['api'],
  operatorID: number,
  parentID: number | undefined,
  t: Text,
  refresh: () => void
) {
  const key = `parent-adjustment:${operatorID}:${parentID}`
  const [pending, setPending] = useState<Pending>()
  const [receipt, setReceipt] = useState<AdjustmentOrder>()
  const [busy, setBusy] = useState<'submit' | 'lookup'>()
  const [error, setError] = useState('')
  const [memoryOnly, setMemoryOnly] = useState(false)
  const scope = useRef<AbortController | null>(null)
  const unsaved = useRef(new Map<string, string>())

  useEffect(() => {
    const controller = new AbortController()
    scope.current = controller
    setBusy(undefined)
    setError('')
    setReceipt(undefined)
    setPending(undefined)
    if (parentID) {
      let reference = unsaved.current.get(key)
      try {
        reference ??= sessionStorage.getItem(key) ?? undefined
        // 部分浏览器允许读取但禁止写入。仅在没有未决单号时试写。
        if (!reference) {
          sessionStorage.setItem(key, '')
          sessionStorage.removeItem(key)
        }
        setMemoryOnly(unsaved.current.has(key))
      } catch {
        setMemoryOnly(true)
      }
      if (reference && referencePattern.test(reference)) {
        setPending({ reference })
      }
    }
    return () => controller.abort()
  }, [key, parentID])

  function forgetReference(): void {
    if (unsaved.current.delete(key)) return
    try {
      sessionStorage.removeItem(key)
    } catch {
      setError(t('Check the original transaction before retrying.'))
    }
  }

  function resolve(order?: AdjustmentOrder): void {
    if (!order && !pending?.entry) return
    setError('')
    forgetReference()
    setPending(undefined)
    setReceipt(order)
    refresh()
  }

  async function submit(order: AdjustmentOrder): Promise<void> {
    const signal = scope.current?.signal
    if (
      !signal ||
      signal.aborted ||
      busy ||
      order.body.parent_id !== parentID
    ) {
      return
    }
    if (pending && (!pending.missing || pending.order !== order)) return
    const reference = order.body.reference
    setError('')
    setBusy('submit')
    let submitStarted = false
    try {
      await writeParent(api, 'adjust', order.body, signal, () => {
        // 授权中断不会产生流水。拿到凭证后、发送入账请求前才留存单号。
        try {
          sessionStorage.setItem(key, reference)
          unsaved.current.delete(key)
          setMemoryOnly(false)
        } catch (err) {
          setMemoryOnly(true)
          if (!memoryOnly) throw err
          unsaved.current.set(key, reference)
        }
        submitStarted = true
      })
    } catch (err) {
      if (signal.aborted) return
      if (!submitStarted) {
        if (err instanceof ParentWriteError) {
          setError(adjustmentRejection(err, t))
        }
        return
      }
      if (err instanceof ParentWriteError && err.kind === 'rejected') {
        if (!pending) forgetReference()
        setError(adjustmentRejection(err, t))
      } else {
        setReceipt(undefined)
        setPending({ reference, order })
      }
      return
    } finally {
      if (!signal.aborted) setBusy(undefined)
    }
    if (!signal.aborted) resolve(order)
  }

  async function lookup(): Promise<void> {
    const signal = scope.current?.signal
    if (!pending || busy || !parentID || !signal || signal.aborted) return
    const { reference, order } = pending
    setError('')
    setBusy('lookup')
    try {
      const raw = await readParent(
        api,
        'entries',
        {
          parent_id: parentID,
          batch: reference,
          page: 1,
          limit: 10,
        },
        signal
      )
      if (signal.aborted) return
      const page = pageSchema.parse(raw)
      const entry = page.items
        .map(safeRow)
        .find(
          (row) =>
            row.parent_id === parentID &&
            row.order_id === reference &&
            (row.action === 'deposit' ||
              row.action === 'credit' ||
              row.action === 'debit')
        )
      if (
        entry &&
        order &&
        page.total === 1 &&
        matchesAdjustment(entry, order)
      ) {
        resolve(order)
        return
      }
      setPending({ reference, order, entry, missing: !entry })
    } catch {
      if (!signal.aborted) {
        setError(t('Could not load records. Refresh to retry.'))
      }
    } finally {
      if (!signal.aborted) setBusy(undefined)
    }
  }

  return {
    pending,
    receipt,
    busy,
    error,
    submit,
    lookup,
    resolve,
    memoryOnly,
  }
}
