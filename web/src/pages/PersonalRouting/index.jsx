/* i18n-skip */
import InfoHint from '../../components/InfoHint';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import {
  AppButton,
  AppEmpty,
  AppErrorState,
  AppField,
  AppFilterHeader,
  AppForm,
  AppFormActions,
  AppIcon,
  AppInput,
  AppModal,
  AppSection,
  AppSegmented,
  AppSelect,
  AppSwitch,
  AppTable,
  AppTabs,
  AppTag,
  AppTextarea,
  AppTooltip,
} from '../../router-ui';
import { API, showError, showSuccess, timestamp2string } from '../../helpers';
import PublisherWorkspace from '../PublisherWorkspace';
import { resolveDefaultModelListURL } from '../Channel/ChannelForm.helpers';
import './index.css';

const POLICY_OPTIONS = [
  { value: 'personal_first', label: '自用渠道优先，供给渠道回退' },
  { value: 'personal_only', label: '仅自用渠道' },
  { value: 'community_only', label: '仅供给渠道' },
  { value: 'community_first', label: '供给渠道优先' },
];

const PROTOCOL_OPTIONS = [
  { value: 'openai', label: 'OpenAI' },
  { value: 'anthropic', label: 'Anthropic' },
  { value: 'gemini', label: 'Gemini' },
  { value: 'ali', label: 'Qwen' },
  { value: 'deepseek', label: 'DeepSeek' },
  { value: 'minimax', label: 'MiniMax' },
];

const emptyConnection = {
  name: '',
  protocol: 'openai',
  base_url: '',
  model_list_url_override: '',
  api_key: '',
  models_text: '',
  priority: 0,
  status: 1,
};

const PERIOD_OPTIONS = [
  { value: 'last_hour', label: '1 小时' },
  { value: 'last_24_hours', label: '24 小时' },
  { value: 'last_7_days', label: '7 天' },
  { value: 'last_30_days', label: '30 天' },
];

const HEALTH_POINT_COLOR = {
  success: 'var(--router-status-success, #16a34a)',
  warning: 'var(--router-status-warning, #d97706)',
  failure: 'var(--router-status-danger, #dc2626)',
  unknown: 'var(--router-border-strong, #cbd5e1)',
};

function parseModels(value) {
  return Array.from(
    new Set(
      String(value || '')
        .split(/[\n,]/)
        .map((item) => item.trim())
        .filter(Boolean)
    )
  ).sort();
}

function PersonalRouting() {
  const [searchParams, setSearchParams] = useSearchParams();
  const requestedTab = searchParams.get('tab');
  const activeTab = ['channels', 'routes', 'supply'].includes(requestedTab)
    ? requestedTab
    : 'channels';
  const requestedPeriod = searchParams.get('period');
  const period = PERIOD_OPTIONS.some((option) => option.value === requestedPeriod)
    ? requestedPeriod
    : 'last_24_hours';
  const [connections, setConnections] = useState([]);
  const [routes, setRoutes] = useState([]);
  const [communityOfferRoutes, setCommunityOfferRoutes] = useState([]);
  const [routeModelOptions, setRouteModelOptions] = useState([]);
  const [quota, setQuota] = useState(null);
  const [loading, setLoading] = useState(true);
  const [groupEnabled, setGroupEnabled] = useState(null);
  const [savingGroup, setSavingGroup] = useState(false);
  const [loadError, setLoadError] = useState('');
  const loadVersion = useRef(0);
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState(null);
  const [saving, setSaving] = useState(false);
  const [verifyingConnectionID, setVerifyingConnectionID] = useState('');
  const [supplySource, setSupplySource] = useState(null);
  const [form] = AppForm.useForm();
  const [routeForm] = AppForm.useForm();

  const load = useCallback(async () => {
    const version = ++loadVersion.current;
    setLoading(true);
    setLoadError('');
    try {
      const [
        connectionResponse,
        routeResponse,
        communityOfferRouteResponse,
        quotaResponse,
        modelsResponse,
      ] = await Promise.all([
        API.get('/api/v1/public/personal/channels/connections', {
          params: { period },
          skipErrorHandler: true,
        }),
        API.get('/api/v1/public/personal/channels/models/routes', {
          skipErrorHandler: true,
        }),
        API.get('/api/v1/public/community-offer-routing/model-routes', {
          skipErrorHandler: true,
        }),
        API.get('/api/v1/public/personal/channels/routing/quota', {
          skipErrorHandler: true,
        }),
        API.get('/api/v1/public/user/models/available', {
          skipErrorHandler: true,
        }),
      ]);
      if (version !== loadVersion.current) return;
      if (!connectionResponse.data?.success)
        throw new Error(connectionResponse.data?.message);
      if (!routeResponse.data?.success)
        throw new Error(routeResponse.data?.message);
      if (!communityOfferRouteResponse.data?.success)
        throw new Error(communityOfferRouteResponse.data?.message);
      if (!quotaResponse.data?.success)
        throw new Error(quotaResponse.data?.message);
      if (!modelsResponse.data?.success)
        throw new Error(modelsResponse.data?.message);
      setGroupEnabled(modelsResponse.data.personal_default_group_enabled);
      setConnections(
        Array.isArray(connectionResponse.data?.data)
          ? connectionResponse.data.data
          : []
      );
      setRoutes(
        Array.isArray(routeResponse.data?.data) ? routeResponse.data.data : []
      );
      setCommunityOfferRoutes(
        Array.isArray(communityOfferRouteResponse.data?.data)
          ? communityOfferRouteResponse.data.data
          : []
      );
      setQuota(quotaResponse.data?.data || null);
      setRouteModelOptions(
        (Array.isArray(modelsResponse.data?.data)
          ? modelsResponse.data.data
          : []
        )
          .map((model) => String(model || '').trim())
          .filter(Boolean)
          .map((model) => ({ value: model, label: model }))
      );
    } catch (error) {
      if (version === loadVersion.current) {
        setLoadError(error?.message || '加载个人路由失败');
      }
    } finally {
      if (version === loadVersion.current) setLoading(false);
    }
  }, [period]);

  useEffect(() => {
    load().then();
    return () => {
      loadVersion.current++;
    };
  }, [load]);

  const selectTab = (tab) => {
    const next = new URLSearchParams(searchParams);
    next.set('tab', tab);
    if (period) next.set('period', period);
    setSearchParams(next);
  };

  const selectPeriod = (_, detail) => {
    const nextPeriod = detail.value;
    const next = new URLSearchParams(searchParams);
    next.set('period', nextPeriod);
    next.set('tab', activeTab);
    setSearchParams(next, { replace: true });
  };

  const openCreate = () => {
    setEditing(null);
    form.setFieldsValue(emptyConnection);
    setModalOpen(true);
  };
  const openEdit = (row) => {
    setEditing(row);
    form.setFieldsValue({
      ...row,
      api_key: '',
      models_text: Array.isArray(row.models) ? row.models.join('\n') : '',
    });
    setModalOpen(true);
  };

  const saveConnection = async () => {
    try {
      const values = await form.validateFields();
      const payload = {
        ...values,
        models: parseModels(values.models_text),
        status: values.status === 1 || values.status === true ? 1 : 2,
      };
      delete payload.models_text;
      if (!editing && !payload.api_key.trim()) {
        form.setFields([{ name: 'api_key', errors: ['请输入 API Key'] }]);
        return;
      }
      setSaving(true);
      const response = editing
        ? await API.put(
            `/api/v1/public/personal/channels/connections/${editing.id}`,
            payload
          )
        : await API.post(
            '/api/v1/public/personal/channels/connections',
            payload
          );
      if (!response.data?.success) throw new Error(response.data?.message);
      showSuccess(editing ? '自用渠道已更新' : '自用渠道已添加');
      setModalOpen(false);
      load().then();
    } catch (error) {
      if (error?.errorFields) return;
      showError(error?.message || '保存自用渠道失败');
    } finally {
      setSaving(false);
    }
  };

  const toggleConnection = async (row, checked) => {
    try {
      const response = await API.put(
        `/api/v1/public/personal/channels/connections/${row.id}`,
        {
          name: row.name,
          protocol: row.protocol,
          base_url: row.base_url,
          model_list_url_override: row.model_list_url_override || '',
          models: row.models,
          priority: row.priority,
          status: checked ? 1 : 2,
        }
      );
      if (!response.data?.success) throw new Error(response.data?.message);
      load().then();
    } catch (error) {
      showError(error?.message || '更新连接状态失败');
    }
  };

  const deleteConnection = async (row) => {
    try {
      const response = await API.delete(
        `/api/v1/public/personal/channels/connections/${row.id}`
      );
      if (!response.data?.success) throw new Error(response.data?.message);
      showSuccess('自用渠道已移除');
      load().then();
    } catch (error) {
      showError(error?.message || '移除自用渠道失败');
    }
  };

  const verifyConnection = async (row) => {
    setVerifyingConnectionID(row.id);
    try {
      const response = await API.post(
        `/api/v1/public/personal/channels/connections/${row.id}/verify`
      );
      if (!response.data?.success) throw new Error(response.data?.message);
      showSuccess('连接和 API Key 验证通过');
      load().then();
    } catch (error) {
      showError(error?.message || '验证自用渠道失败');
      load().then();
    } finally {
      setVerifyingConnectionID('');
    }
  };

  const saveRoute = async () => {
    try {
      const values = await routeForm.validateFields();
      const response = await API.put(
        '/api/v1/public/personal/channels/models/routes',
        values
      );
      if (!response.data?.success) throw new Error(response.data?.message);
      routeForm.resetFields();
      showSuccess('模型路由规则已保存');
      load().then();
    } catch (error) {
      if (!error?.errorFields) showError(error?.message || '保存模型路由失败');
    }
  };

  const deleteRoute = async (row) => {
    try {
      const response = await API.delete(
        `/api/v1/public/personal/channels/models/routes/${encodeURIComponent(
          row.model
        )}`
      );
      if (!response.data?.success) throw new Error(response.data?.message);
      showSuccess('模型路由规则已移除');
      load().then();
    } catch (error) {
      showError(error?.message || '移除模型路由失败');
    }
  };

  const deleteCommunityOfferRoute = async (row) => {
    try {
      const response = await API.delete(
        `/api/v1/public/community-offer-routing/model-routes/${encodeURIComponent(
          row.model
        )}`
      );
      if (!response.data?.success) throw new Error(response.data?.message);
      showSuccess('社区报价路由已移除');
      load().then();
    } catch (error) {
      showError(error?.message || '移除社区报价路由失败');
    }
  };

  const routeColumns = useMemo(
    () => [
      { title: '模型', dataIndex: 'model' },
      {
        title: '路由策略',
        dataIndex: 'route_policy',
        render: (value) =>
          POLICY_OPTIONS.find((item) => item.value === value)?.label || value,
      },
      {
        title: '操作',
        width: 96,
        render: (_, row) => (
          <AppButton type='text' danger onClick={() => deleteRoute(row)}>
            移除
          </AppButton>
        ),
      },
    ],
    []
  );
  const communityOfferRouteColumns = useMemo(
    () => [
      { title: '模型', dataIndex: 'model' },
      {
        title: '固定社区报价',
        dataIndex: 'offer_id',
        render: (value) => (
          <span className='personal-routing-models'>{value}</span>
        ),
      },
      {
        title: '操作',
        width: 96,
        render: (_, row) => (
          <AppButton
            type='text'
            danger
            onClick={() => deleteCommunityOfferRoute(row)}
          >
            移除
          </AppButton>
        ),
      },
    ],
    []
  );

  const openSupplyFromConnection = (row) => {
    setSupplySource(row);
    selectTab('supply');
  };

  const renderVerification = (row) => {
    if (!row.last_checked_at) return <AppTag color='grey'>未验证</AppTag>;
    if (row.last_check_ok) return <AppTag color='green'>验证通过</AppTag>;
    return (
      <AppTag color='red' title={row.last_check_error || '验证失败'}>
        验证失败
      </AppTag>
    );
  };

  const renderHealthStrip = (row) => {
    const points = Array.isArray(row.runtime_metrics?.points)
      ? row.runtime_metrics.points
      : [];
    const label = `${row.name}：成功 ${
      row.runtime_metrics?.success_count || 0
    }，失败 ${row.runtime_metrics?.failure_count || 0}`;
    return (
      <div
        className='personal-channel-health-strip'
        role='img'
        aria-label={label}
      >
        {points.map((point, index) => (
          <span
            key={`${point.bucket_start || index}`}
            title={`${point.success_count || 0} 成功 / ${
              point.failure_count || 0
          } 失败${point.probe_count ? ` · 探测 ${point.probe_count}` : ''}${point.probe_missed_count ? ` · 漏检 ${point.probe_missed_count}` : ''}`}
            style={{
              background:
                HEALTH_POINT_COLOR[point.state] || HEALTH_POINT_COLOR.unknown,
            }}
          />
        ))}
      </div>
    );
  };

  const loadFeedback = loading ? (
    <div className='personal-channel-loading' role='status'>
      正在加载…
    </div>
  ) : loadError ? (
    <AppErrorState
      message={<span role='alert'>{loadError}</span>}
      onRetry={load}
      retryText='重试'
    />
  ) : null;

  const toggleGroup = async (_, { checked }) => {
    setSavingGroup(true);
    try {
      const { data } = await API.put('/api/v1/public/personal/groups/default', { enabled: checked });
      if (!data?.success) throw new Error(data?.message);
      setGroupEnabled(data.data.enabled);
      await load();
    } catch (error) {
      showError(error.message || '更新个人分组失败');
    } finally {
      setSavingGroup(false);
    }
  };

  const providers = (
    <AppSection
      className='personal-routing-section personal-channel-section'
      title={
        <span className='personal-routing-section-title'>
          个人默认分组
          <InfoHint label='个人默认分组说明'>
            启用后可在 API Token 中选择本组。空闲渠道会自动探测，消耗自己的上游额度。
          </InfoHint>
          {typeof groupEnabled === 'boolean' && (
            <AppSwitch aria-label='启用个人默认分组' checked={groupEnabled}
              disabled={loading || Boolean(loadError)} loading={savingGroup} onChange={toggleGroup} />
          )}
        </span>
      }
      extra={
        <div className='personal-channel-section-actions'>
          <AppSegmented
            options={PERIOD_OPTIONS}
            value={period}
            onChange={selectPeriod}
          />
          <AppButton
            color='blue'
            icon={<AppIcon name='plus' />}
            onClick={openCreate}
          >
            添加渠道
          </AppButton>
        </div>
      }
    >
      {loadFeedback || (connections.length === 0 ? (
        <AppEmpty>还没有自用渠道</AppEmpty>
      ) : (
        <div className='personal-channel-diagnostic-list'>
          {connections.map((row) => {
            const metrics = row.runtime_metrics || {};
            const successRate =
              metrics.request_count > 0
                ? `${(Number(metrics.success_rate || 0) * 100).toFixed(1)}%`
                : '-';
            return (
              <article className='personal-channel-diagnostic-row' key={row.id}>
                <div className='personal-channel-identity'>
                  <div className='personal-channel-title'>
                    <strong>{row.name}</strong>
                    <AppTag>
                      {PROTOCOL_OPTIONS.find(
                        (item) => item.value === row.protocol
                      )?.label || row.protocol}
                    </AppTag>
                  </div>
                  <span>{row.base_url || '使用协议官方地址'}</span>
                  <span>
                    {Array.isArray(row.models) ? row.models.join(', ') : '-'}
                  </span>
                </div>
                <div className='personal-channel-observation'>
                  {renderHealthStrip(row)}
                  <div className='personal-channel-metrics'>
                    <div>
                      <span>成功 / 失败</span>
                      <strong>
                        {metrics.success_count || 0} /{' '}
                        {metrics.failure_count || 0}
                      </strong>
                    </div>
                    <div>
                      <span>成功率</span>
                      <strong>{successRate}</strong>
                    </div>
                    <div>
                      <span>平均延迟</span>
                      <strong>
                        {metrics.avg_latency_ms > 0
                          ? `${metrics.avg_latency_ms} ms`
                          : '-'}
                      </strong>
                    </div>
                    <div>
                      <span>调用量</span>
                      <strong>{metrics.request_count || 0}</strong>
                    </div>
                  </div>
                </div>
                <details className='personal-channel-mobile-details'>
                  <summary>连接详情</summary>
                  <div className='personal-channel-secondary'>
                    <div>
                      <span>连接验证</span>
                      {renderVerification(row)}
                      {row.last_checked_at ? (
                        <small>{timestamp2string(row.last_checked_at)}</small>
                      ) : null}
                    </div>
                    <div>
                      <span className='personal-channel-label-with-help'>
                        额度 / 成本
                        <InfoHint label='额度与成本说明'>
                          余额与费用由供应商记录，请在供应商账户中查看。
                        </InfoHint>
                      </span>
                      <strong>供应商侧</strong>
                    </div>
                  </div>
                </details>
                <div className='personal-channel-secondary personal-channel-secondary-desktop'>
                  <div>
                    <span>连接验证</span>
                    {renderVerification(row)}
                    {row.last_checked_at ? (
                      <small>{timestamp2string(row.last_checked_at)}</small>
                    ) : null}
                  </div>
                  <div>
                    <span className='personal-channel-label-with-help'>
                      额度 / 成本
                      <InfoHint label='额度与成本说明'>
                        余额与费用由供应商记录，请在供应商账户中查看。
                      </InfoHint>
                    </span>
                    <strong>供应商侧</strong>
                  </div>
                </div>
                <div className='personal-channel-row-actions'>
                  <AppSwitch
                    aria-label={`启用 ${row.name}`}
                    checked={row.status === 1}
                    onChange={(_, detail) =>
                      toggleConnection(row, detail.checked)
                    }
                  />
                  <AppButton
                    type='text'
                    loading={verifyingConnectionID === row.id}
                    onClick={() => verifyConnection(row)}
                  >
                    验证连接
                  </AppButton>
                  <AppButton type='text' onClick={() => openEdit(row)}>
                    编辑
                  </AppButton>
                  <AppButton
                    type='text'
                    onClick={() => openSupplyFromConnection(row)}
                  >
                    {row.supply ? '查看供给' : '申请参与供给'}
                  </AppButton>
                  <AppButton
                    type='text'
                    danger
                    onClick={() => deleteConnection(row)}
                  >
                    移除
                  </AppButton>
                </div>
              </article>
            );
          })}
        </div>
      ))}
    </AppSection>
  );

  const modelRoutes = loadFeedback || (
    <div className='personal-routing-stack'>
      <AppSection
        title={
          <span className='personal-routing-section-title'>
            个人来源用量
            <InfoHint label='个人来源用量说明'>
              这里只统计个人渠道请求，不计入套餐限额或收费。
            </InfoHint>
          </span>
        }
      >
        <div className='personal-routing-quota'>
          <div>
            <strong>{quota?.used_requests ?? 0}</strong>
            <span>{quota?.period || '-'} 已使用请求</span>
          </div>
        </div>
      </AppSection>
      <AppSection
        title={
          <span className='personal-routing-section-title'>
            模型路由规则
            <InfoHint label='模型路由规则说明'>
              仅对沿用来源策略的 API Token 生效。
            </InfoHint>
          </span>
        }
      >
        <AppForm
          form={routeForm}
          layout='vertical'
          className='personal-routing-rule-form'
        >
          <AppField label='模型' required>
            <AppForm.Item
              name='model'
              rules={[{ required: true, message: '请选择模型' }]}
              noStyle
            >
              <AppSelect
                options={routeModelOptions}
                search
                placeholder='选择当前账号可用模型'
              />
            </AppForm.Item>
          </AppField>
          <AppField label='策略' required>
            <AppForm.Item
              name='route_policy'
              initialValue='personal_first'
              noStyle
            >
              <AppSelect options={POLICY_OPTIONS} />
            </AppForm.Item>
          </AppField>
          <AppFormActions>
            <AppButton color='blue' onClick={saveRoute}>
              保存规则
            </AppButton>
          </AppFormActions>
        </AppForm>
        <AppTable
          rowKey='model'
          columns={routeColumns}
          dataSource={routes}
          loading={loading}
          pagination={false}
          locale={{
            emptyText: (
              <AppEmpty>未设置模型级规则，将使用 API Token 的默认策略</AppEmpty>
            ),
          }}
        />
      </AppSection>
      <AppSection
        title={
          <span className='personal-routing-section-title'>
            固定模型报价
            <InfoHint label='固定模型报价说明'>
              在“模型报价”中选中的报价会固定到对应模型，不会自动切换发布者。移除后恢复 API Token 和模型规则的来源策略。
            </InfoHint>
          </span>
        }
      >
        <AppTable
          rowKey='model'
          columns={communityOfferRouteColumns}
          dataSource={communityOfferRoutes}
          loading={loading}
          pagination={false}
          locale={{
            emptyText: <AppEmpty>尚未为任何模型选择报价</AppEmpty>,
          }}
        />
      </AppSection>
    </div>
  );

  const supply = (
    <PublisherWorkspace
      embedded
      sourceConnection={supplySource}
      onSourceConsumed={() => setSupplySource(null)}
    />
  );

  return (
    <div className='dashboard-container personal-routing-page'>
      <AppFilterHeader
        title='我的渠道'
        titleTag='h1'
        meta={
          <InfoHint label='个人渠道说明'>
            自用渠道仅供本人使用。申请参与供给会创建独立的供给渠道。
          </InfoHint>
        }
      />
      <AppTabs
        activeKey={activeTab}
        onChange={selectTab}
        items={[
          { key: 'channels', label: '渠道', children: providers },
          { key: 'routes', label: '路由策略', children: modelRoutes },
          { key: 'supply', label: '供给与收益', children: supply },
        ]}
      />
      <AppModal
        open={modalOpen}
        onClose={() => setModalOpen(false)}
        title={editing ? '编辑自用渠道' : '添加自用渠道'}
        size='small'
        footer={
          <AppFormActions>
            <AppButton onClick={() => setModalOpen(false)}>取消</AppButton>
            <AppButton color='blue' loading={saving} onClick={saveConnection}>
              保存
            </AppButton>
          </AppFormActions>
        }
      >
        <AppForm form={form} layout='vertical' initialValues={emptyConnection}>
          <AppField label='连接名称' required>
            <AppForm.Item
              name='name'
              rules={[{ required: true, message: '请输入连接名称' }]}
              noStyle
            >
              <AppInput placeholder='例如 我的 OpenAI' />
            </AppForm.Item>
          </AppField>
          <AppField
            label='上游接口类型'
            required
            labelHelp={<InfoHint label='上游接口类型说明'>客户端请求路径决定 Router 接收的接口类型。本项决定 Router 如何鉴权并适配上游请求和响应，也用于模型同步。</InfoHint>}
          >
            <AppForm.Item
              name='protocol'
              getValueFromEvent={(_, detail) => detail.value}
              noStyle
            >
              <AppSelect options={PROTOCOL_OPTIONS} />
            </AppForm.Item>
          </AppField>
          <AppField
            label='Base URL'
            labelHelp={
              <InfoHint label='Base URL 说明'>
                留空使用协议默认地址；自定义地址需使用 HTTPS 公网地址。DeepSeek 请填写服务根地址 https://api.deepseek.com。
              </InfoHint>
            }
          >
            <AppForm.Item name='base_url' noStyle>
              <AppInput placeholder='https://api.example.com/v1' />
            </AppForm.Item>
          </AppField>
          <AppField
            label='模型列表地址'
            labelHelpClassName='router-ui-field-label-help-spread'
            labelHelp={
              <>
                <InfoHint label='模型列表地址说明'>只用于模型目录同步。留空时按上游接口类型和模型访问地址生成。</InfoHint>
                <AppTooltip title='恢复默认地址'>
                  <span className='router-info-hint-action-wrap'>
                    <button
                      type='button'
                      className='router-info-hint router-info-hint-action'
                      aria-label='恢复默认地址'
                      onClick={() =>
                        form.setFieldValue('model_list_url_override', '')
                      }
                    >
                      <AppIcon name='exchange' />
                    </button>
                  </span>
                </AppTooltip>
              </>
            }
          >
            <AppForm.Item shouldUpdate noStyle>
              {({ getFieldValue }) => {
                const defaultURL = resolveDefaultModelListURL(
                  getFieldValue('base_url'),
                  getFieldValue('protocol')
                );
                return (
                  <AppForm.Item name='model_list_url_override' noStyle>
                    <AppInput placeholder={defaultURL || '自动生成默认地址'} />
                  </AppForm.Item>
                );
              }}
            </AppForm.Item>
          </AppField>
          <AppField
            label={editing ? '轮换 API Key' : 'API Key'}
            required={!editing}
            labelHelp={
              <InfoHint label='API Key 说明'>
                {editing
                  ? '留空保留当前密钥，填写则替换。'
                  : '密钥会加密保存，之后不会再显示。'}
              </InfoHint>
            }
          >
            <AppForm.Item
              name='api_key'
              rules={
                editing ? [] : [{ required: true, message: '请输入 API Key' }]
              }
              noStyle
            >
              <AppInput type='password' autoComplete='new-password' />
            </AppForm.Item>
          </AppField>
          <AppField
            label='模型范围'
            required
            labelHelp={
              <InfoHint label='模型范围说明'>
                每行填写一个模型，也可用逗号分隔。
              </InfoHint>
            }
          >
            <AppForm.Item
              name='models_text'
              rules={[{ required: true, message: '至少填写一个模型' }]}
              noStyle
            >
              <AppTextarea rows={4} placeholder={'gpt-5.1\ngpt-5.1-mini'} />
            </AppForm.Item>
          </AppField>
          <AppField
            label='优先级'
            labelHelp={
              <InfoHint label='优先级说明'>
                同一模型有多个个人渠道时，数值越大越优先。
              </InfoHint>
            }
          >
            <AppForm.Item name='priority' noStyle>
              <AppInput type='number' />
            </AppForm.Item>
          </AppField>
          <AppField label='启用连接'>
            <AppForm.Item
              name='status'
              valuePropName='checked'
              getValueProps={(value) => ({
                checked: value === 1 || value === true,
              })}
              getValueFromEvent={(_, detail) => detail.checked}
              noStyle
            >
              <AppSwitch aria-label='启用连接' />
            </AppForm.Item>
          </AppField>
        </AppForm>
      </AppModal>
    </div>
  );
}

export default PersonalRouting;
