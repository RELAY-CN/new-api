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
import { VChart } from '@visactor/react-vchart'
import { Brain, Fingerprint } from 'lucide-react'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import {
  StaticDataTable,
  staticDataTableClassNames as tableStyles,
} from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { GroupBadge } from '@/components/group-badge'
import { LoadingState } from '@/components/loading-state'
import { useModelPerfMetrics } from '@/features/performance-metrics/api'
import {
  formatTokenizerDelta,
  formatUptimePct,
} from '@/features/performance-metrics/lib/format'
import type { FingerprintGroupMetric } from '@/features/performance-metrics/types'
import { formatTimestamp } from '@/lib/format'
import { useChartTheme } from '@/lib/use-chart-theme'
import { VCHART_OPTION } from '@/lib/vchart'

import type { PricingModel } from '../types'

function isRatio(value: unknown): value is number {
  return typeof value === 'number' && value >= 0 && value <= 1
}

function FingerprintGroupChart(props: {
  groups: FingerprintGroupMetric[]
  field: 'probability' | 'reasoning_accuracy'
}) {
  const { t } = useTranslation()
  const { resolvedTheme, themeReady } = useChartTheme()
  const reasoning = props.field === 'reasoning_accuracy'
  const Icon = reasoning ? Brain : Fingerprint
  const title = reasoning
    ? t('Reasoning accuracy')
    : t('Fingerprint confidence')
  const spec = useMemo(() => {
    const values = props.groups.flatMap((group) => {
      const ratio = group[props.field]
      return isRatio(ratio)
        ? [{ group: group.group, [props.field]: ratio * 100 }]
        : []
    })
    if (!values.length) return null
    return {
      type: 'bar' as const,
      direction: 'horizontal' as const,
      animation: false,
      barMaxWidth: 32,
      data: [{ id: reasoning ? 'reasoning' : 'fingerprint', values }],
      xField: props.field,
      yField: 'group',
      theme: resolvedTheme === 'dark' ? 'dark' : 'light',
      background: 'transparent',
      label: {
        visible: true,
        position: 'right',
        style: {
          fontSize: 11,
          fill: resolvedTheme === 'dark' ? '#e2e8f0' : '#334155',
        },
        formatMethod: (value: string) => formatUptimePct(Number(value)),
      },
      axes: [
        {
          orient: 'left',
          label: { style: { fontSize: 11 }, autoLimit: true },
          tick: { visible: false },
        },
        {
          orient: 'bottom',
          min: 0,
          max: 100,
          label: {
            formatMethod: (value: number | string) => `${value}%`,
            style: { fontSize: 10 },
          },
          grid: {
            visible: true,
            style: { lineDash: [3, 3] },
          },
        },
      ],
      tooltip: {
        mark: {
          title: { value: (row: { group: string }) => row.group },
          content: [
            {
              key: title,
              value: (row: Record<string, number>) =>
                formatUptimePct(row[props.field]),
            },
          ],
        },
      },
    }
  }, [props.field, props.groups, reasoning, resolvedTheme, title])
  if (!spec) return null

  return (
    <section className='bg-card/60 flex min-w-0 flex-1 flex-col gap-2 rounded-xl border p-4'>
      <h2 className='flex items-center gap-2 text-sm font-semibold'>
        <Icon className='text-muted-foreground size-4' aria-hidden />
        {title}
      </h2>
      <p className='text-muted-foreground text-xs'>
        {reasoning
          ? t('Percentage of correct answers on five reasoning questions.')
          : t(
              'Fingerprint confidence is calibrated within the reference model bank.'
            )}
      </p>
      <div
        role='img'
        className='mt-auto h-48 sm:h-56'
        aria-label={
          reasoning
            ? t('Reasoning accuracy by group')
            : t('Reference-bank probability by group')
        }
      >
        {themeReady && (
          <VChart key={resolvedTheme} spec={spec} option={VCHART_OPTION} />
        )}
      </div>
    </section>
  )
}

export function ModelDetailsFingerprint(props: { model: PricingModel }) {
  const { t } = useTranslation()
  const metricsQuery = useModelPerfMetrics(props.model.model_name)
  const fingerprint = metricsQuery.data?.data.fingerprint
  const groups = useMemo(
    () =>
      fingerprint?.groups?.filter(
        (row) =>
          row.group?.trim() && row.candidate?.trim() && isRatio(row.probability)
      ) ?? [],
    [fingerprint]
  )
  if (metricsQuery.isLoading) {
    return <LoadingState className='rounded-lg border' />
  }
  if (metricsQuery.isError) {
    return (
      <ErrorState
        className='rounded-lg border'
        onRetry={() => void metricsQuery.refetch()}
      />
    )
  }
  if (groups.length === 0) {
    return (
      <EmptyState
        bordered
        icon={Fingerprint}
        title={t('No fingerprint data is available for this model.')}
      />
    )
  }

  return (
    <div className='flex flex-col gap-4'>
      <div className='flex flex-col gap-3 @2xl/details:flex-row'>
        <FingerprintGroupChart groups={groups} field='probability' />
        <FingerprintGroupChart groups={groups} field='reasoning_accuracy' />
      </div>
      <section className='flex flex-col gap-2'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <h2 className='text-sm font-semibold'>{t('Fingerprint result')}</h2>
          {fingerprint?.updated_at ? (
            <p className='text-muted-foreground text-xs tabular-nums'>
              {t('Last updated')} {formatTimestamp(fingerprint.updated_at)}
            </p>
          ) : null}
        </div>
        <StaticDataTable
          className='rounded-lg'
          tableClassName='text-sm [&_th]:whitespace-normal @max-2xl/details:[&_thead]:sr-only'
          headerRowClassName={tableStyles.compactHeaderRow}
          data={groups}
          getRowKey={(group) => group.group}
          getRowClassName={() =>
            '@max-2xl/details:grid @max-2xl/details:grid-cols-2 @max-2xl/details:px-1'
          }
          columns={[
            {
              id: 'group',
              header: t('Group'),
              className: tableStyles.compactHeaderCell,
              cellClassName: tableStyles.compactCell,
              cell: (group) => <GroupBadge group={group.group} size='sm' />,
            },
            {
              id: 'candidate',
              header: t('Top candidate'),
              className: tableStyles.compactHeaderCell,
              cellClassName: tableStyles.compactCell,
              cell: (group) => (
                <span className='block wrap-anywhere whitespace-normal @max-2xl/details:text-right'>
                  {group.candidate}
                  {group.tokenizer && (
                    <span className='text-muted-foreground mt-1 block text-xs'>
                      {formatTokenizerDelta(t, group.tokenizer)}
                    </span>
                  )}
                </span>
              ),
            },
            ...(
              [
                ['probability', t('Reference-bank probability')],
                ['reasoning_accuracy', t('Reasoning accuracy')],
              ] as const
            ).map(([field, label]) => ({
              id: field,
              header: label,
              className: tableStyles.compactHeaderCellRight,
              cellClassName:
                '@max-2xl/details:col-span-2 @max-2xl/details:pt-0',
              cell: (group: FingerprintGroupMetric) => {
                const ratio = group[field]
                return (
                  <div className='flex items-center justify-between gap-2 @2xl/details:justify-end'>
                    <span
                      aria-hidden
                      className='text-muted-foreground text-xs whitespace-normal @2xl/details:hidden'
                    >
                      {label}
                    </span>
                    <span className='font-mono'>
                      {isRatio(ratio) ? formatUptimePct(ratio * 100) : '—'}
                    </span>
                  </div>
                )
              },
            })),
          ]}
        />
      </section>
    </div>
  )
}
