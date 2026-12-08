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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  StaticDataTable,
  type StaticDataTableColumn,
} from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { formatNumber } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

type AnalyticsRow = {
  channel_id?: number
  channel_name?: string
  channel_alias?: number
  group?: string
  requests: number
  successful: number
  failed: number
  success_rate: number
  input_tokens: number
  cached_tokens: number
  cache_rate: number
}

export function LogAnalyticsDialog(props: { admin: boolean }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [open, setOpen] = useState(false)
  const [scope, setScope] = useState('self')
  const [dimension, setDimension] = useState('group')
  const [hours, setHours] = useState('24')
  const effectiveScope = props.admin ? 'all' : scope
  const query = useQuery({
    queryKey: ['log-analytics', effectiveScope, dimension, hours],
    enabled: open,
    staleTime: 30_000,
    queryFn: async ({ signal }) => {
      const path = props.admin
        ? '/api/log/analytics'
        : '/api/log/self/analytics'
      const response = await api.get<{
        success: boolean
        data: { total: AnalyticsRow; rows: AnalyticsRow[] }
      }>(path, { params: { scope: effectiveScope, dimension, hours }, signal })
      return requireServerSuccess(response.data).data
    },
  })
  const columns: StaticDataTableColumn<AnalyticsRow>[] = [
    {
      id: 'dimension',
      header: dimension === 'group' ? t('Group') : t('Channel'),
      cell: (row) => {
        if (row === query.data?.total) return t('Total')
        if (dimension === 'group') return row.group || '—'
        if (props.admin) {
          return `${row.channel_name || t('Channel')} #${row.channel_id}`
        }
        return t('Channel {{number}}', { number: row.channel_alias })
      },
    },
    {
      id: 'requests',
      header: t('Requests'),
      cell: (row) => formatNumber(row.requests, locale),
    },
    {
      id: 'successful',
      header: t('Successful'),
      cell: (row) => formatNumber(row.successful, locale),
    },
    {
      id: 'failed',
      header: t('Failed'),
      cell: (row) => formatNumber(row.failed, locale),
    },
    {
      id: 'success_rate',
      header: t('Success rate'),
      cell: (row) => `${formatNumber(row.success_rate, locale)}%`,
    },
    {
      id: 'cache_rate',
      header: t('Cache hit rate'),
      cell: (row) => `${formatNumber(row.cache_rate, locale)}%`,
    },
    {
      id: 'cached_tokens',
      header: t('Cached tokens'),
      cell: (row) => formatNumber(row.cached_tokens, locale),
    },
    {
      id: 'input_tokens',
      header: t('Input tokens'),
      cell: (row) => formatNumber(row.input_tokens, locale),
    },
  ]

  return (
    <Dialog
      open={open}
      onOpenChange={setOpen}
      title={t('Request statistics')}
      description={t(
        'Statistics use retained logs. Disabled logging and in-flight requests may affect results. Channel rows count each request per channel; totals count it once.'
      )}
      contentClassName='sm:max-w-5xl'
      trigger={<Button variant='outline'>{t('Request statistics')}</Button>}
    >
      <div className='flex flex-col gap-4'>
        {!props.admin && (
          <Tabs value={scope} onValueChange={setScope}>
            <TabsList aria-label={t('Scope')}>
              <TabsTrigger value='self'>{t('Only Mine')}</TabsTrigger>
              <TabsTrigger value='available_groups'>
                {t('Available groups')}
              </TabsTrigger>
            </TabsList>
          </Tabs>
        )}
        <div className='flex flex-wrap gap-3'>
          <Tabs value={dimension} onValueChange={setDimension}>
            <TabsList aria-label={t('Dimension')}>
              <TabsTrigger value='group'>{t('Group')}</TabsTrigger>
              <TabsTrigger value='channel'>{t('Channel')}</TabsTrigger>
            </TabsList>
          </Tabs>
          <Tabs value={hours} onValueChange={setHours}>
            <TabsList aria-label={t('Time range')}>
              <TabsTrigger value='1'>{t('1 hour')}</TabsTrigger>
              <TabsTrigger value='24'>{t('24 hours')}</TabsTrigger>
              <TabsTrigger value='168'>{t('7 days')}</TabsTrigger>
            </TabsList>
          </Tabs>
          <Button
            variant='outline'
            disabled={query.isFetching}
            onClick={() => void query.refetch()}
          >
            {t('Refresh')}
          </Button>
        </div>
        <p className='text-muted-foreground text-sm'>
          {t(
            'Cache hit rate is cached input tokens divided by total input tokens. Anonymous channel numbers apply only to this result.'
          )}
        </p>
        {query.isPending && <LoadingState />}
        {query.isError && <ErrorState onRetry={() => void query.refetch()} />}
        {query.data && !query.isError && (
          <StaticDataTable
            columns={columns}
            data={
              query.data.rows.length
                ? [query.data.total, ...query.data.rows]
                : []
            }
            emptyContent={t('No data')}
          />
        )}
      </div>
    </Dialog>
  )
}
