import { useQuery } from '@tanstack/react-query'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { formatNumber } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

type Status = { current_concurrency: number; max_concurrency: number }

export function useUserConcurrency(ids: number[] | number | undefined) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const { data, isError } = useQuery({
    queryKey: ['user-concurrency', ids],
    enabled: Array.isArray(ids) ? ids.length > 0 : Boolean(ids),
    queryFn: async (): Promise<Record<number, Status>> => {
      if (Array.isArray(ids)) {
        const res = await api.get('/api/user/concurrency', {
          params: { ids: ids.join(',') },
        })
        return requireServerSuccess(res.data).data
      }
      if (!ids) return {}
      const res = await api.get('/api/user/self/concurrency')
      return { [ids]: requireServerSuccess(res.data).data }
    },
    refetchInterval: 5000,
    retry: false,
  })
  return useMemo(() => {
    const values: Record<number, string> = {}
    if (isError || !data) return values
    for (const [id, status] of Object.entries(data)) {
      const max = status.max_concurrency
      values[Number(id)] =
        `${formatNumber(status.current_concurrency, locale)} / ${max === 0 ? t('Unlimited') : formatNumber(max, locale)}`
    }
    return values
  }, [data, isError, locale, t])
}
