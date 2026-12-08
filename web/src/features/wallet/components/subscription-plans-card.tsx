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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { TitledCard } from '@/components/ui/titled-card'
import {
  getSelfSubscriptionFull,
  updateBillingPreference,
} from '@/features/subscriptions/api'
import { toIntlLocale } from '@/i18n/languages'
import { formatQuota } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

export function SubscriptionPlansCard() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const client = useQueryClient()
  const query = useQuery({
    queryKey: ['wallet', 'subscriptions'],
    queryFn: async () =>
      requireServerSuccess(await getSelfSubscriptionFull()).data,
  })
  const preference = useMutation({
    mutationFn: async (value: string) =>
      requireServerSuccess(await updateBillingPreference(value)),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ['wallet', 'subscriptions'] })
      toast.success(t('Updated successfully'))
    },
    onError: (error) => handleServerError(error, t('Update failed')),
  })
  const items = [
    { value: 'subscription_first', label: t('Subscription First') },
    { value: 'wallet_first', label: t('Wallet First') },
    { value: 'subscription_only', label: t('Subscription Only') },
    { value: 'wallet_only', label: t('Wallet Only') },
  ]

  if (query.isPending) return <LoadingState />
  if (query.isError) return <ErrorState onRetry={() => void query.refetch()} />
  const data = query.data
  if (!data) return null

  // 即使套餐已过期，也保留偏好入口，避免 subscription_only 用户无法恢复额度分发。
  return (
    <TitledCard
      title={t('My Subscriptions')}
      contentClassName='space-y-3'
      action={
        <Button
          variant='ghost'
          onClick={() => void query.refetch()}
          disabled={query.isFetching}
        >
          {t('Refresh')}
        </Button>
      }
    >
      <Select
        items={items}
        value={data.billing_preference}
        disabled={preference.isPending}
        onValueChange={(value) => {
          if (value) preference.mutate(value)
        }}
      >
        <SelectTrigger aria-label={t('Billing Source')}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {items.map((item) => (
            <SelectItem key={item.value} value={item.value}>
              {item.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      {data.subscriptions.length === 0 && (
        <p className='text-muted-foreground text-sm'>{t('No Active')}</p>
      )}
      {data.subscriptions.length === 0 &&
        data.billing_preference === 'subscription_only' && (
          <p className='text-muted-foreground text-sm'>
            {t(
              'Preference saved as {{pref}}, but no active subscription. Requests will be rejected.',
              { pref: t('Subscription Only') }
            )}
          </p>
        )}
      <div className='max-h-64 space-y-3 overflow-y-auto'>
        {data.all_subscriptions.map(({ subscription }) => {
          const active =
            subscription.status === 'active' &&
            subscription.end_time > Date.now() / 1000
          let status = t('Expired')
          if (active) status = t('Active')
          else if (subscription.status === 'cancelled') status = t('Cancelled')
          const total = subscription.amount_total
          const used = subscription.amount_used
          const nextReset = subscription.next_reset_time ?? 0
          return (
            <div
              key={subscription.id}
              className='space-y-2 rounded-md border p-3 text-sm'
            >
              <div className='flex items-center justify-between gap-2'>
                <span>
                  {t('Subscription')} #{subscription.id}
                </span>
                <StatusBadge
                  label={status}
                  variant={active ? 'success' : 'neutral'}
                  copyable={false}
                />
              </div>
              <p>
                {t('Total Quota')}:{' '}
                {total > 0
                  ? `${formatQuota(used)}/${formatQuota(total)}`
                  : t('Unlimited')}
              </p>
              {total > 0 && (
                <>
                  <p>
                    {t('Remaining')}: {formatQuota(Math.max(0, total - used))}
                  </p>
                  <Progress
                    aria-label={t('Total Usage')}
                    value={Math.min(100, Math.max(0, (used / total) * 100))}
                  />
                </>
              )}
              <p>
                {t('Until')}:{' '}
                {new Date(subscription.end_time * 1000).toLocaleString(locale)}
              </p>
              {active && nextReset > 0 && (
                <p>
                  {t('Next reset')}:{' '}
                  {new Date(nextReset * 1000).toLocaleString(locale)}
                </p>
              )}
            </div>
          )
        })}
      </div>
    </TitledCard>
  )
}
