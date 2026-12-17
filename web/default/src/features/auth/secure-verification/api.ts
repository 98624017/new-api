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
import { t } from 'i18next'

import { api, get2FAStatus } from '@/lib/api'
import {
  buildAssertionResult,
  prepareCredentialRequestOptions,
  isPasskeySupported as detectPasskeySupport,
} from '@/lib/passkey'

import {
  beginPasskeyVerification,
  finishPasskeyVerification,
  getPasskeyStatus,
} from '../passkey/api'
import type { ApiResponse } from '../passkey/types'
import type {
  VerificationAction,
  VerificationMethod,
  VerificationMethods,
} from './types'

/**
 * Fetch available verification methods for the current user.
 */
export async function checkVerificationMethods(): Promise<VerificationMethods> {
  try {
    const [twoFAResponse, passkeyResponse, passkeySupported] =
      await Promise.all([
        get2FAStatus(),
        getPasskeyStatus(),
        detectPasskeySupport(),
      ])

    const has2FA =
      Boolean(twoFAResponse?.success) && Boolean(twoFAResponse?.data?.enabled)
    const hasPasskey =
      Boolean(passkeyResponse?.success) &&
      Boolean(passkeyResponse?.data?.enabled)

    return {
      has2FA,
      hasPasskey,
      passkeySupported,
    }
  } catch (error) {
    // eslint-disable-next-line no-console
    console.error('[Secure Verification] Failed to check methods', error)
    return {
      has2FA: false,
      hasPasskey: false,
      passkeySupported: false,
    }
  }
}

/**
 * Execute a verification flow based on the method type.
 */
export async function runVerifiedAction<T>(
  action: VerificationAction<T>,
  method: VerificationMethod,
  code: string | undefined,
  signal: AbortSignal
): Promise<T> {
  const channelId = typeof action === 'function' ? undefined : action.channelId
  const proof =
    method === '2fa'
      ? await verifyTwoFA(code, channelId, signal)
      : await verifyPasskey(channelId, signal)
  signal.throwIfAborted()
  if (typeof action === 'function') return action()
  if (typeof proof !== 'string' || !proof.trim()) {
    throw new Error(t('Verification failed'))
  }
  return action.run(action.channelId, proof, signal)
}

/**
 * Perform 2FA verification flow.
 */
async function verifyTwoFA(
  code: string | undefined,
  channelId: number | undefined,
  signal: AbortSignal
): Promise<unknown> {
  const trimmed = code?.trim()
  if (!trimmed) {
    throw new Error('Please enter the verification code or backup code')
  }

  const res = await api.post<ApiResponse<{ proof?: unknown }>>(
    '/api/verify',
    { method: '2fa', code: trimmed, channel_id: channelId },
    { signal, skipBusinessError: true, skipErrorHandler: true }
  )

  if (!res.data?.success) {
    throw new Error(res.data?.message || 'Verification failed')
  }
  return res.data.data?.proof
}

/**
 * Perform Passkey verification flow.
 */
async function verifyPasskey(
  channelId: number | undefined,
  signal: AbortSignal
): Promise<unknown> {
  if (typeof navigator === 'undefined' || !navigator.credentials) {
    throw new Error('Passkey verification is not supported in this environment')
  }

  try {
    const beginResponse = await beginPasskeyVerification(channelId, signal)
    if (!beginResponse.success) {
      throw new Error(beginResponse.message || 'Failed to start verification')
    }

    const publicKey = prepareCredentialRequestOptions(
      beginResponse.data?.options ?? beginResponse.data
    )

    const credential = (await navigator.credentials.get({
      publicKey,
      signal,
    })) as PublicKeyCredential | null

    if (!credential) {
      throw new Error('Passkey verification was cancelled')
    }

    const assertion = buildAssertionResult(credential)
    if (!assertion) {
      throw new Error('Unable to build Passkey assertion')
    }

    const finishResponse = await finishPasskeyVerification(
      assertion,
      channelId,
      signal
    )
    if (!finishResponse.success) {
      throw new Error(finishResponse.message || 'Passkey verification failed')
    }
    if (channelId !== undefined) return finishResponse.data?.proof

    const verifyResponse = await api.post(
      '/api/verify',
      { method: 'passkey' },
      { signal, skipErrorHandler: true, skipBusinessError: true }
    )

    if (!verifyResponse.data?.success) {
      throw new Error(
        verifyResponse.data?.message || 'Failed to complete verification'
      )
    }
  } catch (error: unknown) {
    if (error instanceof DOMException && error.name === 'NotAllowedError') {
      throw new Error('Passkey verification was cancelled or timed out', {
        cause: error,
      })
    }
    if (error instanceof DOMException && error.name === 'InvalidStateError') {
      throw new Error(
        'Passkey verification is not available in the current state',
        { cause: error }
      )
    }
    throw error
  }
}
