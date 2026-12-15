import { useQuery } from '@tanstack/react-query'

import { useIsAdmin } from '@/hooks/use-admin'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'
import { computeTimeRange } from '@/lib/time'

type TokenListPrice = {
  total_usd: number
  amounts_usd?: Record<string, number>
  skipped: number
}

export function useTokenListPrice(days: number, group?: 'user' | 'model') {
  const isAdmin = useIsAdmin()
  const query = useQuery({
    queryKey: ['token-list-price', days, group],
    enabled: isAdmin,
    queryFn: async ({ signal }) => {
      const res = await api.get<{ success: boolean; data: TokenListPrice }>(
        '/api/data/token-price',
        {
          params: {
            ...computeTimeRange(days, undefined, new Date()),
            group_by: group,
          },
          signal,
        }
      )
      return requireServerSuccess(res.data).data
    },
    staleTime: 60_000,
    retry: false,
  })
  return isAdmin ? query : null
}
