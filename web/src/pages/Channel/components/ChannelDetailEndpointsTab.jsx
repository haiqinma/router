import React, { useMemo, useState } from 'react';
import {
  AppAlert,
  AppButton,
  AppDetailSection,
  AppField,
  AppFilterHeader,
  AppFormActions,
  AppFormRow,
  AppIcon,
  AppInput,
  AppModal,
  AppPopconfirm,
  AppSelect,
  AppSwitch,
  AppTable,
  AppTableActionButton,
  AppTextarea,
  AppTooltip,
} from '../../../router-ui';
import { CHANNEL_PROTOCOL_OPTIONS } from '../../../constants/channel.constants';
import ChannelEndpointBatchPolicyModal from './ChannelEndpointBatchPolicyModal';

const formatTimestamp = (value) => {
  const timestamp = Number(value || 0);
  if (timestamp <= 0) {
    return '';
  }
  return new Date(timestamp * 1000).toLocaleString();
};

const resolvePolicyTemplateLabel = (t, templateKey) => {
  const normalized = (templateKey || '').toString().trim();
  switch (normalized) {
    case 'OVERRIDE_ENDPOINT_BASE_URL':
      return t('channel.edit.endpoint_policies.templates.override_base_url');
    case 'IMAGE_URL_TO_BASE64':
      return t('channel.edit.endpoint_policies.templates.image_url_to_base64');
    case 'CUSTOM_REQUEST_POLICY':
      return t('channel.edit.endpoint_policies.templates.custom_request_policy');
    default:
      return normalized || '-';
  }
};

const buildEmptyBatchPolicyDraft = () => ({
  template_key: '',
  access_base_url: '',
  enabled: true,
  reason: '',
  capabilities: '',
  request_policy: '',
  response_policy: '',
});

const ChannelDetailEndpointsTab = ({
  t,
  columnWidths,
  endpointSummaryText,
  channelEndpoints,
  channelEndpointsLoading,
  channelEndpointsError,
  buildChannelEndpointKey,
  endpointCapabilityReadonly,
  endpointMutatingKey,
  updateChannelEndpointCapability,
  channelEndpointPoliciesLoading,
  channelEndpointPolicies = [],
  channelEndpointPoliciesError,
  endpointPolicyReadonly,
  endpointPolicyDeletingKey,
  removeEndpointPolicy = () => {},
  openEndpointPolicyEditor,
  endpointBatchMutating = false,
  handleBatchUpdateEndpointCapabilities = () => {},
  handleBatchClearEndpointPolicies = () => {},
  handleBatchApplyEndpointPolicy = () => {},
  endpointPolicyTemplates = [],
}) => {
  const [batchMode, setBatchMode] = useState(false);
  const [batchRowKeys, setBatchRowKeys] = useState([]);
  const [applyModalOpen, setApplyModalOpen] = useState(false);
  const [applyDraft, setApplyDraft] = useState(buildEmptyBatchPolicyDraft);
  const [selectedApplyTemplate, setSelectedApplyTemplate] = useState('');
  const [bindingEditorRow, setBindingEditorRow] = useState(null);
  const [bindingDraft, setBindingDraft] = useState(null);
  const [bindingSaving, setBindingSaving] = useState(false);

  const batchRows = useMemo(() => {
    const selectedKeySet = new Set(batchRowKeys);
    return channelEndpoints.filter((row) =>
      selectedKeySet.has(buildChannelEndpointKey(row.model, row.endpoint)),
    );
  }, [batchRowKeys, buildChannelEndpointKey, channelEndpoints]);

  const batchBusy = endpointBatchMutating;
  const batchCount = batchRows.length;

  const exitBatchMode = () => {
    setBatchMode(false);
    setBatchRowKeys([]);
  };

  const runBatchToggle = async (enabled) => {
    const ok = await handleBatchUpdateEndpointCapabilities(batchRows, enabled);
    if (ok) {
      exitBatchMode();
    }
  };

  const runBatchClearPolicies = async () => {
    const ok = await handleBatchClearEndpointPolicies(batchRows);
    if (ok) {
      exitBatchMode();
    }
  };

  const templateOptions = useMemo(
    () =>
      (Array.isArray(endpointPolicyTemplates) ? endpointPolicyTemplates : []).map(
        (template) => ({
          key: template.value,
          value: template.value,
          text: template.text,
        }),
      ),
    [endpointPolicyTemplates],
  );

  const applyBatchTemplate = (templateValue) => {
    const nextValue = (templateValue || '').toString();
    if (nextValue === '') {
      setSelectedApplyTemplate('');
      setApplyDraft((prev) => ({
        ...buildEmptyBatchPolicyDraft(),
        enabled: prev.enabled,
      }));
      return;
    }
    const template = (
      Array.isArray(endpointPolicyTemplates) ? endpointPolicyTemplates : []
    ).find((item) => item.value === nextValue);
    if (!template) {
      return;
    }
    setSelectedApplyTemplate(nextValue);
    setApplyDraft((prev) => ({
      ...prev,
      ...template.buildDraft(prev),
      template_key: nextValue,
    }));
  };

  const openApplyModal = () => {
    setApplyDraft(buildEmptyBatchPolicyDraft());
    setSelectedApplyTemplate('');
    setApplyModalOpen(true);
  };

  const closeApplyModal = () => {
    if (batchBusy) {
      return;
    }
    setApplyModalOpen(false);
    setApplyDraft(buildEmptyBatchPolicyDraft());
    setSelectedApplyTemplate('');
  };

  const openBindingEditor = (row) => {
    setBindingEditorRow(row);
    setBindingDraft({
      base_url: (row?.base_url || '').toString(),
      adapter: (row?.adapter || '').toString(),
      upstream_path: (row?.upstream_path || '').toString(),
      auth_mode: (row?.auth_mode || '').toString(),
      headers: (row?.headers || '').toString(),
      parameters: (row?.parameters || '').toString(),
    });
  };

  const closeBindingEditor = () => {
    if (bindingSaving) {
      return;
    }
    setBindingEditorRow(null);
    setBindingDraft(null);
  };

  const saveBindingEditor = async () => {
    if (!bindingEditorRow || !bindingDraft) {
      return;
    }
    setBindingSaving(true);
    try {
      const saved = await updateChannelEndpointCapability(bindingEditorRow, {
        base_url: bindingDraft.base_url,
        adapter: bindingDraft.adapter,
        upstream_path: bindingDraft.upstream_path,
        auth_mode: bindingDraft.auth_mode,
        headers: bindingDraft.headers,
        parameters: bindingDraft.parameters,
      });
      if (saved) {
        setBindingEditorRow(null);
        setBindingDraft(null);
      }
    } finally {
      setBindingSaving(false);
    }
  };

  const runBatchApply = async () => {
    const ok = await handleBatchApplyEndpointPolicy(batchRows, applyDraft);
    if (ok) {
      setApplyModalOpen(false);
      setApplyDraft(buildEmptyBatchPolicyDraft());
      setSelectedApplyTemplate('');
      exitBatchMode();
    }
  };

  const tableRowSelection = batchMode
    ? {
        selectedRowKeys: batchRowKeys,
        getCheckboxProps: () => ({ disabled: batchBusy }),
        onChange: (keys) => setBatchRowKeys(Array.isArray(keys) ? keys : []),
      }
    : undefined;

  const renderBatchToolbar = () => (
    <AppFilterHeader
      className='router-toolbar-compact'
      actions={
        batchMode ? (
          <>
            <span className='router-toolbar-meta'>
              {t('channel.edit.endpoint_capabilities.batch.selected_count', {
                count: batchCount,
              })}
            </span>
            <AppButton
              type='button'
              color='blue'
              className='router-page-button'
              loading={batchBusy}
              disabled={batchCount === 0 || batchBusy || endpointCapabilityReadonly}
              onClick={() => runBatchToggle(true)}
            >
              {t('channel.edit.endpoint_capabilities.batch.enable_selected', {
                count: batchCount,
              })}
            </AppButton>
            <AppButton
              type='button'
              className='router-page-button'
              loading={batchBusy}
              disabled={batchCount === 0 || batchBusy || endpointCapabilityReadonly}
              onClick={() => runBatchToggle(false)}
            >
              {t('channel.edit.endpoint_capabilities.batch.disable_selected', {
                count: batchCount,
              })}
            </AppButton>
            <AppButton
              type='button'
              className='router-page-button'
              disabled={batchCount === 0 || batchBusy || endpointPolicyReadonly}
              onClick={openApplyModal}
            >
              {t('channel.edit.endpoint_capabilities.batch.apply_policy', {
                count: batchCount,
              })}
            </AppButton>
            <AppPopconfirm
              title={t(
                'channel.edit.endpoint_capabilities.batch.clear_policies_confirm',
                { count: batchCount },
              )}
              okButtonProps={{ danger: true }}
              okText={t('common.confirm')}
              cancelText={t('common.cancel')}
              onConfirm={runBatchClearPolicies}
              disabled={batchCount === 0 || batchBusy || endpointPolicyReadonly}
            >
              <span>
                <AppButton
                  type='button'
                  color='red'
                  className='router-page-button'
                  loading={batchBusy}
                  disabled={batchCount === 0 || batchBusy || endpointPolicyReadonly}
                >
                  {t(
                    'channel.edit.endpoint_capabilities.batch.clear_policies_selected',
                    { count: batchCount },
                  )}
                </AppButton>
              </span>
            </AppPopconfirm>
            <AppButton
              type='button'
              className='router-page-button'
              disabled={batchBusy}
              onClick={exitBatchMode}
            >
              {t('channel.edit.endpoint_capabilities.batch.cancel')}
            </AppButton>
          </>
        ) : (
          <AppButton
            type='button'
            className='router-page-button'
            disabled={
              (endpointCapabilityReadonly && endpointPolicyReadonly) ||
              channelEndpoints.length === 0
            }
            onClick={() => {
              setBatchRowKeys([]);
              setBatchMode(true);
            }}
          >
            {t('channel.edit.endpoint_capabilities.batch.enter')}
          </AppButton>
        )
      }
    />
  );
  const buildDisableInfo = (row) => {
    const parts = [];
    const disabledBy = (row?.disabled_by || '').toString().trim();
    const disabledAt = formatTimestamp(row?.disabled_at);
    const disabledReason = (row?.disabled_reason || '').toString().trim();
    if (disabledBy) {
      parts.push(t('channel.edit.capability_disable.by', { value: disabledBy }));
    }
    if (disabledAt) {
      parts.push(t('channel.edit.capability_disable.at', { value: disabledAt }));
    }
    if (disabledReason) {
      parts.push(t('channel.edit.capability_disable.reason', { value: disabledReason }));
    }
    return parts.join('\n');
  };

  const policiesByKey = useMemo(() => {
    const result = new Map();
    channelEndpointPolicies.forEach((row) => {
      const key = buildChannelEndpointKey(row.model, row.endpoint);
      if (!result.has(key)) {
        result.set(key, []);
      }
      result.get(key).push(row);
    });
    return result;
  }, [buildChannelEndpointKey, channelEndpointPolicies]);

  return (
    <AppDetailSection
      title={t('channel.edit.endpoint_capabilities.title')}
      titleTag='span'
      headerStart={<span className='router-toolbar-meta'>({endpointSummaryText})</span>}
    >
      <div>
        <AppAlert
          type='info'
          showIcon
          className='router-section-message'
          title={t('channel.edit.endpoint_capabilities.hint')}
        />
        {renderBatchToolbar()}
        <AppTable
          className='router-detail-table router-channel-endpoint-capability-table'
          pagination={false}
          scroll={{ x: 680 }}
          rowSelection={tableRowSelection}
          locale={{
            emptyText: channelEndpointsLoading
              ? t('channel.edit.endpoint_capabilities.loading')
              : channelEndpoints.length === 0
                ? t('channel.edit.endpoint_capabilities.empty')
                : t('channel.edit.endpoint_capabilities.empty'),
          }}
          rowKey={(row) => buildChannelEndpointKey(row.model, row.endpoint)}
          dataSource={channelEndpoints}
          columns={[
            {
              title: t('channel.edit.endpoint_capabilities.table.model'),
              dataIndex: 'model',
              key: 'model',
              width: columnWidths[0],
              render: (value) => (
                <span
                  className='router-cell-truncate router-monospace-value'
                  title={value}
                >
                  {value}
                </span>
              ),
            },
            {
              title: t('channel.edit.endpoint_capabilities.table.endpoint'),
              dataIndex: 'endpoint',
              key: 'endpoint',
              width: columnWidths[1],
              render: (value) => (
                <span className='router-cell-truncate' title={value}>
                  {value}
                </span>
              ),
            },
            {
              title: t('channel.edit.endpoint_capabilities.table.enabled'),
              key: 'enabled',
              width: columnWidths[2],
              align: 'center',
              render: (_, row) => {
                const endpointKey = buildChannelEndpointKey(
                  row.model,
                  row.endpoint,
                );
                const isMutating = endpointMutatingKey === endpointKey;
                const blockedReason = (row.enable_block_reason || '').trim();
                const disableInfo = buildDisableInfo(row);
                const disabled =
                  endpointCapabilityReadonly ||
                  isMutating ||
                  batchBusy ||
                  (!!blockedReason && row.enabled !== true);
                return (
                  <AppSwitch
                    checked={row.enabled === true}
                    disabled={disabled}
                    title={blockedReason || disableInfo || undefined}
                    onChange={(_, { checked }) =>
                      updateChannelEndpointCapability(row, {
                        enabled: checked === true,
                      })
                    }
                  />
                );
              },
            },
            {
              title: t('channel.edit.endpoint_capabilities.table.access_policy'),
              key: 'policy',
              width: columnWidths[3],
              render: (_, row) => {
                const endpointKey = buildChannelEndpointKey(
                  row.model,
                  row.endpoint,
                );
                const policyRows = policiesByKey.get(endpointKey) || [];
                if (
                  channelEndpointPoliciesLoading &&
                  channelEndpointPolicies.length === 0
                ) {
                  return (
                    <span className='router-cell-truncate'>
                      {t('channel.edit.endpoint_policies.loading')}
                    </span>
                  );
                }
                if (policyRows.length === 0) {
                  return (
                    <span className='router-muted-text'>
                      {t('channel.edit.endpoint_policies.status.not_configured')}
                    </span>
                  );
                }
                return (
                  <div className='router-endpoint-policy-chip-list'>
                    {policyRows.map((policyRow) => {
                      const policyID = (policyRow.id || '').toString().trim();
                      const deleting = endpointPolicyDeletingKey === policyID;
                      const label = resolvePolicyTemplateLabel(
                        t,
                        policyRow.template_key,
                      );
                      return (
                        <span
                          key={policyID || `${endpointKey}-${policyRow.template_key}`}
                          className={[
                            'router-endpoint-policy-chip',
                            policyRow.enabled
                              ? ''
                              : 'router-endpoint-policy-chip-disabled',
                          ]
                            .filter(Boolean)
                            .join(' ')}
                          title={label}
                        >
                          <span className='router-endpoint-policy-chip-label'>
                            {label}
                          </span>
                          <AppTooltip title={t('channel.edit.endpoint_policies.remove_action')}>
                            <AppPopconfirm
                              title={t('channel.edit.endpoint_policies.confirm_remove')}
                              okButtonProps={{ danger: true }}
                              onConfirm={() => removeEndpointPolicy(policyRow)}
                              disabled={
                                endpointPolicyReadonly ||
                                deleting ||
                                batchBusy ||
                                policyID === ''
                              }
                            >
                              <span>
                                <button
                                  type='button'
                                  className='router-endpoint-policy-chip-remove'
                                  disabled={
                                    endpointPolicyReadonly ||
                                    deleting ||
                                    batchBusy ||
                                    policyID === ''
                                  }
                                >
                                  {deleting ? (
                                    <AppIcon name='spinner' />
                                  ) : (
                                    <AppIcon name='close' />
                                  )}
                                </button>
                              </span>
                            </AppPopconfirm>
                          </AppTooltip>
                        </span>
                      );
                    })}
                  </div>
                );
              },
            },
            {
              title: t('channel.edit.endpoint_policies.table.actions'),
              key: 'actions',
              width: columnWidths[4],
              align: 'center',
              render: (_, row) => (
                <div className='router-table-actions-compact'>
                  <AppTableActionButton
                    icon='setting'
                    title={t('channel.edit.endpoint_binding.configure')}
                    disabled={endpointCapabilityReadonly || batchBusy}
                    onClick={() => openBindingEditor(row)}
                  />
                  <AppTableActionButton
                    icon='plus'
                    title={t('channel.edit.endpoint_policies.add_action')}
                    disabled={endpointPolicyReadonly || batchBusy}
                    onClick={() => openEndpointPolicyEditor(row)}
                  />
                </div>
              ),
            },
          ]}
        />
        {channelEndpointsError && (
          <div className='router-error-text router-error-text-top'>
            {channelEndpointsError}
          </div>
        )}
        {channelEndpointPoliciesError && (
          <div className='router-error-text router-error-text-top'>
            {channelEndpointPoliciesError}
          </div>
        )}
      </div>
      <ChannelEndpointBatchPolicyModal
        t={t}
        open={applyModalOpen}
        onClose={closeApplyModal}
        saving={batchBusy}
        targetCount={batchCount}
        templateOptions={templateOptions}
        selectedTemplate={selectedApplyTemplate}
        applyTemplate={applyBatchTemplate}
        draft={applyDraft}
        setDraft={setApplyDraft}
        onApply={runBatchApply}
      />
      <AppModal
        size='large'
        open={!!bindingEditorRow}
        onClose={closeBindingEditor}
        closeOnDimmerClick={!bindingSaving}
        title={t('channel.edit.endpoint_binding.title')}
        footer={
          <AppFormActions>
            <AppButton
              type='button'
              className='router-modal-button'
              onClick={closeBindingEditor}
              disabled={bindingSaving}
            >
              {t('channel.edit.buttons.cancel')}
            </AppButton>
            <AppButton
              type='button'
              color='blue'
              className='router-modal-button'
              loading={bindingSaving}
              disabled={bindingSaving}
              onClick={saveBindingEditor}
            >
              {t('channel.edit.buttons.save')}
            </AppButton>
          </AppFormActions>
        }
      >
        <div className='router-modal-scroll-body'>
          <div className='router-block-gap'>
            <AppFormRow>
              <AppField label={t('channel.edit.endpoint_binding.model')} readOnly>
                <AppInput
                  className='router-modal-input'
                  value={bindingEditorRow?.model || ''}
                  readOnly
                />
              </AppField>
              <AppField label={t('channel.edit.endpoint_binding.endpoint')} readOnly>
                <AppInput
                  className='router-modal-input'
                  value={bindingEditorRow?.endpoint || ''}
                  readOnly
                />
              </AppField>
            </AppFormRow>
            <AppFormRow>
              <AppField label={t('channel.edit.endpoint_binding.adapter')}>
                <AppSelect
                  fluid
                  className='router-modal-dropdown'
                  value={bindingDraft?.adapter || ''}
                  options={[
                    ...CHANNEL_PROTOCOL_OPTIONS.map(({ value, text }) => ({ key: value, value, text })),
                    { key: 'chat_completions', value: 'chat_completions', text: 'Chat Completions' },
                    { key: 'messages', value: 'messages', text: 'Messages' },
                    { key: 'responses', value: 'responses', text: 'Responses' },
                    { key: 'embeddings', value: 'embeddings', text: 'Embeddings' },
                    { key: 'gemini_generate_content', value: 'gemini_generate_content', text: 'Gemini Generate Content' },
                  ]}
                  onChange={(e, { value }) =>
                    setBindingDraft((prev) => ({ ...prev, adapter: value || '' }))
                  }
                />
              </AppField>
              <AppField label={t('channel.edit.endpoint_binding.auth_mode')}>
                <AppSelect
                  fluid
                  className='router-modal-dropdown'
                  value={bindingDraft?.auth_mode || ''}
                  options={[
                    { key: '', value: '', text: t('channel.edit.endpoint_binding.auth_default') },
                    { key: 'bearer', value: 'bearer', text: 'Bearer' },
                    { key: 'x-api-key', value: 'x-api-key', text: 'x-api-key' },
                    { key: 'api-key', value: 'api-key', text: 'api-key' },
                    { key: 'x-goog-api-key', value: 'x-goog-api-key', text: 'x-goog-api-key' },
                    { key: 'none', value: 'none', text: t('channel.edit.endpoint_binding.auth_none') },
                  ]}
                  onChange={(e, { value }) =>
                    setBindingDraft((prev) => ({ ...prev, auth_mode: value || '' }))
                  }
                />
              </AppField>
            </AppFormRow>
            <AppFormRow>
              <AppField label={t('channel.edit.endpoint_binding.base_url')}>
                <AppInput
                  className='router-modal-input'
                  value={bindingDraft?.base_url || ''}
                  placeholder={t('channel.edit.endpoint_binding.base_url_placeholder')}
                  onChange={(e, { value }) =>
                    setBindingDraft((prev) => ({ ...prev, base_url: value || '' }))
                  }
                />
              </AppField>
            </AppFormRow>
            <AppFormRow>
              <AppField label={t('channel.edit.endpoint_binding.upstream_path')}>
                <AppInput
                  className='router-modal-input'
                  value={bindingDraft?.upstream_path || ''}
                  placeholder='/v1/chat/completions'
                  onChange={(e, { value }) =>
                    setBindingDraft((prev) => ({ ...prev, upstream_path: value || '' }))
                  }
                />
              </AppField>
            </AppFormRow>
            <AppFormRow>
              <AppField label={t('channel.edit.endpoint_binding.headers')}>
                <AppTextarea
                  className='router-section-textarea router-code-textarea router-code-textarea-sm'
                  value={bindingDraft?.headers || ''}
                  placeholder='{"HTTP-Referer":"https://router.example"}'
                  onChange={(e, { value }) =>
                    setBindingDraft((prev) => ({ ...prev, headers: value || '' }))
                  }
                />
              </AppField>
            </AppFormRow>
            <AppFormRow>
              <AppField label={t('channel.edit.endpoint_binding.parameters')}>
                <AppTextarea
                  className='router-section-textarea router-code-textarea router-code-textarea-sm'
                  value={bindingDraft?.parameters || ''}
                  placeholder='{"include_usage":true}'
                  onChange={(e, { value }) =>
                    setBindingDraft((prev) => ({ ...prev, parameters: value || '' }))
                  }
                />
              </AppField>
            </AppFormRow>
          </div>
        </div>
      </AppModal>
    </AppDetailSection>
  );
};

export default ChannelDetailEndpointsTab;
