/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useEffect } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import type { TaskPluginOption } from '../../api'
import { channelSchema, type Channel } from '../../types'
import { ChannelsProvider, useChannels } from '../channels-provider'
import { ChannelTestDialog } from '../dialogs/channel-test-dialog'

const originalAuth = useAuthStore.getState().auth
const pluginOptions: TaskPluginOption[] = [
  {
    key: 'relay-x',
    name: 'Relay X',
    models: ['model-a'],
    provider: true,
    relayPaths: ['/v1/responses', '/v1/messages'],
  },
]

function OpenDialog(props: { channel: Channel }) {
  const { setCurrentRow } = useChannels()
  useEffect(() => {
    setCurrentRow(props.channel)
  }, [props.channel, setCurrentRow])
  return <ChannelTestDialog open onOpenChange={() => {}} />
}

function channel(type: number, setting = '') {
  return channelSchema.parse({
    id: 9,
    name: 'Test channel',
    type,
    key: '',
    status: 1,
    created_time: 1,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    models: 'model-a',
    setting,
  })
}

beforeEach(() => {
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: { id: 1, username: 'root', role: ROLE.SUPER_ADMIN },
    },
  })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/task_plugin_options') {
      return { data: { success: true, data: pluginOptions } }
    }
    throw new Error(`Unexpected GET ${url}`)
  })
})

afterEach(() => {
  cleanup()
  useAuthStore.setState({ auth: originalAuth })
  vi.restoreAllMocks()
})

async function endpointOptions() {
  const user = userEvent.setup()
  await user.click(
    await screen.findByRole('combobox', { name: 'Endpoint Type' })
  )
  return within(await screen.findByRole('listbox'))
    .getAllByRole('option')
    .map((option) => option.textContent)
}

test('a plugin channel offers only the endpoints its plugin relays', async () => {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channel(61, '{"task_plugin_key":"relay-x"}')} />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  await vi.waitFor(() =>
    expect(api.get).toHaveBeenCalledWith('/api/task_plugin_options')
  )
  expect(await endpointOptions()).toEqual([
    'Auto detect (default)',
    'OpenAI Responses (/v1/responses)',
    'Anthropic (/v1/messages)',
  ])
})

test('manual and batch tests use Auto by default and preserve key index zero when selected by remark', async () => {
  const row = channel(1)
  row.channel_info = {
    ...row.channel_info,
    is_multi_key: true,
    multi_key_size: 3,
    multi_key_remark: { 0: 'Primary', 1: 'Stopped' },
    multi_key_status_list: { 1: 2 },
  }
  const get = vi
    .mocked(api.get)
    .mockResolvedValue({ data: { success: true, time: 1 } })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={row} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: 'Test Connection' })
  )
  expect(get).toHaveBeenCalledWith(
    '/api/channel/test/9',
    expect.objectContaining({ params: { model: 'model-a' } })
  )
  const select = screen.getByRole('combobox', { name: 'API Key' })
  await user.click(select)
  expect(
    screen.queryByRole('option', { name: /Stopped/ })
  ).not.toBeInTheDocument()
  expect(screen.getByRole('option', { name: /#3/ })).toBeVisible()
  await user.click(screen.getByRole('option', { name: /Primary/ }))
  await user.click(screen.getByRole('button', { name: 'Test all 1 models' }))
  await vi.waitFor(() =>
    expect(get).toHaveBeenCalledWith(
      '/api/channel/test/9',
      expect.objectContaining({ params: { model: 'model-a', key_index: 0 } })
    )
  )
})

test.each([
  { label: 'Codex mode', value: 'codex' },
  { label: 'Anthropic mode', value: 'anthropic' },
])(
  'selecting $label sends its test mode to the API',
  async ({ label, value }) => {
    const get = vi
      .mocked(api.get)
      .mockResolvedValue({ data: { success: true, time: 1 } })
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog channel={channel(1)} />
        </ChannelsProvider>
      </QueryClientProvider>
    )

    await user.click(await screen.findByRole('combobox', { name: 'Test Mode' }))
    await user.click(await screen.findByRole('option', { name: label }))
    await user.click(
      await screen.findByRole('button', { name: 'Test Connection' })
    )

    await vi.waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        '/api/channel/test/9',
        expect.objectContaining({
          params: { model: 'model-a', test_mode: value },
        })
      )
    )
  }
)

test('locks the selected prompt during a batch and resets it for embeddings', async () => {
  let finish!: () => void
  const pending = new Promise<void>((resolve) => {
    finish = resolve
  })
  const get = vi.mocked(api.get).mockImplementation(async () => {
    await pending
    return { data: { success: true, time: 1 } }
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channel(1)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const mode = await screen.findByRole('combobox', { name: 'Test Mode' })
  await user.click(mode)
  await user.click(await screen.findByRole('option', { name: 'Codex mode' }))
  await user.click(screen.getByRole('button', { name: 'Test all 1 models' }))
  expect(get).toHaveBeenCalledWith(
    '/api/channel/test/9',
    expect.objectContaining({
      params: { model: 'model-a', test_mode: 'codex' },
    })
  )
  expect(mode).toBeDisabled()
  finish()
  await vi.waitFor(() => expect(mode).toBeEnabled())
  await user.click(screen.getByRole('combobox', { name: 'Endpoint Type' }))
  await user.click(await screen.findByRole('option', { name: /Embeddings/ }))
  expect(mode).toBeDisabled()
  expect(mode).toHaveValue('Default mode')
  expect(screen.getByText('Not tested')).toBeVisible()
})

test('runs a fingerprint check directly without marking a model as connectivity-tested', async () => {
  const get = vi.mocked(api.get).mockResolvedValue({
    data: {
      success: true,
      fingerprint: {
        candidate: 'GPT-4.1',
        probability: 0.84,
        reasoning_accuracy: 0.6,
        samples: [[109, 42, 301]],
        analysis: {
          used_outputs: 3,
          results: [
            { model: 'gpt-4.1', display_name: 'GPT-4.1', probability: 0.84 },
            {
              model: 'other',
              display_name: 'Second candidate',
              probability: 0.12,
            },
          ],
        },
        quiz_answers: [5, 2, 30, 1, 1],
      },
    },
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channel(1)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  await user.click(
    await screen.findByRole('button', { name: 'Test fingerprint' })
  )
  expect(get).toHaveBeenCalledExactlyOnceWith(
    '/api/channel/test/9',
    expect.objectContaining({
      params: {
        model: 'model-a',
        fingerprint: true,
        stream: true,
        parallel: true,
        strict: false,
        tokenizer: false,
        image: false,
        websocket: false,
      },
    })
  )
  const details = within(
    await screen.findByRole('dialog', { name: 'Fingerprint details' })
  )
  expect(details.getByText('Detected as GPT-4.1')).toBeVisible()
  expect(details.getByText('84.00%')).toBeVisible()
  expect(details.getByText('60.00%')).toBeVisible()
  expect(details.getByText('Second candidate')).toBeVisible()
  await user.click(details.getByRole('button', { name: 'Returned data' }))
  const data = details.getByText(/109,\s*42,\s*301/)
  expect(data).toBeVisible()
  expect(JSON.parse(data.textContent ?? '')).toMatchObject({
    samples: [[109, 42, 301]],
    candidate: 'GPT-4.1',
    quiz_answers: [5, 2, 30, 1, 1],
  })
  await user.keyboard('{Escape}')
  expect(await screen.findByText('Not tested')).toBeVisible()
  await user.click(await screen.findByRole('button', { name: /GPT-4.1/ }))
  expect(
    await screen.findByRole('dialog', { name: 'Fingerprint details' })
  ).toBeVisible()
  expect(screen.getByText('Second candidate')).toBeVisible()
  expect(get).toHaveBeenCalledTimes(1)
})

test('fingerprint controls are independent of connection settings and require channel support for WebSocket', async () => {
  const user = userEvent.setup()
  const get = vi.mocked(api.get).mockResolvedValue({
    data: {
      success: true,
      fingerprint: {
        candidate: 'Partial candidate',
        analysis: { decision: 'partial', used_outputs: 2 },
      },
    },
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog
          channel={channel(1, '{"responses_websocket_enabled":true}')}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: 'Fingerprint settings' })
  )
  for (const label of ['Prefer streaming', 'Parallel requests']) {
    expect(screen.getByRole('switch', { name: label })).toBeChecked()
  }
  for (const label of [
    'Use Responses WebSocket',
    'Strict mode',
    'Tokenizer probe',
    'Image mode',
  ]) {
    const toggle = screen.getByRole('switch', { name: label })
    expect(toggle).not.toBeChecked()
    await user.click(toggle)
  }
  await user.click(screen.getByRole('switch', { name: 'Parallel requests' }))
  await user.click(screen.getByRole('button', { name: 'Test fingerprint' }))
  expect(get).toHaveBeenCalledWith(
    '/api/channel/test/9',
    expect.objectContaining({
      params: {
        model: 'model-a',
        fingerprint: true,
        websocket: true,
        stream: true,
        parallel: false,
        strict: true,
        image: true,
        tokenizer: true,
      },
    })
  )
  expect(await screen.findByText('Detected as Partial candidate')).toBeVisible()
  expect(screen.queryByText(/NaN/)).toBeNull()
})

test('a failed fingerprint check never puts the model in the delete-failed list', async () => {
  vi.mocked(api.get).mockResolvedValue({
    data: { success: false, message: 'Not enough valid samples' },
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channel(1)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: 'Fingerprint settings' })
  )
  expect(
    screen.getByRole('switch', { name: 'Use Responses WebSocket' })
  ).toHaveAttribute('aria-disabled', 'true')
  await user.click(
    await screen.findByRole('button', { name: 'Test fingerprint' })
  )
  expect(await screen.findByText('Not enough valid samples')).toBeVisible()
  await user.keyboard('{Escape}')
  expect(await screen.findByText('Not tested')).toBeVisible()
  expect(screen.queryByRole('button', { name: /Delete failed/ })).toBeNull()
})

test('fingerprint sampling uses the selected endpoint and key and cancels when closed', async () => {
  const row = channel(1)
  row.channel_info = {
    ...row.channel_info,
    is_multi_key: true,
    multi_key_size: 2,
    multi_key_remark: { 0: 'Primary' },
  }
  const get = vi.mocked(api.get).mockImplementation(
    (_url, config) =>
      new Promise((_resolve, reject) => {
        config?.signal?.addEventListener?.('abort', () =>
          reject(new Error('cancelled'))
        )
      })
  )
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={row} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await user.click(await screen.findByRole('combobox', { name: 'API Key' }))
  await user.click(await screen.findByRole('option', { name: /Primary/ }))
  const endpoint = screen.getByRole('combobox', { name: 'Endpoint Type' })
  await user.click(endpoint)
  await user.click(await screen.findByRole('option', { name: /Embeddings/ }))
  expect(
    screen.getByRole('button', { name: 'Test fingerprint' })
  ).toBeDisabled()
  await user.click(endpoint)
  await user.click(
    await screen.findByRole('option', { name: /OpenAI Responses/ })
  )
  await user.click(screen.getByRole('button', { name: 'Test fingerprint' }))
  expect(await screen.findByText('Testing...')).toBeVisible()
  const config = get.mock.calls[0][1]
  expect(config?.params).toEqual({
    model: 'model-a',
    endpoint_type: 'openai-response',
    key_index: 0,
    fingerprint: true,
    websocket: false,
    stream: true,
    parallel: true,
    strict: false,
    tokenizer: false,
    image: false,
  })
  expect(config?.signal?.aborted).toBe(false)
  await user.keyboard('{Escape}')
  expect(config?.signal?.aborted).toBe(true)
  expect(
    await screen.findByRole('button', { name: 'Test fingerprint' })
  ).toBeEnabled()
})

test('a built-in channel offers every endpoint', async () => {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channel(1)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  const options = await endpointOptions()
  expect(options).toHaveLength(9)
  expect(options).toContain('OpenAI (/v1/chat/completions)')
  expect(api.get).not.toHaveBeenCalledWith('/api/task_plugin_options')
})
