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

import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'

import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import { getChannelRouting } from '../api'
import { channelsQueryKeys } from '../lib/channel-actions'
import { routingShares, type RoutingDraft } from '../lib/channel-routing'
import { useChannels } from './channels-provider'

export function ChannelRoutingPreview({ draft }: { draft: RoutingDraft }) {
  const { t, i18n } = useTranslation()
  const { sensitiveVisible } = useChannels()
  const query = useQuery({
    queryKey: [...channelsQueryKeys.lists(), 'routing'],
    queryFn: getChannelRouting,
    staleTime: 30_000,
  })
  if (query.isError) return <span>{t('Could not load routing preview')}</span>
  if (!query.data) return <span>{t('Loading...')}</span>
  const rows = routingShares(query.data, draft)
  const locale = toIntlLocale(i18n.language)
  const number = (value: number) => formatNumber(value, locale)
  return (
    <div className='space-y-1 text-xs tabular-nums' aria-live='polite'>
      <p className='font-medium'>
        {t('Estimated new session share with all enabled channels available')}
      </p>
      {rows.length === 0 && <span>{t('No active routes')}</span>}
      <div className='max-h-40 space-y-1.5 overflow-y-auto'>
        {rows.map((row) => (
          <div
            key={JSON.stringify([row.id, row.group, row.model])}
            className='flex flex-wrap items-baseline justify-between gap-x-3'
          >
            <span className='break-all'>
              {sensitiveVisible && !('id' in draft) && `#${row.id} · `}
              {sensitiveVisible ? row.group : '••••'} / {row.model}
            </span>
            <span>
              <strong>{number(row.share * 100)}%</strong>
              {' · '}
              {t('Priority {{current}} (highest {{highest}})', {
                current: number(row.priority),
                highest: number(row.highest),
              })}
              {' · '}
              {t('Tier share {{weight}}/{{total}} ({{percent}}%)', {
                weight: number(row.effective),
                total: number(row.total),
                percent: number(row.tierShare * 100),
              })}
            </span>
          </div>
        ))}
      </div>
    </div>
  )
}
