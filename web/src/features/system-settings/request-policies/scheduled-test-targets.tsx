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
import { useId } from 'react'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { MultiSelect } from '@/components/multi-select'
import { Label } from '@/components/ui/label'
import { getChannels } from '@/features/channels/api'
import { CHANNEL_STATUS } from '@/features/channels/constants'
import { parseModelsList } from '@/features/channels/lib/channel-utils'
import type { Channel } from '@/features/channels/types'
import { requireServerSuccess } from '@/lib/server-error-message'

import { safeJsonParse } from '../utils/json-parser'

const targetsSchema = z.array(
  z.object({
    channel_id: z.number().int().positive(),
    models: z.array(z.string()),
  })
)

export function ScheduledTestTargets(props: {
  value: string
  onChange: (value: string) => void
  fingerprint?: boolean
}) {
  const { t } = useTranslation()
  const id = useId()
  const channels = useQuery({
    queryKey: ['channels', 'scheduled-test-targets'],
    queryFn: async () => {
      const items: Channel[] = []
      for (let p = 1; ; p++) {
        const { data } = requireServerSuccess(
          await getChannels({ p, page_size: 100, id_sort: true })
        )
        if (!data?.items.length) break
        items.push(...data.items)
        if (items.length >= data.total) break
      }
      return items
    },
    staleTime: 60_000,
  })
  if (channels.isLoading) return <LoadingState />
  if (channels.isError) {
    return <ErrorState onRetry={() => void channels.refetch()} />
  }
  const parsed = targetsSchema.safeParse(safeJsonParse(props.value))
  if (!parsed.success) return <ErrorState title={t('Invalid parameters')} />
  const targets = parsed.data
  const available = (channels.data ?? []).filter(
    (channel) =>
      channel.status === CHANNEL_STATUS.ENABLED ||
      (!props.fingerprint && channel.status === CHANNEL_STATUS.AUTO_DISABLED)
  )
  const byId = new Map(available.map((channel) => [channel.id, channel]))
  return (
    <div className='flex min-w-0 flex-col gap-3 pb-2'>
      <Label htmlFor={id}>{t('Test channels')}</Label>
      <MultiSelect
        id={id}
        placeholder={t('Test channels')}
        options={available.map((ch) => ({
          value: String(ch.id),
          label: `${ch.name} (#${ch.id})`,
        }))}
        selected={targets.map((target) => String(target.channel_id))}
        onChange={(ids) =>
          props.onChange(
            JSON.stringify(
              ids.map(
                (value) =>
                  targets.find(
                    (target) => target.channel_id === Number(value)
                  ) ?? { channel_id: Number(value), models: [] }
              )
            )
          )
        }
      />
      <p className='text-muted-foreground text-sm'>
        {targets.length === 0
          ? t('No channels selected. Scheduled checks will not run.')
          : t(
              'Leave models empty to test only the default model for that channel.'
            )}
      </p>
      {targets.map((target) => {
        const channel = byId.get(target.channel_id)
        const inputId = `${id}-${target.channel_id}`
        const models = parseModelsList(channel?.models ?? '')
        return (
          <div
            key={target.channel_id}
            className='grid min-w-0 gap-2 sm:grid-cols-[minmax(0,1fr)_minmax(0,3fr)] sm:items-center'
          >
            <Label htmlFor={inputId} className='min-w-0 wrap-anywhere'>
              {channel?.name ?? t('Unavailable')} (#{target.channel_id})
            </Label>
            <MultiSelect
              id={inputId}
              placeholder={t('Models for {{channel}}', {
                channel: channel?.name ?? `#${target.channel_id}`,
              })}
              options={models.map((name) => ({ value: name, label: name }))}
              selected={target.models}
              disabled={!channel}
              onChange={(names) =>
                props.onChange(
                  JSON.stringify(
                    targets.map((item) =>
                      item === target ? { ...item, models: names } : item
                    )
                  )
                )
              }
            />
          </div>
        )
      })}
    </div>
  )
}
