import React, { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router-dom';
import { showError } from '../../helpers';
import {
  SupportedModelsSummary,
  buildTopUpOrderReturnURL,
  buildTopUpReturnURL,
  useTopUpWorkspace,
} from './shared.jsx';
import { AppButton, AppSection } from '../../router-ui';
import { formatCreditAmount, formatPaymentAmount } from '../../helpers/render';

const renderPlanAmount = (amount, currency) =>
  formatPaymentAmount(amount, currency);

const resolvePlanID = (plan) =>
  String(plan?.id || plan?.plan_id || plan?.Id || '')
    .trim();

const renderPlanValidity = (validityDays, t) => {
  const days = Number(validityDays || 0);
  if (Number.isFinite(days) && days > 0) {
    return `${days} ${t('common.day')}`;
  }
  return t('common.never');
};

const BalanceTopUpPage = () => {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const { topupPlans, createTopupOrder, userBalanceAmount, renderDisplayAmount } =
    useTopUpWorkspace();
  const [creatingPlanID, setCreatingPlanID] = useState('');

  const handleSubmit = async (plan) => {
    const planID = resolvePlanID(plan);
    if (!planID) {
      showError(t('topup.external_topup.plan_invalid'));
      return;
    }
    setCreatingPlanID(planID);
    try {
      const created = await createTopupOrder({
        business_type: 'balance_topup',
        plan_id: planID,
        return_url: buildTopUpReturnURL(),
      });
      // 需跳转支付的订单与已支付的订单都进入支付结果页，
      // 由结果页区分支付成功与已到账。
      if (created && typeof created === 'object' && created.id) {
        navigate(buildTopUpOrderReturnURL(created.id));
      }
    } finally {
      setCreatingPlanID('');
    }
  };

  return (
    <AppSection
      className='router-section-fill'
      title={
        <div className='router-title-accent-primary'>
          {t('topup.external_topup.title')}
        </div>
      }
    >
      <div className='router-section-stack-spread'>
        <div className='router-pricing-section-hint router-pricing-section-hint-balance'>
          {t('topup.pricing.balance_hint')}
        </div>
        <div className='router-form-hint router-balance-topup-current-balance'>
          {t('topup.external_topup.current_balance')}{' '}
          <strong className='router-title-accent-primary'>
            {renderDisplayAmount(userBalanceAmount)}
          </strong>
        </div>
        <div className='router-grid-top-md router-balance-topup-panel'>
          <div className='router-balance-topup-grid'>
            {(Array.isArray(topupPlans) ? topupPlans : []).map((plan, index) => {
              const planID = resolvePlanID(plan);
              const available = Boolean(plan.group_id?.trim()) && Number.isSafeInteger(plan.credit_amount) && plan.credit_amount > 0;
              return (
                <article
                  key={planID || plan?.name || `plan-${index}`}
                  className='router-balance-topup-card'
                >
                  <div>
                    <div className='router-balance-topup-card-title'>
                      {plan.name || renderPlanAmount(plan.amount, plan.amount_currency)}
                    </div>
                    <div className='router-balance-group'>
                      {plan.group_name || plan.group_id || t('topup.balance_lots.group.unverified')}
                    </div>
                    <div className='router-balance-topup-payline'>
                      {t('topup.external_topup.pay_label', {
                        amount: renderPlanAmount(plan.amount, plan.amount_currency),
                      })}
                    </div>
                    <div className='router-balance-topup-summary'>
                      <div className='router-balance-topup-quota'>
                        {available ? formatCreditAmount(plan.credit_amount) : t('topup.external_topup.unavailable')}
                      </div>
                      <div className='router-text-muted router-balance-topup-muted-line'>
                        {available ? t('topup.external_topup.credited_label') : null}
                      </div>
                      <div className='router-text-muted router-balance-topup-muted-line'>
                        {t('topup.external_topup.validity_label')}：{renderPlanValidity(plan.validity_days, t)}
                      </div>
                    </div>
                    <SupportedModelsSummary models={plan.supported_models} t={t} />
                  </div>
                  <div className='router-balance-topup-card-footer'>
                    <AppButton
                      fluid
                      color='blue'
                      className='router-section-button'
                      disabled={!available || creatingPlanID !== ''}
                      loading={creatingPlanID === planID}
                      onClick={() => handleSubmit(plan)}
                    >
                      {creatingPlanID === planID
                        ? t('topup.external_topup.creating')
                        : t('topup.external_topup.button')}
                    </AppButton>
                  </div>
                </article>
              );
            })}
          </div>
        </div>
      </div>
    </AppSection>
  );
};

export default BalanceTopUpPage;
