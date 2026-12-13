import { describe, expect, it } from 'vitest'

import type { User } from '../../types'
import {
  transformFormDataToPayload,
  transformUserToFormDefaults,
  USER_FORM_DEFAULT_VALUES,
  userFormSchema,
} from '../user-form'

describe('user concurrency form field', () => {
  it('accepts unlimited zero and sends limits for create and update', () => {
    const createValues = {
      ...USER_FORM_DEFAULT_VALUES,
      username: 'alice',
      max_concurrency: 0,
    }
    expect(userFormSchema.safeParse(createValues).success).toBe(true)
    expect(transformFormDataToPayload(createValues).max_concurrency).toBe(0)

    const updateValues = { ...createValues, max_concurrency: 6 }
    expect(transformFormDataToPayload(updateValues, 12).max_concurrency).toBe(6)
  })

  it('defaults missing values from existing users to unlimited', () => {
    const user: User = {
      id: 12,
      username: 'legacy-user',
      display_name: 'Legacy user',
      quota: 0,
      used_quota: 0,
      request_count: 0,
      group: 'default',
      status: 1,
      role: 1,
    }

    expect(transformUserToFormDefaults(user).max_concurrency).toBe(0)
  })
})
