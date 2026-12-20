import { accountReady, type Account, type RecordRow, type Text } from './api'

const labels: Record<string, string> = {
  active: 'Active',
  paused: 'Paused',
  lost: 'Reported lost',
  expired: 'Expired',
  exhausted: 'Quota exhausted',
  closed: 'Closed',
  posted: 'Posted to ledger',
  prepared: 'Awaiting confirmation',
  rejected: 'Rejected',
  redeemed: 'Redeemed',
  void: 'Voided',
  pending: 'Pending',
  queued: 'Queued',
  in_flight: 'In-flight tasks',
  held: 'Quota reserved',
  unknown: 'Needs reconciliation',
  settled: 'Settled',
  refunded: 'Refunded',
  sealed: 'Protected balance',
  reversed: 'Reversed',
  succeeded: 'Succeeded',
  failed: 'Failed',
  uncertain: 'Outcome uncertain',
  denied: 'Denied',
  limited: 'Rate limited',
  allowed: 'Allowed',
  accepted: 'Accepted',
  conflict: 'Conflict',
  mismatch: 'Balance mismatch',
  wallet_mismatch: 'Wallet balance differs from the total child key balance',
  invalid_request: 'Invalid request',
  upstream_rate_limited: 'Provider rate limit',
  insufficient_balance: 'Insufficient balance',
  grant_denied: 'Task authorization denied',
  auth_failed: 'Authentication failed',
  upstream_error: 'Provider error',
  safety_blocked: 'Blocked by safety policy',
  transport_unknown: 'Delivery unconfirmed',
  issue_key: 'Issue key',
  issue_code: 'Issue code',
  add: 'Add quota',
  reset: 'Reset key',
  'key-copy': 'Copy key',
  'order-close': 'Close order',
  transfer: 'Transfer out',
  transfer_in: 'Transfer in',
  recover: 'Recover assigned quota',
  close: 'Close key',
  pause: 'Pause key',
  resume: 'Resume key',
  archive: 'Archive key',
  unarchive: 'Unarchive key',
  edit: 'Edit key',
  reclaim: 'Reclaim unused key',
  deposit: 'Payment received',
  credit: 'Credit adjustment',
  debit: 'Debit adjustment',
  charge: 'Task charge',
  refund: 'Refund',
  settle: 'Task settlement',
  manual_settle: 'Manual settlement',
  late_return: 'Refund after closure',
  redeem_in: 'Redemption credit',
  redeem_out: 'Code redeemed',
  claim: 'Claim protected balance',
  claim_transfer: 'Claim transfer',
  reverse: 'Reverse claim',
  extract: 'Reveal credential',
  reconcile: 'Reconcile ledger',
  'ledger.denied': 'Ledger access denied',
  'parent.setup.issue': 'Issue setup code',
  'parent.setup.consume': 'Set funds password',
  'parent.funds.authorize': 'Authorize transaction',
  'parent.sync': 'Sync permissions',
  'parent.binding': 'Channel binding',
  'parent.binding.request': 'Binding request',
  'parent.directory': 'Sync email list',
  'parent.authority': 'Channel permissions',
  'parent.root': 'Administrator action',
  'parent.root.read': 'Administrator query',
  'parent.login': 'Sign in',
  'parent.logout': 'Sign out',
  'parent.create': 'Create parent account',
  'parent.change': 'Edit parent account',
  'parent.entrance': 'Management access',
  'parent.session': 'Verify session',
  'parent.root.factor': 'Verify second factor',
  'parent.root.verify': 'Security verification',
  'holder.issue': 'Verify key holder',
  'holder.prepare': 'Prepare replacement key',
  'holder.confirm': 'Confirm key rotation',
  ok: 'Succeeded',
}

export const statusOptions: Record<string, string[]> = {
  keys: ['active', 'paused', 'exhausted', 'expired', 'closed', 'lost'],
  codes: ['pending', 'redeemed', 'void', 'expired'],
  orders: ['prepared', 'posted', 'closed', 'rejected'],
  entries: [
    'deposit',
    'credit',
    'debit',
    'issue_key',
    'issue_code',
    'add',
    'void',
    'expired',
    'reclaim',
    'pause',
    'resume',
    'reset',
    'archive',
    'unarchive',
    'edit',
    'redeem_out',
    'redeem_in',
  ],
  tasks: [
    'in_flight',
    'queued',
    'pending',
    'settled',
    'refunded',
    'failed',
    'unknown',
  ],
}

export function statusTone(status: string): 'ok' | 'stop' | 'warn' | 'muted' {
  if (
    ['active', 'posted', 'settled', 'ok', 'allowed', 'succeeded'].includes(
      status
    )
  ) {
    return 'ok'
  }
  if (
    [
      'lost',
      'rejected',
      'failed',
      'denied',
      'conflict',
      'mismatch',
      'wallet_mismatch',
    ].includes(status)
  ) {
    return 'stop'
  }
  if (
    [
      'prepared',
      'pending',
      'queued',
      'held',
      'unknown',
      'uncertain',
      'limited',
    ].includes(status)
  ) {
    return 'warn'
  }
  return 'muted'
}

export function actorLabel(row: RecordRow, t: Text): string {
  if (row.actor_type === 'parent') return t('Agent')
  if (row.actor_type === 'root') return t('Super administrator')
  return '—'
}

export function recordLabel(value: string, t: Text, list?: string): string {
  if (value === 'pending' && list === 'codes') return t('Awaiting redemption')
  if (value === 'pending' && list === 'tasks') return t('Task in progress')
  return Object.hasOwn(labels, value) ? t(labels[value]) : value
}

export function syncLabel(
  account: Account,
  t: Text,
  scope: 'account' | 'channel' = 'account'
): string {
  const channelSynced = account.brand_version === account.version
  if (account.frozen && !channelSynced) {
    return t('Management frozen. Channel access revocation pending.')
  }
  if (
    account.frozen &&
    scope === 'account' &&
    account.email_version !== account.version
  ) {
    return t('Management frozen. Email access revocation pending.')
  }
  const ready = scope === 'channel' ? channelSynced : accountReady(account)
  return ready ? t('Synced') : t('Pending')
}
