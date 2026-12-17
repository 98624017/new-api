import { Check, Copy } from 'lucide-react'
import { useEffect, useId, useRef, useState, type ReactElement } from 'react'

import type { Text } from './api'

export function OrderNumber(props: {
  value: string
  label?: boolean
  t: Text
}): ReactElement {
  const { t, value } = props
  const id = useId()
  const target = useRef<HTMLSpanElement>(null)
  const button = useRef<HTMLButtonElement>(null)
  const [copied, setCopied] = useState<boolean>()
  useEffect(() => {
    const control = button.current
    const source = target.current
    if (!control || !source) return
    let timer: number | undefined
    let current = 0
    async function copy(): Promise<void> {
      const request = ++current
      window.clearTimeout(timer)
      setCopied(undefined)
      let ok = false
      try {
        await navigator.clipboard.writeText(value)
        ok = true
      } catch {
        ok = false
      }
      if (request !== current) return
      setCopied(ok)
      timer = window.setTimeout(() => setCopied(undefined), 2000)
    }
    const native = 'CommandEvent' in window
    const node = native ? source : control
    const event = native ? 'command' : 'click'
    node.addEventListener(event, copy)
    return () => {
      current++
      window.clearTimeout(timer)
      node.removeEventListener(event, copy)
    }
  }, [value])
  return (
    <span className='pa-order-number'>
      {props.label && `${t('Order ID')} · `}
      <span ref={target} id={id}>
        {value}
      </span>
      <button
        ref={button}
        type='button'
        {...{ command: '--copy', commandfor: id }}
        title={t('Copy order ID')}
        aria-label={t('Copy order ID')}
      >
        {copied ? <Check /> : <Copy />}
      </button>
      <small role='status'>
        {copied !== undefined && (copied ? t('Copied') : t('Copy failed'))}
      </small>
    </span>
  )
}
