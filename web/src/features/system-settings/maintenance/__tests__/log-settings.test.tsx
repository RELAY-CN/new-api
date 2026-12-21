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
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { LogSettingsSection } from '../log-settings-section'

function Fixture() {
  const [container, setContainer] = useState<HTMLDivElement | null>(null)
  return (
    <>
      <div ref={setContainer} />
      <SettingsPageProvider actionsContainer={container}>
        <LogSettingsSection
          defaultValues={{
            LogConsumeEnabled: true,
            'log_setting.user_export_enabled': true,
            'log_setting.max_range_days': 30,
            'system_task_setting.retention_days': 30,
          }}
        />
      </SettingsPageProvider>
    </>
  )
}

async function renderSettings() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <Fixture />
    </QueryClientProvider>
  )
  return screen.findByRole('spinbutton', {
    name: 'Longest log time range (days)',
  })
}

beforeEach(() => {
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data:
        url === '/api/performance/logs'
          ? { enabled: true, log_dir: '/var/log/new-api', file_count: 3 }
          : null,
    },
  }))
  vi.spyOn(api, 'put').mockResolvedValue({ data: { success: true } })
})

test('the page shows the log modules in order, each with its own controls', async () => {
  await renderSettings()

  expect(
    screen.getAllByRole('heading', { level: 4 }).map((h) => h.textContent)
  ).toEqual([
    'Log recording',
    'Log search and export',
    'System task records',
    'Clean history logs',
    'Server Log Management',
  ])
  const recording = screen.getByRole('group', { name: 'Log recording' })
  expect(within(recording).getAllByRole('switch')).toHaveLength(1)
  expect(
    within(recording).getByRole('switch', { name: 'Record quota usage' })
  ).toBeVisible()
  const search = screen.getByRole('group', { name: 'Log search and export' })
  expect(
    within(search).getByRole('switch', { name: 'Allow users to export logs' })
  ).toBeVisible()
  expect(
    within(search).getByRole('spinbutton', {
      name: 'Longest log time range (days)',
    })
  ).toBeVisible()
  const tasks = screen.getByRole('group', { name: 'System task records' })
  expect(
    within(tasks).getByRole('spinbutton', {
      name: 'Keep finished tasks for (days)',
    })
  ).toHaveValue(30)
  const cleanup = screen.getByRole('group', { name: 'Clean history logs' })
  expect(
    within(cleanup).getByRole('button', { name: 'Clean logs' })
  ).toBeVisible()
  const server = screen.getByRole('group', { name: 'Server Log Management' })
  expect(
    await within(server).findByRole('button', { name: 'Clean Up Log Files' })
  ).toBeVisible()
})

test('confirming a history cleanup starts the task and shows its progress in that module', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        task_id: 'systask_1',
        status: 'running',
        state: { total: 40, processed: 10, progress: 25, remaining: 30 },
      },
    },
  })
  await renderSettings()
  const cleanup = screen.getByRole('group', { name: 'Clean history logs' })

  await user.click(within(cleanup).getByRole('button', { name: 'Clean logs' }))
  await user.click(
    within(await screen.findByRole('alertdialog')).getByRole('button', {
      name: 'Delete logs',
    })
  )

  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/system-task/log-cleanup',
      null,
      { params: { target_timestamp: expect.any(Number) } }
    )
  )
  expect(
    await within(cleanup).findByText('10 of 40 log entries processed.')
  ).toBeVisible()
  expect(
    within(cleanup).getByRole('button', { name: 'Cleaning...' })
  ).toBeDisabled()
})

test('saving sends only the log export settings that changed', async () => {
  const user = userEvent.setup()
  const days = await renderSettings()
  expect(days).toHaveValue(30)

  await user.click(
    screen.getByRole('switch', { name: 'Allow users to export logs' })
  )
  fireEvent.change(days, { target: { value: '90' } })
  await user.click(screen.getByRole('button', { name: 'Save log settings' }))

  await waitFor(() => expect(api.put).toHaveBeenCalledTimes(2))
  expect(api.put).toHaveBeenCalledWith('/api/option/', {
    key: 'log_setting.user_export_enabled',
    value: false,
  })
  expect(api.put).toHaveBeenCalledWith('/api/option/', {
    key: 'log_setting.max_range_days',
    value: 90,
  })
})

test('purging all logs requires confirmation and a dedicated proof, then shows the optimization result', async () => {
  const user = userEvent.setup()
  const scope = 'admin.logs.purge'
  const task = { task_id: 'purge', payload: { purge_all: true } }
  await renderSettings()
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data:
        url === '/api/verify/methods'
          ? {
              scope,
              methods: [{ method: 'password', available: true }],
              oauth_providers: [],
              password_encryption_enabled: false,
            }
          : { ...task, status: 'succeeded' },
    },
  }))
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => ({
    data: {
      success: true,
      data:
        url === '/api/verify'
          ? {
              method: 'password',
              scope,
              proof_token: 'test-proof',
              expires_at: Math.floor(Date.now() / 1000) + 60,
            }
          : { ...task, status: 'pending' },
    },
  }))
  const purge = screen.getByRole('button', { name: 'Delete all database logs' })
  await user.click(purge)
  const dialog = within(await screen.findByRole('alertdialog'))
  expect(
    dialog.getByText(
      /Keeps quota history, 24-hour usage totals, usage rankings and performance metrics/
    )
  ).toBeVisible()
  expect(
    dialog.getByText(
      /Deleted calls no longer count toward token list price totals/
    )
  ).toBeVisible()
  const confirm = dialog.getByRole('button', { name: 'Continue' })
  expect(confirm).toBeDisabled()
  await user.type(dialog.getByRole('textbox'), 'PURGE LOGS')
  await user.click(confirm)
  expect(post).not.toHaveBeenCalled()
  await user.type(
    await screen.findByLabelText('Password', { selector: 'input' }),
    'example'
  )
  await user.click(screen.getByRole('button', { name: 'Verify' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/system-task/log-cleanup',
      { confirmation: 'PURGE LOGS' },
      expect.objectContaining({
        params: { scope: 'all' },
        headers: { 'X-Security-Proof': 'test-proof' },
      })
    )
  )
  expect(purge).toBeDisabled()
  expect(
    await screen.findByText(
      'Logs deleted and database optimized.',
      {},
      { timeout: 3000 }
    )
  ).toBeVisible()
  expect(purge).toBeEnabled()
})

test('a status query failure retries without reporting a successful purge', async () => {
  const task = { task_id: 'purge', payload: { purge_all: true } }
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data:
        url === '/api/system-task/current'
          ? { ...task, status: 'running' }
          : null,
    },
  }))
  await renderSettings()
  await screen.findByText('Cleaning logs and optimizing the database…')
  vi.mocked(api.get)
    .mockRejectedValueOnce(new Error('locked'))
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { ...task, status: 'failed', error: 'VACUUM failed' },
      },
    })
  expect(
    await screen.findByText(
      'Unable to refresh task status. Retrying…',
      {},
      { timeout: 3000 }
    )
  ).toBeVisible()
  expect(
    await screen.findByText('VACUUM failed', {}, { timeout: 3000 })
  ).toBeVisible()
  expect(screen.queryByText('Logs deleted and database optimized.')).toBeNull()
  expect(
    screen.getByRole('button', { name: 'Delete all database logs' })
  ).toBeEnabled()
})

test('a time range under one day shows a field error and is not saved', async () => {
  const user = userEvent.setup()
  const days = await renderSettings()

  fireEvent.change(days, { target: { value: '0' } })
  await user.click(screen.getByRole('button', { name: 'Save log settings' }))

  await waitFor(() => expect(days).toHaveAttribute('aria-invalid', 'true'))
  expect(api.put).not.toHaveBeenCalled()
})

test('the task retention saves whole days and rejects less than one day', async () => {
  const user = userEvent.setup()
  await renderSettings()
  const retention = screen.getByRole('spinbutton', {
    name: 'Keep finished tasks for (days)',
  })
  const save = screen.getByRole('button', { name: 'Save log settings' })

  fireEvent.change(retention, { target: { value: '0' } })
  await user.click(save)
  await waitFor(() => expect(retention).toHaveAttribute('aria-invalid', 'true'))
  expect(api.put).not.toHaveBeenCalled()

  fireEvent.change(retention, { target: { value: '7' } })
  await user.click(save)
  await waitFor(() => expect(api.put).toHaveBeenCalledTimes(1))
  expect(api.put).toHaveBeenCalledWith('/api/option/', {
    key: 'system_task_setting.retention_days',
    value: 7,
  })
})
