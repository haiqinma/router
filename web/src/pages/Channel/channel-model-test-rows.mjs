export const buildChannelModelTestRows = (
  channelEndpoints = [],
  visibleChannelModels = [],
  buildEndpointKey = (model, endpoint) => `${model}::${endpoint}`,
) => {
  const modelByName = new Map();
  (Array.isArray(visibleChannelModels) ? visibleChannelModels : [])
    .filter((row) => row?.selected === true)
    .forEach((row) => {
      const modelName = (row.model || '').toString().trim();
      if (modelName !== '') {
        modelByName.set(modelName, row);
      }
    });

  return (Array.isArray(channelEndpoints) ? channelEndpoints : [])
    .map((endpointRow) => {
      const modelName = (endpointRow?.model || '').toString().trim();
      const endpoint = (endpointRow?.endpoint || '').toString().trim();
      const modelRow = modelByName.get(modelName);
      if (!modelRow || endpoint === '') {
        return null;
      }
      return {
        ...modelRow,
        endpoint,
        test_key: buildEndpointKey(modelName, endpoint),
        endpoint_enabled: endpointRow.enabled === true,
        endpoint_base_url: endpointRow.base_url || '',
        endpoint_updated_at: endpointRow.updated_at || 0,
        endpoint_last_test_status: endpointRow.last_test_status || '',
        endpoint_last_tested_at: endpointRow.last_tested_at || 0,
        endpoint_last_test_error: endpointRow.last_test_error || '',
      };
    })
    .filter(Boolean);
};
