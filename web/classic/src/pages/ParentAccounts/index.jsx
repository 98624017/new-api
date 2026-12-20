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
import React from 'react';
import { useTranslation } from 'react-i18next';
import { useSearchParams } from 'react-router-dom';

import { ParentAccounts } from '../../../../shared/parent-accounts';
import SecureVerificationModal from '../../components/common/modals/SecureVerificationModal';
import { UserContext } from '../../context/User';
import { useSecureVerification } from '../../hooks/common/useSecureVerification';
import { API } from '../../helpers';

export default function ParentAdminPage() {
  const { t } = useTranslation();
  const [params, setParams] = useSearchParams();
  const verification = useSecureVerification();
  const [{ user }] = React.useContext(UserContext);
  const id = Number(params.get('id'));
  if (!user?.id) return null;
  return (
    <div className='mt-[60px] px-2'>
      <ParentAccounts
        key={user.id}
        operatorID={user.id}
        api={API}
        t={t}
        classic
        initialID={Number.isSafeInteger(id) && id > 0 ? id : undefined}
        onSelect={(next) => setParams(next ? { id: String(next) } : {})}
        verify={verification.startVerification}
      />
      <SecureVerificationModal
        visible={verification.isModalVisible}
        title={verification.verificationState.title}
        description={verification.verificationState.description}
        verificationMethods={verification.verificationMethods}
        verificationState={verification.verificationState}
        onVerify={verification.executeVerification}
        onCancel={verification.cancelVerification}
        onCodeChange={verification.setVerificationCode}
        onMethodSwitch={verification.switchVerificationMethod}
      />
    </div>
  );
}
