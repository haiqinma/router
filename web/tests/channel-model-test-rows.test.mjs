import assert from 'node:assert/strict';
import { buildChannelModelTestRows } from '../src/pages/Channel/channel-model-test-rows.mjs';

const models = [
  { model: 'MiniMax-M4', selected: true, type: 'text' },
  { model: 'MiniMax-M3', selected: false, type: 'text' },
];
const endpoints = [
  { model: 'MiniMax-M4', endpoint: '/v1/responses', enabled: true },
  { model: 'MiniMax-M4', endpoint: '/v1/messages', enabled: false },
  { model: 'MiniMax-M3', endpoint: '/v1/messages', enabled: true },
];

assert.deepEqual(
  buildChannelModelTestRows(endpoints, models).map((row) => ({
    model: row.model,
    endpoint: row.endpoint,
    endpoint_enabled: row.endpoint_enabled,
  })),
  [
    {
      model: 'MiniMax-M4',
      endpoint: '/v1/responses',
      endpoint_enabled: true,
    },
    {
      model: 'MiniMax-M4',
      endpoint: '/v1/messages',
      endpoint_enabled: false,
    },
  ],
  'shows configured disabled endpoints for selected models without exposing unselected models',
);
