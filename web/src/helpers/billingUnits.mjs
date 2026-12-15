const YYC_PER_USD = 1_000_000;

export const getYYCPerUSD = (storage = globalThis.localStorage) => {
  const rate = Number(storage?.getItem('yyc_per_usd'));
  return Number.isSafeInteger(rate) && rate > 0 ? rate : YYC_PER_USD;
};

export const isFixedBillingCurrency = (code) =>
  ['USD', 'YYC'].includes(String(code ?? '').trim().toUpperCase());

export const parseReserveTokens = (input) => {
  const text = String(input ?? '').trim();
  if (!/^\d+$/.test(text)) return null;
  const count = Number(text);
  return Number.isSafeInteger(count) ? count : null;
};
