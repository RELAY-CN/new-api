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
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { expect, it, vi } from 'vitest'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { GlobalSettingsCard } from '../global-settings-card'

const save = vi.fn()
vi.mock('../../hooks/use-update-option', () => ({
  useUpdateOption: () => ({ mutateAsync: save, isPending: false }),
}))

function Fixture() {
  const [actions, setActions] = useState<HTMLDivElement | null>(null)
  return (
    <SettingsPageProvider actionsContainer={actions}>
      <div ref={setActions} />
      <GlobalSettingsCard
        defaultValues={{
          global: {
            pass_through_request_enabled: false,
            thinking_model_blacklist: '[]',
            chat_completions_to_responses_policy: '{}',
            anthropic_to_openai_enabled: false,
            gemini_to_openai_enabled: false,
            downstream_client_policy: '{"enabled":false}',
          },
          general_setting: {
            ping_interval_enabled: false,
            ping_interval_seconds: 60,
          },
        }}
      />
    </SettingsPageProvider>
  )
}

it('validates the client policy before saving the changed compatibility settings', async () => {
  const user = userEvent.setup()
  render(<Fixture />)
  for (const protocol of ['Anthropic', 'Gemini']) {
    await user.click(screen.getByRole('switch', { name: new RegExp(protocol) }))
  }
  const editor = screen.getByRole('textbox', {
    name: 'Downstream client policy',
  })
  const submit = screen.getByRole('button', { name: 'Save Changes' })
  fireEvent.input(editor, { target: { value: '{' } })
  await user.click(submit)
  expect(await screen.findByText('Invalid JSON format')).toBeVisible()
  expect(save).not.toHaveBeenCalled()

  const policy = '{"enabled":true,"deny":[{"ua_contains":["blocked"]}]}'
  fireEvent.input(editor, { target: { value: policy } })
  await user.click(submit)
  await waitFor(() => expect(save).toHaveBeenCalledTimes(3))
  expect(save).toHaveBeenCalledWith({
    key: 'global.anthropic_to_openai_enabled',
    value: true,
  })
  expect(save).toHaveBeenCalledWith({
    key: 'global.gemini_to_openai_enabled',
    value: true,
  })
  expect(save).toHaveBeenCalledWith({
    key: 'global.downstream_client_policy',
    value: policy,
  })
})
