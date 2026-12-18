import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { ConcurrencySection } from '../concurrency-section'

let maximum = 5
let reservation = 2

beforeEach(() => {
  maximum = 5
  reservation = 2
  vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    if (url === '/api/concurrency/status') {
      return { data: { success: true, data: { active: 1, capacity: 10 } } }
    }
    if (url === '/api/user/concurrency') {
      return {
        data: {
          success: true,
          data: { 1: { current_concurrency: 1, max_concurrency: maximum } },
        },
      }
    }
    const items = [
      {
        id: 1,
        username: 'alice',
        max_concurrency: maximum,
        reserved_concurrency: reservation,
      },
      { id: 2, username: 'bob', max_concurrency: 8, reserved_concurrency: 1 },
    ].filter((row) => {
      const params = config?.params
      const keyword =
        typeof params === 'object' &&
        params !== null &&
        'keyword' in params &&
        typeof params.keyword === 'string'
          ? params.keyword
          : ''
      return row.username.includes(keyword)
    })
    return { data: { success: true, data: { total: items.length, items } } }
  })
  vi.spyOn(api, 'put').mockResolvedValue({ data: { success: true } })
})

function renderSettings() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  const view = (capacity: number) => (
    <QueryClientProvider client={client}>
      <ConcurrencySection
        defaultValues={{ 'concurrency_setting.global_capacity': capacity }}
      />
    </QueryClientProvider>
  )
  return { ...render(view(10)), view, client }
}

test('capacity stays editable when parent renders with unchanged saved values', async () => {
  const { rerender, view } = renderSettings()
  expect(await screen.findByText('1 / 5')).toBeInTheDocument()
  const capacity = await screen.findByRole('spinbutton', {
    name: 'Global capacity',
  })
  fireEvent.change(capacity, { target: { value: '12' } })
  rerender(view(10))
  expect(capacity).toHaveValue(12)
  rerender(view(15))
  expect(capacity).toHaveValue(15)
  rerender(view(10))
  expect(capacity).toHaveValue(10)
})

test('saving a reservation clears its draft so later server changes are visible', async () => {
  const user = userEvent.setup()
  const { client } = renderSettings()
  const input = await screen.findByRole('spinbutton', {
    name: 'Reserved concurrency alice',
  })
  fireEvent.change(input, { target: { value: '3' } })
  reservation = 3
  await user.click(
    within(screen.getByRole('row', { name: /alice/ })).getByRole('button', {
      name: 'Save',
    })
  )
  await waitFor(() =>
    expect(api.put).toHaveBeenCalledWith('/api/concurrency/users/1', {
      reserved_concurrency: 3,
    })
  )
  await waitFor(() =>
    expect(
      screen.getByRole('spinbutton', { name: 'Reserved concurrency alice' })
    ).not.toBeDisabled()
  )
  reservation = 4
  await client.invalidateQueries({ queryKey: ['concurrency-users'] })
  await waitFor(() =>
    expect(
      screen.getByRole('spinbutton', { name: 'Reserved concurrency alice' })
    ).toHaveValue(4)
  )
})

test('search retains focus while the user list refreshes', async () => {
  const user = userEvent.setup()
  renderSettings()
  const input = await screen.findByRole('textbox', { name: 'Search users' })
  await user.type(input, 'alice')
  expect(input).toHaveFocus()
  expect(input).toHaveValue('alice')
})

test('fractional reservations cannot be submitted', async () => {
  renderSettings()
  const input = await screen.findByRole('spinbutton', {
    name: 'Reserved concurrency alice',
  })
  fireEvent.change(input, { target: { value: '1.5' } })
  expect(input).toHaveAttribute('aria-invalid', 'true')
  expect(
    within(screen.getByRole('row', { name: /alice/ })).getByRole('button', {
      name: 'Save',
    })
  ).toBeDisabled()
  expect(api.put).not.toHaveBeenCalled()
})

test('saving only the maximum accepts zero and refreshes live concurrency', async () => {
  const user = userEvent.setup()
  renderSettings()
  expect(await screen.findByText('1 / 5')).toBeInTheDocument()
  const row = within(screen.getByRole('row', { name: /alice/ }))
  const input = row.getByRole('spinbutton', {
    name: 'Maximum concurrency alice',
  })
  const save = row.getByRole('button', { name: 'Save' })
  expect(input).toHaveValue(5)
  expect(save).toBeDisabled()
  for (const value of ['', '-1', '1.5', '9007199254740992', '1']) {
    fireEvent.change(input, { target: { value } })
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(save).toBeDisabled()
  }
  await user.clear(input)
  await user.type(input, '0')
  maximum = 0
  await user.click(save)
  expect(api.put).toHaveBeenCalledExactlyOnceWith('/api/concurrency/users/1', {
    max_concurrency: 0,
  })
  expect(await screen.findByText('1 / Unlimited')).toBeInTheDocument()
  expect(
    row.getByRole('spinbutton', { name: 'Reserved concurrency alice' })
  ).toHaveValue(2)
})

test('a row can lower both values together without saving another user’s draft', async () => {
  const user = userEvent.setup()
  renderSettings()
  const row = within(await screen.findByRole('row', { name: /alice/ }))
  const other = screen.getByRole('spinbutton', {
    name: 'Maximum concurrency bob',
  })
  fireEvent.change(other, { target: { value: '7' } })
  fireEvent.change(row.getByRole('spinbutton', { name: /Maximum/ }), {
    target: { value: '1' },
  })
  fireEvent.change(row.getByRole('spinbutton', { name: /Reserved/ }), {
    target: { value: '0' },
  })
  await user.click(row.getByRole('button', { name: 'Save' }))
  expect(api.put).toHaveBeenCalledExactlyOnceWith('/api/concurrency/users/1', {
    max_concurrency: 1,
    reserved_concurrency: 0,
  })
  await waitFor(() => expect(other).toBeEnabled())
  expect(other).toHaveValue(7)
})

test('batch edit skips blank fields and retains unrelated drafts on selected rows', async () => {
  const user = userEvent.setup()
  renderSettings()
  const edit = await screen.findByRole('button', { name: /Batch Edit/ })
  expect(edit).toBeDisabled()
  const reserved = screen.getByRole('spinbutton', {
    name: 'Reserved concurrency alice',
  })
  fireEvent.change(reserved, { target: { value: '3' } })
  await user.click(screen.getByRole('checkbox', { name: 'Select all' }))
  await user.click(edit)
  const dialog = within(await screen.findByRole('alertdialog'))
  const submit = dialog.getByRole('button', { name: 'Save changes' })
  const input = dialog.getByRole('spinbutton', { name: 'Maximum concurrency' })
  expect(submit).toBeDisabled()
  fireEvent.change(input, { target: { value: '1.5' } })
  expect(input).toHaveAttribute('aria-invalid', 'true')
  expect(submit).toBeDisabled()
  fireEvent.change(input, { target: { value: '0' } })
  await user.click(submit)
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(api.put).toHaveBeenCalledTimes(2)
  for (const id of [1, 2]) {
    expect(api.put).toHaveBeenCalledWith(`/api/concurrency/users/${id}`, {
      max_concurrency: 0,
    })
  }
  expect(reserved).toHaveValue(3)
  expect(edit).toBeDisabled()
})

test('a batch failure identifies the user and retries only the failed changes', async () => {
  const user = userEvent.setup()
  renderSettings()
  vi.mocked(api.put)
    .mockResolvedValueOnce({ data: { success: true } })
    .mockResolvedValueOnce({
      data: { success: false, message: 'Capacity exceeded' },
    })
  await user.click(await screen.findByRole('checkbox', { name: 'Select all' }))
  await user.click(screen.getByRole('button', { name: /Batch Edit/ }))
  const dialog = within(await screen.findByRole('alertdialog'))
  await user.type(
    dialog.getByRole('spinbutton', { name: 'Maximum concurrency' }),
    '6'
  )
  await user.type(
    dialog.getByRole('spinbutton', { name: 'Reserved concurrency' }),
    '3'
  )
  await user.click(dialog.getByRole('button', { name: 'Save changes' }))
  const failure = await dialog.findByRole('alert')
  expect(failure).toHaveTextContent('bob')
  expect(failure).toHaveTextContent('Capacity exceeded')
  expect(api.put).toHaveBeenCalledTimes(2)
  vi.mocked(api.put).mockClear()
  await user.click(dialog.getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(api.put).toHaveBeenCalledExactlyOnceWith('/api/concurrency/users/2', {
    max_concurrency: 6,
    reserved_concurrency: 3,
  })
})

test('search clears the selection before a batch can target hidden users', async () => {
  const user = userEvent.setup()
  renderSettings()
  const checkbox = await screen.findByRole('checkbox', { name: /alice/ })
  checkbox.focus()
  await user.keyboard(' ')
  expect(checkbox).toBeChecked()
  expect(
    screen.getByRole('checkbox', { name: 'Select all' })
  ).toBePartiallyChecked()
  const edit = screen.getByRole('button', { name: /Batch Edit/ })
  expect(edit).toBeEnabled()
  await user.type(screen.getByRole('textbox', { name: 'Search users' }), 'bob')
  await waitFor(() =>
    expect(screen.queryByRole('row', { name: /alice/ })).toBeNull()
  )
  expect(edit).toBeDisabled()
  expect(screen.getByRole('checkbox', { name: /bob/ })).not.toBeChecked()
})
