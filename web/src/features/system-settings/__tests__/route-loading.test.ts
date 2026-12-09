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

import { Route as AuthSectionRoute } from '@/routes/_authenticated/system-settings/auth/$section'
import { Route as AuthIndexRoute } from '@/routes/_authenticated/system-settings/auth/index'
import { Route as BillingSectionRoute } from '@/routes/_authenticated/system-settings/billing/$section'
import { Route as BillingIndexRoute } from '@/routes/_authenticated/system-settings/billing/index'
import { Route as ContentSectionRoute } from '@/routes/_authenticated/system-settings/content/$section'
import { Route as ContentIndexRoute } from '@/routes/_authenticated/system-settings/content/index'
import { Route as ModelsSectionRoute } from '@/routes/_authenticated/system-settings/models/$section'
import { Route as ModelsIndexRoute } from '@/routes/_authenticated/system-settings/models/index'
import { Route as OperationsSectionRoute } from '@/routes/_authenticated/system-settings/operations/$section'
import { Route as OperationsIndexRoute } from '@/routes/_authenticated/system-settings/operations/index'
import { Route as PolicySectionRoute } from '@/routes/_authenticated/system-settings/request-policies/$section'
import { Route as SecuritySectionRoute } from '@/routes/_authenticated/system-settings/security/$section'
import { Route as SecurityIndexRoute } from '@/routes/_authenticated/system-settings/security/index'
import { Route as SiteSectionRoute } from '@/routes/_authenticated/system-settings/site/$section'
import { Route as SiteIndexRoute } from '@/routes/_authenticated/system-settings/site/index'

const settingsRoutes = [
  ['auth', 'basic-auth', AuthIndexRoute, AuthSectionRoute],
  ['billing', 'quota', BillingIndexRoute, BillingSectionRoute],
  ['content', 'dashboard', ContentIndexRoute, ContentSectionRoute],
  ['models', 'global', ModelsIndexRoute, ModelsSectionRoute],
  ['operations', 'behavior', OperationsIndexRoute, OperationsSectionRoute],
  ['security', 'rate-limit', SecurityIndexRoute, SecuritySectionRoute],
  ['site', 'system-info', SiteIndexRoute, SiteSectionRoute],
] as const

test.each(settingsRoutes)(
  '%s loads its registry before resolving default and invalid sections',
  async (category, defaultSection, indexRoute, sectionRoute) => {
    const loadIndex = indexRoute.options.beforeLoad as () => Promise<void>
    const loadSection = sectionRoute.options.beforeLoad as (context: {
      params: { section: string }
    }) => Promise<void>
    const expectedRedirect = {
      options: {
        to: `/system-settings/${category}/$section`,
        params: { section: defaultSection },
      },
    }
    await expect(loadIndex()).rejects.toMatchObject(expectedRedirect)
    await expect(
      loadSection({ params: { section: 'invalid' } })
    ).rejects.toMatchObject(expectedRedirect)
    await expect(
      loadSection({ params: { section: defaultSection } })
    ).resolves.toBeUndefined()
  }
)

test('request policies accepts valid sections and preserves legacy redirects', async () => {
  const loadSection = PolicySectionRoute.options.beforeLoad as (context: {
    params: { section: string }
  }) => Promise<void>

  for (const section of ['routing', 'health']) {
    await expect(loadSection({ params: { section } })).resolves.toBeUndefined()
  }
  await expect(
    loadSection({ params: { section: 'invalid' } })
  ).rejects.toMatchObject({
    options: {
      to: '/system-settings/request-policies/$section',
      params: { section: 'routing' },
      replace: true,
    },
  })
  await expect(
    loadSection({ params: { section: 'filtering' } })
  ).rejects.toMatchObject({
    options: { to: '/request-processing', replace: true },
  })
})
