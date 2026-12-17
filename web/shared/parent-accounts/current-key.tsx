import { Check, Copy, KeyRound, X } from 'lucide-react'
import { useEffect, useRef, useState, type ReactElement } from 'react'

import type { Account, ParentAPI } from './api'
import { readCurrentKey, type KeyTarget } from './key-orders'

export function CurrentKey(
  props: ParentAPI & {
    target: KeyTarget
    account: Account
    deliveryUntil?: number
  }
): ReactElement | null {
  const { account, api, target, t, deliveryUntil } = props
  const [expired, setExpired] = useState(false)
  const [secret, setSecret] = useState('')
  const [busy, setBusy] = useState(false)
  const [copied, setCopied] = useState(false)
  const [error, setError] = useState('')
  const request = useRef<AbortController | null>(null)
  const input = useRef<HTMLInputElement>(null)

  function clear(): void {
    request.current?.abort()
    request.current = null
    setSecret('')
    setCopied(false)
    setBusy(false)
    setError('')
  }

  useEffect(() => {
    const hide = () => {
      if (document.hidden) clear()
    }
    document.addEventListener('visibilitychange', hide)
    window.addEventListener('pagehide', clear)
    return () => {
      request.current?.abort()
      document.removeEventListener('visibilitychange', hide)
      window.removeEventListener('pagehide', clear)
    }
  }, [])
  useEffect(() => {
    if (!secret) return
    const timeout = window.setTimeout(clear, 60_000)
    return () => window.clearTimeout(timeout)
  }, [secret])
  useEffect(() => {
    if (!deliveryUntil) return
    const timeout = window.setTimeout(
      () => {
        clear()
        setExpired(true)
      },
      Math.max(0, deliveryUntil * 1000 - Date.now())
    )
    return () => window.clearTimeout(timeout)
  }, [deliveryUntil])

  function unavailable(): boolean {
    return (
      document.hidden ||
      (deliveryUntil !== undefined && deliveryUntil * 1000 <= Date.now())
    )
  }

  if (
    expired ||
    (deliveryUntil !== undefined && deliveryUntil * 1000 <= Date.now())
  ) {
    return null
  }

  function reveal(): void {
    clear()
    const controller = new AbortController()
    request.current = controller
    const { signal } = controller
    const failed = () => {
      if (!signal.aborted) {
        setError(t('Could not retrieve this key. Refresh and verify again.'))
      }
    }
    void props
      .verify(
        async () => {
          if (signal.aborted || unavailable()) return
          setBusy(true)
          try {
            const key = await readCurrentKey(api, account, target, signal)
            if (!signal.aborted && !unavailable()) setSecret(key)
          } catch {
            failed()
          } finally {
            if (!signal.aborted) setBusy(false)
          }
        },
        {
          title: t('Security verification'),
          description: [
            t('Copy key'),
            account.name,
            `#${account.id}`,
            `${t('Token ID')} ${target.id}`,
            target.mask,
          ].join(' · '),
        }
      )
      .catch(failed)
  }

  async function copy(): Promise<void> {
    const signal = request.current?.signal
    if (!secret || !signal || signal.aborted || unavailable()) return
    setCopied(false)
    setError('')
    try {
      await navigator.clipboard.writeText(secret)
      if (!signal.aborted) setCopied(true)
    } catch {
      if (signal.aborted) return
      input.current?.select()
      setError(t('Copy failed. Select the key and copy it manually.'))
    }
  }

  return (
    <>
      {secret ? (
        <section className='pa-reveal pa-span'>
          <input
            aria-label={t('Key')}
            ref={input}
            type='text'
            readOnly
            value={secret}
            autoComplete='off'
            spellCheck={false}
            onFocus={(e) => e.target.select()}
          />
          <button type='button' onClick={() => void copy()}>
            {copied ? <Check /> : <Copy />}
            {copied ? t('Copied') : t('Copy')}
          </button>
          <button
            type='button'
            title={t('Hide')}
            aria-label={t('Hide')}
            onClick={clear}
          >
            <X />
          </button>
        </section>
      ) : (
        <button type='button' disabled={busy} onClick={reveal}>
          <KeyRound />
          {busy ? t('Loading...') : t('Copy key')}
        </button>
      )}
      {error && <p role='alert'>{error}</p>}
    </>
  )
}
