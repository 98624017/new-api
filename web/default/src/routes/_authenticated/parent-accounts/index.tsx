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
import { createFileRoute, redirect } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import z from 'zod'

import { SectionPageLayout } from '@/components/layout'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { ParentAccounts } from '../../../../../shared/parent-accounts'

export const Route = createFileRoute('/_authenticated/parent-accounts/')({
  beforeLoad: () => {
    if (useAuthStore.getState().auth.user?.role !== ROLE.SUPER_ADMIN) {
      throw redirect({ to: '/403' })
    }
  },
  validateSearch: z.object({
    id: z.coerce.number().int().positive().optional().catch(undefined),
  }),
  component: ParentAdminPage,
})

function ParentAdminPage() {
  const { t } = useTranslation()
  const { id } = Route.useSearch()
  const navigate = Route.useNavigate()
  const verification = useSecureVerification<void>()
  return (
    <>
      <SectionPageLayout>
        <SectionPageLayout.Title>
          {t('Parent accounts')}
        </SectionPageLayout.Title>
        <SectionPageLayout.Content>
          <ParentAccounts
            api={api}
            t={t}
            initialID={id}
            onSelect={(parentID) => void navigate({ search: { id: parentID } })}
            verify={verification.startVerification}
          />
        </SectionPageLayout.Content>
      </SectionPageLayout>
      <SecureVerificationDialog
        open={verification.open}
        onOpenChange={verification.setOpen}
        methods={verification.methods}
        state={verification.state}
        onVerify={async (method, code) => {
          await verification.executeVerification(method, code)
        }}
        onCancel={verification.cancel}
        onCodeChange={verification.setCode}
        onMethodChange={verification.switchMethod}
      />
    </>
  )
}
