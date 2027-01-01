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
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { beforeEach, expect, it, vi } from 'vitest'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { DownstreamClientSection } from '../downstream-client-section'

const save = vi.fn()
vi.mock('../../hooks/use-update-option', () => ({
  useUpdateOption: () => ({ mutateAsync: save, isPending: false }),
}))

function Fixture(props: { policy: string }) {
  const [actions, setActions] = useState<HTMLDivElement | null>(null)
  return (
    <SettingsPageProvider actionsContainer={actions}>
      <div ref={setActions} />
      <DownstreamClientSection
        defaultValues={{
          'global.downstream_client_policy': props.policy,
        }}
      />
    </SettingsPageProvider>
  )
}

beforeEach(() => {
  save.mockReset()
})

it('enables restrictions by default and saves selected whitelist and blacklist clients', async () => {
  const user = userEvent.setup()
  render(<Fixture policy='{"enabled":true}' />)

  expect(
    screen.getByRole('switch', {
      name: 'Enable downstream client restrictions',
    })
  ).toBeChecked()

  const whitelist = within(screen.getByRole('group', { name: 'Whitelist' }))
  const blacklist = within(screen.getByRole('group', { name: 'Blacklist' }))
  await user.click(whitelist.getByRole('checkbox', { name: 'Codex' }))
  await user.click(whitelist.getByRole('checkbox', { name: 'Claude Code' }))
  await user.click(blacklist.getByRole('checkbox', { name: 'OpenCode' }))
  await user.click(blacklist.getByRole('checkbox', { name: 'Magpie' }))
  await user.click(
    screen.getByRole('button', { name: 'Save client restrictions' })
  )

  await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
  const saved = save.mock.calls[0][0] as { key: string; value: string }
  expect(saved.key).toBe('global.downstream_client_policy')
  expect(JSON.parse(saved.value)).toEqual({
    enabled: true,
    allow: [
      { originator: 'codex_cli_rs', ua_contains: ['codex_cli_rs/'] },
      { ua_contains: ['claude-cli/'] },
    ],
    deny: [{ ua_contains: ['opencode/'] }, { ua_contains: ['magpie/'] }],
  })
})

it('keeps disabled policies and existing custom rules when selecting a client', async () => {
  const user = userEvent.setup()
  render(
    <Fixture policy='{"enabled":false,"deny":[{"ua_contains":["custom-agent"]}]}' />
  )

  expect(
    screen.getByRole('switch', {
      name: 'Enable downstream client restrictions',
    })
  ).not.toBeChecked()
  const blacklist = within(screen.getByRole('group', { name: 'Blacklist' }))
  const openCodeCheckbox = blacklist.getByRole('checkbox', { name: 'OpenCode' })
  expect(openCodeCheckbox).toHaveAttribute('aria-disabled', 'true')
  await user.click(openCodeCheckbox)
  expect(openCodeCheckbox).not.toBeChecked()
  await user.click(
    screen.getByRole('switch', {
      name: 'Enable downstream client restrictions',
    })
  )
  await user.click(openCodeCheckbox)
  await user.click(
    screen.getByRole('button', { name: 'Save client restrictions' })
  )

  await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
  const saved = save.mock.calls[0][0] as { value: string }
  expect(JSON.parse(saved.value)).toEqual({
    enabled: true,
    deny: [{ ua_contains: ['custom-agent'] }, { ua_contains: ['opencode/'] }],
  })
})

it('preserves unsaved selections on a rerender with the same settings', async () => {
  const user = userEvent.setup()
  const { rerender } = render(<Fixture policy='{"enabled":true}' />)
  const whitelist = within(screen.getByRole('group', { name: 'Whitelist' }))
  await user.click(whitelist.getByRole('checkbox', { name: 'Pi' }))
  rerender(<Fixture policy='{"enabled":true}' />)
  expect(whitelist.getByRole('checkbox', { name: 'Pi' })).toBeChecked()
})

it('shows a malformed policy and lets the admin repair it without losing rules', async () => {
  const user = userEvent.setup()
  render(
    <Fixture policy='{"enabled":true,"allow":[{}],"deny":[{"originator":"legacy"}]}' />
  )

  expect(screen.getByRole('alert')).toHaveTextContent(
    'Invalid downstream client policy'
  )
  const whitelist = within(screen.getByRole('group', { name: 'Whitelist' }))
  expect(whitelist.getByRole('checkbox', { name: 'Codex' })).toHaveAttribute(
    'aria-disabled',
    'true'
  )
  const submit = screen.getByRole('button', {
    name: 'Save client restrictions',
  })
  expect(submit).toBeDisabled()
  const editor = screen.getByRole('textbox', {
    name: 'Downstream client policy',
  })
  fireEvent.input(editor, {
    target: { value: '{"enabled":true,"allow":[{"ua_contains":[" "]}]}' },
  })
  expect(submit).toBeDisabled()
  fireEvent.input(editor, {
    target: { value: '{"enabled":true,"deny":[{"originator":"legacy"}]}' },
  })
  await user.click(whitelist.getByRole('checkbox', { name: 'Codex' }))
  await user.click(submit)

  await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
  const saved = save.mock.calls[0][0] as { value: string }
  expect(JSON.parse(saved.value)).toEqual({
    enabled: true,
    allow: [{ originator: 'codex_cli_rs', ua_contains: ['codex_cli_rs/'] }],
    deny: [{ originator: 'legacy' }],
  })
})

it('recognizes and removes a composite rule for the same client', async () => {
  const user = userEvent.setup()
  render(
    <Fixture policy='{"enabled":true,"allow":[{"ua_contains":["claude-cli/","windows"]}]}' />
  )

  const whitelist = within(screen.getByRole('group', { name: 'Whitelist' }))
  const claudeCheckbox = whitelist.getByRole('checkbox', {
    name: 'Claude Code',
  })
  expect(claudeCheckbox).toBeChecked()
  await user.click(claudeCheckbox)
  await user.click(
    screen.getByRole('button', { name: 'Save client restrictions' })
  )

  await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
  const saved = save.mock.calls[0][0] as { value: string }
  expect(JSON.parse(saved.value)).toEqual({ enabled: true, allow: [] })
})

it('keeps independent blacklist conditions when unchecking one preset', async () => {
  const user = userEvent.setup()
  render(
    <Fixture policy='{"enabled":true,"deny":[{"originator":"legacy","ua_contains":["Claude-CLI/","opencode/"]}]}' />
  )
  const blacklist = within(screen.getByRole('group', { name: 'Blacklist' }))
  await user.click(blacklist.getByRole('checkbox', { name: 'Claude Code' }))
  expect(blacklist.getByRole('checkbox', { name: 'OpenCode' })).toBeChecked()
  await user.click(
    screen.getByRole('button', { name: 'Save client restrictions' })
  )
  await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
  expect(JSON.parse(save.mock.calls[0][0].value).deny).toEqual([
    { originator: 'legacy', ua_contains: ['opencode/'] },
  ])
})
