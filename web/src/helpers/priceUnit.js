import i18n from '../i18n';

export const formatPriceUnit = (unit) => {
  const value = String(unit || '').trim();
  return i18n.t(`pricing_unit.${value}`, { defaultValue: value || '-' });
};

export const getPriceUnitOptions = () =>
  [
    'per_1m_tokens',
    'per_1k_chars',
    'per_image',
    'per_video',
    'per_minute',
    'per_second',
    'per_request',
    'per_task',
  ].map((value) => ({ key: value, value, text: formatPriceUnit(value) }));
