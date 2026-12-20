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
    // 发送前只留单号。切户或刷新后只能查单，不能重建原请求。
    try {
      sessionStorage.setItem(key, reference)
      unsaved.current.delete(key)
      setMemoryOnly(false)
    } catch {
      // 验证期间存储也可能变为不可写，先让操作人留存原单号。
      setMemoryOnly(true)
      if (!memoryOnly) return
      unsaved.current.set(key, reference)
    }
    setBusy('submit')
    try {
      await writeParent(api, 'adjust', order.body, signal)
    } catch (err) {
      if (signal.aborted) return
      if (
        err instanceof ParentWriteError &&
        (err.stage === 'authorize' || err.kind === 'rejected')
      ) {
        if (!pending) forgetReference()
        setError(
          err.message || t('Check the original transaction before retrying.')
        )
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
