import React from 'react';
import { AppIcon, AppTooltip } from '../router-ui';

export default function InfoHint({ label, children }) {
  return (
    <AppTooltip title={children} trigger={['hover', 'focus', 'click']}>
      <button
        type='button'
        className='router-info-hint'
        aria-label={label}
      >
        <AppIcon name='info circle' />
      </button>
    </AppTooltip>
  );
}
