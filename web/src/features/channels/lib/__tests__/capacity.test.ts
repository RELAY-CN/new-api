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
import { expect, test } from 'vitest'

import { channelSchema } from '../../types'
import {
  buildSettingJSON,
  CHANNEL_FORM_DEFAULT_VALUES,
  channelFormSchema,
  transformChannelToFormDefaults,
  transformFormDataToCreatePayload,
  transformFormDataToUpdatePayload,
} from '../channel-form'

test.each([0, 3])('capacity %s survives create, update and reload', (limit) => {
  const channel = channelSchema.parse({
    id: 1,
    name: 'capacity',
    key: '',
    type: 1,
    status: 1,
    created_time: 0,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    setting: JSON.stringify({ max_concurrency: limit }),
  })
  const values = transformChannelToFormDefaults(channel)
  expect(values.max_concurrency).toBe(limit)
  for (const payload of [
    transformFormDataToCreatePayload(values).channel,
    transformFormDataToUpdatePayload(values, channel.id),
  ]) {
    expect(
      transformChannelToFormDefaults({ ...channel, setting: payload.setting })
        .max_concurrency
    ).toBe(limit)
  }
})

test('new channels are unlimited and invalid capacities are rejected', () => {
  expect(
    JSON.parse(buildSettingJSON(CHANNEL_FORM_DEFAULT_VALUES)).max_concurrency
  ).toBeUndefined()
  const valid = {
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'capacity',
    key: 'test',
    models: 'gpt-test',
  }
  expect(
    channelFormSchema.safeParse({ ...valid, max_concurrency: 2 }).success
  ).toBe(true)
  for (const limit of [-1, 0.5]) {
    expect(
      channelFormSchema.safeParse({ ...valid, max_concurrency: limit }).success
    ).toBe(false)
  }
})
