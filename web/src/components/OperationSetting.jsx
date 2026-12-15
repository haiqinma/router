import React, { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  API,
  showError,
  timestamp2string,
} from '../helpers';
import { parseReserveTokens } from '../helpers/billingUnits.mjs';
import {
  AppAlert,
  AppButton,
  AppDivider,
  AppField,
  AppFilterHeader,
  AppFormActions,
  AppFormRow,
  AppInput,
  AppInputNumber,
  AppSelect,
  AppSpin,
  AppSwitch,
} from '../router-ui';

const normalizeOptionValue = (value, fallback = '') => {
  if (value === null || value === undefined) {
    return fallback;
  }
  return `${value}`;
};

const formatPlanNumber = (value) => {
  const numeric = Number(value || 0);
  if (!Number.isFinite(numeric)) {
    return '0';
  }
  if (Math.abs(numeric - Math.round(numeric)) < 0.000001) {
    return `${Math.round(numeric)}`;
  }
  return numeric.toFixed(6).replace(/\.?0+$/, '');
};

const OPERATION_KEYS = {
  newUserRewardPlan: 'NewUserRewardTopupPlanID',
  inviterRewardPlan: 'InviterRewardTopupPlanID',
  balanceReminderThreshold: 'QuotaRemindThreshold',
  reserveTokens: 'PreConsumedQuota',
};

const PRICING_POLICY_KEYS = {
  targetMargin: 'BillingTargetMargin',
  riskBuffer: 'BillingRiskBuffer',
  costRateFloorEnabled: 'BillingServiceCostRateFloorEnabled',
  costRateFloorTTLSeconds: 'BillingServiceCostRateFloorTTLSeconds',
};

const OperationSetting = ({ section = '', showSectionTitle = true }) => {
  const { t } = useTranslation();
  const now = new Date();
  const [inputs, setInputs] = useState({
    [OPERATION_KEYS.newUserRewardPlan]: '',
    [OPERATION_KEYS.inviterRewardPlan]: '',
    [OPERATION_KEYS.balanceReminderThreshold]: 0,
    [OPERATION_KEYS.reserveTokens]: 0,
    ChannelDisableThreshold: 0,
    LogConsumeEnabled: '',
    RetryTimes: 0,
    ChannelBillingAutoRefreshEnabled: 'true',
    ChannelBillingAutoRefreshIntervalSeconds: 1800,
    ChannelBillingAutoRefreshLastRunAt: 0,
    [PRICING_POLICY_KEYS.targetMargin]: 0,
    [PRICING_POLICY_KEYS.riskBuffer]: 0,
    [PRICING_POLICY_KEYS.costRateFloorEnabled]: 'false',
    [PRICING_POLICY_KEYS.costRateFloorTTLSeconds]: 900,
  });
  const [originInputs, setOriginInputs] = useState({});
  const [topupPlanOptions, setTopupPlanOptions] = useState([]);
  const [topupPlanById, setTopupPlanById] = useState({});
  const [loading, setLoading] = useState(false);
  const normalizedSection = (section || '').trim().toLowerCase();
  const showAllSections =
    normalizedSection === '' || normalizedSection === 'all';
  const showConfigSection = normalizedSection === 'config';
  const showBillingGroup = normalizedSection === 'billing';
  const showRuntimeGroup = normalizedSection === 'runtime';
  const showPaymentSection =
    normalizedSection === 'payment' || normalizedSection === 'general';
  const showAutomationSection =
    normalizedSection === 'automation' || normalizedSection === 'general';
  const showPricingSection =
    normalizedSection === 'pricing' || normalizedSection === 'general';
  const showBalanceSection =
    showAllSections ||
    showBillingGroup ||
    showConfigSection ||
    normalizedSection === 'quota' ||
    normalizedSection === 'balance';
  const sectionVisible = {
    balance: showBalanceSection,
    monitor: showAllSections || showRuntimeGroup || normalizedSection === 'monitor',
    retry: showAllSections || showRuntimeGroup || normalizedSection === 'retry',
    log: showAllSections || showRuntimeGroup || normalizedSection === 'log',
    payment:
      showAllSections || showBillingGroup || showConfigSection || showPaymentSection,
    automation:
      showAllSections ||
      showBillingGroup ||
      showConfigSection ||
      showAutomationSection,
    pricing:
      showAllSections || showBillingGroup || showConfigSection || showPricingSection,
  };
  const sectionOrder = [
    'balance',
    'monitor',
    'retry',
    'log',
    'payment',
    'automation',
    'pricing',
  ];
  const shouldRenderDividerAfter = (key) => {
    if (!showAllSections) {
      return false;
    }
    const index = sectionOrder.indexOf(key);
    if (index < 0) {
      return false;
    }
    return sectionOrder
      .slice(index + 1)
      .some((nextKey) => Boolean(sectionVisible[nextKey]));
  };

  const getOptions = async () => {
    const res = await API.get('/api/v1/admin/option/');
    const { success, message, data } = res.data;
    if (success) {
      let newInputs = {};
      data.forEach((item) => {
        if (item.value === '{}') {
          item.value = '';
        }
        newInputs[item.key] = item.value;
      });
      setInputs(newInputs);
      setOriginInputs(newInputs);
    } else {
      showError(message);
    }
  };

  useEffect(() => {
    getOptions().then();
    loadTopupPlans().then();
  }, []);

  const loadTopupPlans = async () => {
    try {
      const items = [];
      let page = 1;
      while (page <= 50) {
        const res = await API.get('/api/v1/admin/entitlement/products', {
          params: {
            kind: 'balance',
            page,
            page_size: 100,
          },
        });
        const { success, message, data } = res.data || {};
        if (!success) {
          showError(message);
          return;
        }
        const pageItems = Array.isArray(data?.items) ? data.items : [];
        items.push(...pageItems);
        const total = Number(data?.total || pageItems.length || 0);
        if (pageItems.length === 0 || items.length >= total || pageItems.length < 100) {
          break;
        }
        page += 1;
      }
      const rows = items
        .filter((item) => Boolean(item?.enabled))
        .map((item) => ({
          id: (item?.id || '').toString().trim(),
          name: (item?.name || '').toString().trim(),
          amount: Number(item?.amount ?? item?.sale_price ?? 0),
          amount_currency: (item?.amount_currency || item?.sale_currency || '').toString().trim().toUpperCase(),
          quota_amount: Number(item?.quota_amount || 0),
          quota_currency: (item?.quota_currency || '').toString().trim().toUpperCase(),
        }))
        .filter((item) => item.id);
      const indexed = rows.reduce((result, item) => {
        result[item.id] = item;
        return result;
      }, {});
      setTopupPlanById(indexed);
      setTopupPlanOptions(
        rows.map((item) => ({
          key: item.id,
          value: item.id,
          text: `${formatPlanNumber(item.amount)} ${item.amount_currency} / ${formatPlanNumber(item.quota_amount)} ${item.quota_currency}`,
        }))
      );
    } catch (error) {
      showError(error?.message || error);
    }
  };

  const updateOption = async (key, value) => {
    setLoading(true);
    let nextValue = value;
    let syncInputState = false;
    if (key.endsWith('Enabled')) {
      nextValue = inputs[key] === 'true' ? 'false' : 'true';
      syncInputState = true;
    }
    const res = await API.put('/api/v1/admin/option/', {
      key,
      value: normalizeOptionValue(nextValue),
    });
    const { success, message } = res.data;
    if (success) {
      setOriginInputs((prev) => ({ ...prev, [key]: normalizeOptionValue(nextValue) }));
      if (syncInputState) {
        setInputs((prev) => ({ ...prev, [key]: nextValue }));
      }
    } else {
      showError(message);
    }
    setLoading(false);
  };

  const handleInputChange = async (e, { name, value }) => {
    const normalizedValue = value ?? '';
    if (name.endsWith('Enabled')) {
      await updateOption(name, normalizedValue);
    } else {
      setInputs((inputs) => ({ ...inputs, [name]: normalizedValue }));
    }
  };

  const saveSectionConfig = async (sectionKey) => {
    switch (sectionKey) {
      case 'monitor':
        if (
          originInputs['ChannelDisableThreshold'] !==
          inputs.ChannelDisableThreshold
        ) {
          await updateOption(
            'ChannelDisableThreshold',
            inputs.ChannelDisableThreshold
          );
        }
        if (
          originInputs[OPERATION_KEYS.balanceReminderThreshold] !==
          inputs[OPERATION_KEYS.balanceReminderThreshold]
        ) {
          await updateOption(
            OPERATION_KEYS.balanceReminderThreshold,
            inputs[OPERATION_KEYS.balanceReminderThreshold]
          );
        }
        break;
      case 'balance':
        {
          const newUserRewardPlanID = normalizeOptionValue(
            inputs[OPERATION_KEYS.newUserRewardPlan],
            '',
          ).trim();
          const inviterRewardPlanID = normalizeOptionValue(
            inputs[OPERATION_KEYS.inviterRewardPlan],
            '',
          ).trim();
          if (newUserRewardPlanID && !topupPlanById[newUserRewardPlanID]) {
            showError(t('setting.operation.quota.messages.plan_invalid'));
            break;
          }
          if (inviterRewardPlanID && !topupPlanById[inviterRewardPlanID]) {
            showError(t('setting.operation.quota.messages.plan_invalid'));
            break;
          }
          const reserveTokens = parseReserveTokens(
            inputs[OPERATION_KEYS.reserveTokens],
          );
          if (reserveTokens === null) {
            showError(t('setting.operation.quota.messages.tokens_invalid'));
            break;
          }
          if (
            normalizeOptionValue(originInputs[OPERATION_KEYS.reserveTokens]) !==
            String(reserveTokens)
          ) {
            await updateOption(OPERATION_KEYS.reserveTokens, String(reserveTokens));
          }
          if (
            normalizeOptionValue(originInputs[OPERATION_KEYS.newUserRewardPlan], '') !==
            newUserRewardPlanID
          ) {
            await updateOption(
              OPERATION_KEYS.newUserRewardPlan,
              newUserRewardPlanID
            );
          }
          if (
            normalizeOptionValue(originInputs[OPERATION_KEYS.inviterRewardPlan], '') !==
            inviterRewardPlanID
          ) {
            await updateOption(
              OPERATION_KEYS.inviterRewardPlan,
              inviterRewardPlanID
            );
          }
        }
        break;
      case 'retry':
        {
          const retryLimit = Number(inputs.RetryTimes || 0) > 0 ? 1 : 0;
          if (
            normalizeOptionValue(originInputs.RetryTimes, '0') !==
            `${retryLimit}`
          ) {
            await updateOption('RetryTimes', `${retryLimit}`);
          }
        }
        break;
      case 'payment':
        {
          const chatLink = normalizeOptionValue(inputs.ChatLink, '').trim();
          if (
            normalizeOptionValue(originInputs.ChatLink, '').trim() !==
            chatLink
          ) {
            await updateOption('ChatLink', chatLink);
          }
        }
        break;
      case 'automation':
        {
          const billingRefreshInterval = Math.trunc(
            Number(inputs.ChannelBillingAutoRefreshIntervalSeconds || 0)
          );
          if (
            !Number.isFinite(billingRefreshInterval) ||
            billingRefreshInterval < 60
          ) {
            showError(
              t('setting.operation.automation.channel_billing_auto_refresh.interval_invalid')
            );
            break;
          }
          if (
            normalizeOptionValue(
              originInputs.ChannelBillingAutoRefreshIntervalSeconds,
              '1800'
            ) !== `${billingRefreshInterval}`
          ) {
            await updateOption(
              'ChannelBillingAutoRefreshIntervalSeconds',
              `${billingRefreshInterval}`
            );
          }
        }
        break;
      case 'pricing':
        {
          const targetMargin = Number(inputs[PRICING_POLICY_KEYS.targetMargin] ?? 0);
          const riskBuffer = Number(inputs[PRICING_POLICY_KEYS.riskBuffer] ?? 0);
          if (!Number.isFinite(targetMargin) || targetMargin < 0 || targetMargin >= 0.95) {
            showError(t('setting.operation.pricing.target_margin_invalid'));
            break;
          }
          if (!Number.isFinite(riskBuffer) || riskBuffer < 0) {
            showError(t('setting.operation.pricing.risk_buffer_invalid'));
            break;
          }
          const ttlSeconds = Number(
            inputs[PRICING_POLICY_KEYS.costRateFloorTTLSeconds] ?? 900
          );
          if (!Number.isFinite(ttlSeconds) || ttlSeconds < 0) {
            showError(t('setting.operation.pricing.cost_rate_floor_ttl_invalid'));
            break;
          }
          const pricingOptions = [
            [PRICING_POLICY_KEYS.targetMargin, targetMargin],
            [PRICING_POLICY_KEYS.riskBuffer, riskBuffer],
            [
              PRICING_POLICY_KEYS.costRateFloorEnabled,
              inputs[PRICING_POLICY_KEYS.costRateFloorEnabled] === 'true'
                ? 'true'
                : 'false',
            ],
            [PRICING_POLICY_KEYS.costRateFloorTTLSeconds, Math.trunc(ttlSeconds)],
          ];
          for (const [key, nextValue] of pricingOptions) {
            const normalizedNextValue = `${nextValue}`;
            if (normalizeOptionValue(originInputs[key], '') !== normalizedNextValue) {
              await updateOption(key, normalizedNextValue);
            }
          }
        }
        break;
      default:
        break;
    }
  };

  const renderTopupPlanField = (
    labelKey,
    optionKey,
    placeholderKey,
    descriptionKey,
  ) => (
    <AppField label={t(labelKey)} hint={t(descriptionKey)}>
      <AppSelect
        className='router-section-input'
        clearable
        search
        options={topupPlanOptions}
        name={optionKey}
        value={inputs[optionKey] || ''}
        onChange={handleInputChange}
        placeholder={t(placeholderKey)}
      />
    </AppField>
  );

  return (
    <AppSpin spinning={loading}>
      <div className='router-settings-system-block'>
          {sectionVisible.balance ? (
            <>
              {showSectionTitle ? (
                <AppFilterHeader
                  title={t('setting.operation.quota.title')}
                  titleClassName='router-ui-section-title'
                  className='router-toolbar-compact'
                />
              ) : null}
              <div className='router-settings-section-body'>
                <AppFormRow>
                  <AppField
                    label={t('setting.operation.quota.pre_consume')}
                    hint={t('setting.operation.quota.pre_consume_description')}
                  >
                    <AppInput
                      className='router-section-input'
                      name={OPERATION_KEYS.reserveTokens}
                      inputMode='numeric'
                      value={inputs[OPERATION_KEYS.reserveTokens] ?? ''}
                      placeholder={t('setting.operation.quota.pre_consume_placeholder')}
                      onChange={handleInputChange}
                      fluid
                    />
                  </AppField>
                  {renderTopupPlanField(
                    'setting.operation.quota.new_user_reward',
                    OPERATION_KEYS.newUserRewardPlan,
                    'setting.operation.quota.reward_plan_placeholder',
                    'setting.operation.quota.new_user_reward_description'
                  )}
                  {renderTopupPlanField(
                    'setting.operation.quota.inviter_reward',
                    OPERATION_KEYS.inviterRewardPlan,
                    'setting.operation.quota.reward_plan_placeholder',
                    'setting.operation.quota.inviter_reward_description'
                  )}
                </AppFormRow>
                <AppFormActions align='start'>
                  <AppButton
                    className='router-section-button'
                    onClick={() => {
                      saveSectionConfig('balance').then();
                    }}
                  >
                    {t('setting.operation.quota.buttons.save')}
                  </AppButton>
                </AppFormActions>
              </div>
              {shouldRenderDividerAfter('balance') ? <AppDivider /> : null}
            </>
          ) : null}

          {sectionVisible.monitor ? (
            <>
              {showSectionTitle ? (
                <AppFilterHeader
                  title={t('setting.operation.monitor.title')}
                  titleClassName='router-ui-section-title'
                  className='router-toolbar-compact'
                />
              ) : null}
              <div className='router-settings-section-body'>
                <AppFormRow>
                  <AppField label={t('setting.operation.monitor.max_response_time')}>
                    <AppInputNumber
                      className='router-section-input'
                      name='ChannelDisableThreshold'
                      onChange={handleInputChange}
                      value={inputs.ChannelDisableThreshold}
                      min={0}
                      precision={0}
                      fluid
                      placeholder={t(
                        'setting.operation.monitor.max_response_time_placeholder'
                      )}
                    />
                  </AppField>
                  <AppField label={t('setting.operation.monitor.quota_reminder')}>
                    <AppInputNumber
                      className='router-section-input'
                      name={OPERATION_KEYS.balanceReminderThreshold}
                      onChange={handleInputChange}
                      value={inputs[OPERATION_KEYS.balanceReminderThreshold]}
                      min={0}
                      precision={0}
                      fluid
                      placeholder={t(
                        'setting.operation.monitor.quota_reminder_placeholder'
                      )}
                    />
                  </AppField>
                </AppFormRow>
                <AppFormActions align='start'>
                  <AppButton
                    className='router-section-button'
                    onClick={() => {
                      saveSectionConfig('monitor').then();
                    }}
                  >
                    {t('setting.operation.monitor.buttons.save')}
                  </AppButton>
                </AppFormActions>
              </div>
              {shouldRenderDividerAfter('monitor') ? <AppDivider /> : null}
            </>
          ) : null}

          {sectionVisible.retry ? (
            <>
              {showSectionTitle ? (
                <AppFilterHeader
                  title={t('setting.operation.retry.title')}
                  titleClassName='router-ui-section-title'
                  className='router-toolbar-compact'
                />
              ) : null}
              <div className='router-settings-section-body'>
                <AppFormRow>
                  <AppField label={t('setting.operation.retry.limit')}>
                    <AppSelect
                      className='router-section-input'
                      name='RetryTimes'
                      onChange={handleInputChange}
                      value={inputs.RetryTimes}
                      placeholder={t('setting.operation.retry.limit_placeholder')}
                      options={[
                        {
                          key: 'disabled',
                          text: t('setting.operation.retry.options.disabled'),
                          value: '0',
                        },
                        {
                          key: 'all_candidates',
                          text: t('setting.operation.retry.options.all_candidates'),
                          value: '1',
                        },
                      ]}
                    />
                  </AppField>
                </AppFormRow>
                <AppFormActions align='start'>
                  <AppButton
                    className='router-section-button'
                    onClick={() => {
                      saveSectionConfig('retry').then();
                    }}
                  >
                    {t('setting.operation.retry.buttons.save')}
                  </AppButton>
                </AppFormActions>
              </div>
              {shouldRenderDividerAfter('retry') ? <AppDivider /> : null}
            </>
          ) : null}

          {sectionVisible.log ? (
            <>
              {showSectionTitle ? (
                <AppFilterHeader
                  title={t('setting.operation.log.title')}
                  titleClassName='router-ui-section-title'
                  className='router-toolbar-compact'
                />
              ) : null}
              <div className='router-settings-section-body'>
                <AppFormRow>
                  <AppField label={t('setting.operation.log.enable_consume')}>
                    <AppSwitch
                      checked={inputs.LogConsumeEnabled === 'true'}
                      onChange={() =>
                        handleInputChange(null, {
                          name: 'LogConsumeEnabled',
                          value: inputs.LogConsumeEnabled === 'true'
                            ? 'false'
                            : 'true',
                        })
                      }
                    />
                  </AppField>
                </AppFormRow>
              </div>
              {shouldRenderDividerAfter('log') ? <AppDivider /> : null}
            </>
          ) : null}

          {sectionVisible.payment ? (
            <>
              {showSectionTitle ? (
                <AppFilterHeader
                  title={t('setting.operation.payment.title')}
                  titleClassName='router-ui-section-title'
                  className='router-toolbar-compact'
                />
              ) : null}
              <div className='router-settings-section-body'>
                <AppFormRow>
                  <AppField label={t('setting.operation.payment.chat_link')}>
                    <AppInput
                      className='router-section-input'
                      name='ChatLink'
                      value={inputs.ChatLink || ''}
                      onChange={handleInputChange}
                      placeholder={t('setting.operation.payment.chat_link_placeholder')}
                    />
                  </AppField>
                </AppFormRow>
                <AppFormActions align='start'>
                  <AppButton
                    className='router-section-button'
                    onClick={() => {
                      saveSectionConfig('payment').then();
                    }}
                  >
                    {t('setting.operation.payment.buttons.save')}
                  </AppButton>
                </AppFormActions>
              </div>
              {shouldRenderDividerAfter('payment') ? <AppDivider /> : null}
            </>
          ) : null}

          {sectionVisible.automation ? (
            <>
              {showSectionTitle ? (
                <AppFilterHeader
                  title={t('setting.operation.automation.title')}
                  titleClassName='router-ui-section-title'
                  className='router-toolbar-compact'
                />
              ) : null}
              <div className='router-settings-section-body'>
                <AppFormRow>
                  <AppField
                    label={t('setting.operation.automation.channel_billing_auto_refresh.enabled')}
                  >
                    <AppSwitch
                      checked={inputs.ChannelBillingAutoRefreshEnabled === 'true'}
                      onChange={() =>
                        handleInputChange(null, {
                          name: 'ChannelBillingAutoRefreshEnabled',
                          value:
                            inputs.ChannelBillingAutoRefreshEnabled === 'true'
                              ? 'false'
                              : 'true',
                        })
                      }
                    />
                  </AppField>
                  <AppField
                    label={t('setting.operation.automation.channel_billing_auto_refresh.interval_seconds')}
                  >
                    <AppInputNumber
                      className='router-section-input'
                      name='ChannelBillingAutoRefreshIntervalSeconds'
                      onChange={handleInputChange}
                      value={inputs.ChannelBillingAutoRefreshIntervalSeconds}
                      min={60}
                      precision={0}
                      fluid
                    />
                  </AppField>
                </AppFormRow>
                <AppFormRow>
                  <AppField
                    label={t('setting.operation.automation.channel_billing_auto_refresh.last_run')}
                  >
                    <AppInput
                      className='router-section-input'
                      value={
                        Number(inputs.ChannelBillingAutoRefreshLastRunAt || 0) > 0
                          ? timestamp2string(
                              Number(inputs.ChannelBillingAutoRefreshLastRunAt || 0)
                            )
                          : '-'
                      }
                      readOnly
                    />
                  </AppField>
                </AppFormRow>
                <AppFormActions align='start'>
                  <AppButton
                    className='router-section-button'
                    onClick={() => {
                      saveSectionConfig('automation').then();
                    }}
                  >
                    {t('setting.operation.automation.buttons.save')}
                  </AppButton>
                </AppFormActions>
              </div>
              {shouldRenderDividerAfter('automation') ? <AppDivider /> : null}
            </>
          ) : null}

          {sectionVisible.pricing ? (
            <>
              {showSectionTitle ? (
                <AppFilterHeader
                  title={t('setting.operation.pricing.title')}
                  titleClassName='router-ui-section-title'
                  className='router-toolbar-compact'
                />
              ) : null}
              <div className='router-settings-section-body'>
                <AppAlert
                  type='info'
                  showIcon
                  className='router-section-message'
                  title={t('setting.operation.pricing.description_title')}
                  description={t('setting.operation.pricing.formula_hint')}
                />
                <AppFormRow>
                  <AppField
                    label={t('setting.operation.pricing.target_margin')}
                    hint={t('setting.operation.pricing.target_margin_hint')}
                  >
                    <AppInputNumber
                      className='router-section-input'
                      name={PRICING_POLICY_KEYS.targetMargin}
                      value={inputs[PRICING_POLICY_KEYS.targetMargin] ?? 0}
                      min={0}
                      max={0.95}
                      precision={6}
                      step={0.01}
                      fluid
                      onChange={handleInputChange}
                    />
                  </AppField>
                  <AppField
                    label={t('setting.operation.pricing.risk_buffer')}
                    hint={t('setting.operation.pricing.risk_buffer_hint')}
                  >
                    <AppInputNumber
                      className='router-section-input'
                      name={PRICING_POLICY_KEYS.riskBuffer}
                      value={inputs[PRICING_POLICY_KEYS.riskBuffer] ?? 0}
                      min={0}
                      precision={6}
                      step={0.01}
                      fluid
                      onChange={handleInputChange}
                    />
                  </AppField>
                </AppFormRow>
                <AppFormRow>
                  <AppField
                    label={t('setting.operation.pricing.cost_rate_floor_enabled')}
                    hint={t('setting.operation.pricing.cost_rate_floor_enabled_hint')}
                  >
                    <AppSwitch
                      checked={
                        inputs[PRICING_POLICY_KEYS.costRateFloorEnabled] === 'true'
                      }
                      onChange={() =>
                        handleInputChange(null, {
                          name: PRICING_POLICY_KEYS.costRateFloorEnabled,
                          value:
                            inputs[PRICING_POLICY_KEYS.costRateFloorEnabled] ===
                            'true'
                              ? 'false'
                              : 'true',
                        })
                      }
                    />
                  </AppField>
                  <AppField
                    label={t('setting.operation.pricing.cost_rate_floor_ttl')}
                    hint={t('setting.operation.pricing.cost_rate_floor_ttl_hint')}
                  >
                    <AppInputNumber
                      className='router-section-input'
                      name={PRICING_POLICY_KEYS.costRateFloorTTLSeconds}
                      value={
                        inputs[PRICING_POLICY_KEYS.costRateFloorTTLSeconds] ?? 900
                      }
                      min={0}
                      step={60}
                      fluid
                      onChange={handleInputChange}
                    />
                  </AppField>
                </AppFormRow>
                <AppFormActions align='start'>
                  <AppButton
                    className='router-section-button'
                    onClick={() => {
                      saveSectionConfig('pricing').then();
                    }}
                  >
                    {t('setting.operation.pricing.buttons.save')}
                  </AppButton>
                </AppFormActions>
              </div>
            </>
          ) : null}

      </div>
    </AppSpin>
  );
};

export default OperationSetting;
