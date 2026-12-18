import React, { useMemo } from 'react';
import {
  AppButton,
  AppFormActions,
  AppInput,
  AppModal,
  AppSelect,
  AppTable,
} from '../../../router-ui';

function ChannelProviderCatalogImportModal({
  t,
  open,
  onClose,
  loading,
  importing,
  providerOptions,
  provider,
  onProviderChange,
  models,
  existingModels,
  keyword,
  onKeywordChange,
  selectedModels,
  onSelectedModelsChange,
  onImport,
}) {
  const filteredModels = useMemo(() => {
    const normalizedKeyword = (keyword || '').trim().toLowerCase();
    return (Array.isArray(models) ? models : []).filter((item) => {
      const name = (item?.model || '').toString();
      return (
        !existingModels.has(name) &&
        (normalizedKeyword === '' ||
          name.toLowerCase().includes(normalizedKeyword))
      );
    });
  }, [existingModels, keyword, models]);

  return (
    <AppModal
      open={open}
      onClose={onClose}
      title={t('channel.edit.model_selector.catalog_import')}
      size='large'
      footer={
        <AppFormActions>
          <AppButton onClick={onClose} disabled={importing}>
            {t('common.cancel')}
          </AppButton>
          <AppButton
            color='blue'
            loading={importing}
            disabled={selectedModels.length === 0 || importing}
            onClick={onImport}
          >
            {t('channel.edit.model_selector.catalog_import_action', {
              count: selectedModels.length,
            })}
          </AppButton>
        </AppFormActions>
      }
    >
      <div className='router-toolbar-compact router-action-group-tight router-block-gap-sm'>
        <AppSelect
          className='router-section-dropdown router-dropdown-min-170'
          value={provider}
          options={providerOptions}
          onChange={(_, detail) => onProviderChange(detail.value)}
          disabled={loading || importing}
        />
        <AppInput
          className='router-section-input router-search-form-sm'
          icon='search'
          iconPosition='left'
          placeholder={t('channel.edit.model_selector.catalog_search')}
          value={keyword}
          onChange={(_, detail) => onKeywordChange(detail.value)}
        />
      </div>
      <AppTable
        rowKey='model'
        size='small'
        loading={loading}
        dataSource={filteredModels}
        rowSelection={{
          selectedRowKeys: selectedModels,
          onChange: onSelectedModelsChange,
        }}
        columns={[
          {
            title: t('channel.edit.model_selector.table.name'),
            dataIndex: 'model',
            key: 'model',
          },
          {
            title: t('channel.edit.model_selector.table.type'),
            dataIndex: 'type',
            key: 'type',
            width: 120,
            render: (type) => t(`channel.model_types.${type || 'text'}`),
          },
        ]}
        pagination={{ pageSize: 8, showSizeChanger: false }}
      />
    </AppModal>
  );
}

export default ChannelProviderCatalogImportModal;
