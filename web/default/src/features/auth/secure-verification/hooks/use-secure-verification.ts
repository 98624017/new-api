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
import { isAxiosError } from 'axios'
import i18next from 'i18next'
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { toast } from 'sonner'

import {
  extractVerificationInfo,
  isVerificationRequiredError,
} from '@/lib/secure-verification'

import { checkVerificationMethods, runVerifiedAction } from '../api'
import type {
  SecureVerificationState,
  StartVerificationOptions,
  UseSecureVerificationOptions,
  VerificationAction,
  VerificationMethod,
  VerificationMethods,
} from '../types'

const defaultMethods: VerificationMethods = {
  has2FA: false,
  hasPasskey: false,
  passkeySupported: false,
}

const initialState: SecureVerificationState = {
  method: null,
  loading: false,
  code: '',
  title: undefined,
  description: undefined,
}

export function useSecureVerification<T = unknown>(
  options: UseSecureVerificationOptions<T> = {}
) {
  const { onSuccess, onError, successMessage, autoReset = true } = options

  const [methods, setMethods] = useState<VerificationMethods>(defaultMethods)
  const [state, setState] = useState(initialState)
  const [open, setOpen] = useState(false)
  const pending = useRef<{
    action: VerificationAction<T>
    controller: AbortController
    executing: boolean
  } | null>(null)

  useLayoutEffect(() => () => pending.current?.controller.abort(), [])

  const fetchVerificationMethods = useCallback(async () => {
    const result = await checkVerificationMethods()
    setMethods(result)
    return result
  }, [])

  useEffect(() => {
    fetchVerificationMethods()
  }, [fetchVerificationMethods])

  const reset = useCallback(() => {
    pending.current?.controller.abort()
    pending.current = null
    setState(initialState)
    setOpen(false)
  }, [])

  const startVerification = useCallback(
    async (
      action: VerificationAction<T>,
      config: StartVerificationOptions = {}
    ) => {
      const { preferredMethod, title, description } = config
      reset()
      const controller = new AbortController()
      pending.current = { action, controller, executing: false }
      const availableMethods = await fetchVerificationMethods()
      if (controller.signal.aborted) return false

      if (!availableMethods.has2FA && !availableMethods.hasPasskey) {
        reset()
        toast.error(
          i18next.t(
            'Please enable Two-factor Authentication or Passkey before proceeding'
          )
        )
        onError?.(
          new Error(
            'No verification methods available. Enable 2FA or Passkey to continue.'
          )
        )
        return false
      }

      let defaultMethod: VerificationMethod | null = preferredMethod ?? null
      if (!defaultMethod) {
        if (availableMethods.hasPasskey && availableMethods.passkeySupported) {
          defaultMethod = 'passkey'
        } else if (availableMethods.has2FA) {
          defaultMethod = '2fa'
        }
      }

      setState({
        ...initialState,
        method: defaultMethod,
        title,
        description,
      })
      setOpen(true)
      return true
    },
    [fetchVerificationMethods, onError, reset]
  )

  const executeVerification = useCallback(
    async (method?: VerificationMethod, code?: string) => {
      const request = pending.current
      if (!request) {
        toast.error(i18next.t('Verification is not configured properly'))
        return
      }
      if (request.executing) return

      const actualMethod = method ?? state.method
      if (!actualMethod) {
        toast.error(i18next.t('Select a verification method first'))
        return
      }

      request.executing = true
      const { signal } = request.controller
      setState((prev) => ({ ...prev, loading: true }))

      try {
        const result = await runVerifiedAction(
          request.action,
          actualMethod,
          code ?? state.code,
          signal
        )
        if (signal.aborted) return

        if (successMessage) {
          toast.success(successMessage)
        }

        onSuccess?.(result, actualMethod)

        if (autoReset) {
          reset()
        }

        return result
      } catch (error) {
        if (signal.aborted) return
        const message =
          (isAxiosError(error) && error.response?.data?.message) ||
          (error instanceof Error
            ? error.message
            : i18next.t('Verification failed'))
        toast.error(message)
        onError?.(error)
        throw error
      } finally {
        if (!signal.aborted) {
          request.executing = false
          setState((prev) => ({ ...prev, loading: false }))
        }
      }
    },
    [state, successMessage, onSuccess, onError, autoReset, reset]
  )

  const setCode = useCallback((code: string) => {
    setState((prev) => ({ ...prev, code }))
  }, [])

  const switchMethod = useCallback((method: VerificationMethod) => {
    if (pending.current?.executing) return
    setState((prev) => ({ ...prev, method, code: '' }))
  }, [])

  const cancel = useCallback(() => {
    reset()
  }, [reset])

  const withVerification = useCallback(
    async (
      apiCall: () => Promise<T>,
      config: StartVerificationOptions = {}
    ) => {
      try {
        return await apiCall()
      } catch (error) {
        if (isVerificationRequiredError(error)) {
          const info = extractVerificationInfo(error)
          toast.info(info.message)
          await startVerification(apiCall, config)
          return null
        }
        throw error
      }
    },
    [startVerification]
  )

  const canUseMethod = useCallback(
    (method: VerificationMethod) => {
      if (method === '2fa') return methods.has2FA
      if (method === 'passkey') {
        return methods.hasPasskey && methods.passkeySupported
      }
      return false
    },
    [methods]
  )

  const recommendedMethod = useMemo<VerificationMethod | null>(() => {
    if (methods.hasPasskey && methods.passkeySupported) return 'passkey'
    if (methods.has2FA) return '2fa'
    return null
  }, [methods])

  return {
    open,
    setOpen,
    methods,
    state,
    startVerification,
    executeVerification,
    cancel,
    reset,
    setCode,
    switchMethod,
    withVerification,
    fetchVerificationMethods,
    canUseMethod,
    recommendedMethod,
    hasAnyMethod: methods.has2FA || methods.hasPasskey,
    isLoading: state.loading,
    currentMethod: state.method,
    code: state.code,
  }
}
