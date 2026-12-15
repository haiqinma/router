import React from 'react';
import { useTranslation } from 'react-i18next';
import { AppTag } from '../router-ui';

export const isBalanceGroupPaused = (lot) =>
  ['disabled', 'missing', 'unverified'].includes(lot?.group_status);

export default function BalanceGroup({ lot, showID = false }) {
  const { t } = useTranslation();
  if (!lot) return null;
  const status = lot.group_status;
  if (status === 'shared') return t('topup.balance_lots.group.shared');
  return (
    <span className='router-balance-group'>
      {lot.group_name || (!isBalanceGroupPaused(lot) && lot.group_id)}
      {isBalanceGroupPaused(lot) && (
        <AppTag color='orange'>{t(`topup.balance_lots.group.${status}`)}</AppTag>
      )}
      {showID && lot.group_id && <small className='router-text-muted'>{lot.group_id}</small>}
    </span>
  );
}
