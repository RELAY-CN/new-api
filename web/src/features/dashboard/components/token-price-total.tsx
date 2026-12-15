import { useTranslation } from 'react-i18next'

import type { useTokenListPrice } from '@/features/dashboard/hooks/use-token-list-price'
import { formatBillingCurrencyFromUSD } from '@/lib/currency'
import { formatNumber } from '@/lib/format'

export function TokenPriceTotal({
  query,
  label,
}: {
  query: ReturnType<typeof useTokenListPrice>
  label?: string
}) {
  const { t } = useTranslation()
  if (!query) return null
  const { data, isError } = query
  let amount = '…'
  if (isError) amount = t('Failed to load')
  else if (data) amount = formatBillingCurrencyFromUSD(data.total_usd)
  return (
    <div className='flex flex-wrap items-baseline gap-x-2 gap-y-1 text-sm'>
      <span className='text-muted-foreground'>
        {label ?? t('Token list price (1×)')}
      </span>
      <strong className='tabular-nums'>{amount}</strong>
      {!!data?.skipped && (
        <span className='text-muted-foreground text-xs'>
          {t('Unpriced records skipped: {{total}}', {
            total: formatNumber(data.skipped),
          })}
        </span>
      )}
    </div>
  )
}
