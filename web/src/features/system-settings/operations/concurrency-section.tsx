import {
  keepPreviousData,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  StaticDataTable,
  type StaticDataTableColumn,
} from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useUserConcurrency } from '@/hooks/use-user-concurrency'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  getConcurrencyStatus,
  getConcurrencyUsers,
  updateConcurrencyUser,
} from '../api'
import { SettingsCard } from '../components/settings-card'
import { SettingsSection } from '../components/settings-section'
import { useUpdateOption } from '../hooks/use-update-option'
import type { ConcurrencyUser, OperationsSettings } from '../types'

type Props = {
  defaultValues: Pick<OperationsSettings, 'concurrency_setting.global_capacity'>
}

export function ConcurrencySection(props: Props) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const updateOption = useUpdateOption()
  const queryClient = useQueryClient()
  const defaultCapacity =
    props.defaultValues['concurrency_setting.global_capacity']
  const [capacityDraft, setCapacityDraft] = useState({
    saved: defaultCapacity,
    value: defaultCapacity,
  })
  const [keyword, setKeyword] = useState('')
  const [page, setPage] = useState(1)
  const [drafts, setDrafts] = useState<Record<number, number>>({})

  if (capacityDraft.saved !== defaultCapacity) {
    setCapacityDraft({ saved: defaultCapacity, value: defaultCapacity })
  }
  const capacity = capacityDraft.value

  const statusQuery = useQuery({
    queryKey: ['concurrency-status'],
    queryFn: async () =>
      requireServerSuccess(await getConcurrencyStatus()).data,
    refetchInterval: 5000,
  })
  const usersQuery = useQuery({
    queryKey: ['concurrency-users', keyword, page],
    placeholderData: keepPreviousData,
    queryFn: async () =>
      requireServerSuccess(await getConcurrencyUsers(keyword, page)).data,
  })
  const userMutation = useMutation({
    mutationFn: ({ id, reserved }: { id: number; reserved: number }) =>
      updateConcurrencyUser(id, { reserved_concurrency: reserved }).then(
        requireServerSuccess
      ),
    onSuccess: (_data, variables) => {
      setDrafts((previous) => {
        const next = { ...previous }
        delete next[variables.id]
        return next
      })
      toast.success(t('Concurrency setting updated'))
      void queryClient.invalidateQueries({ queryKey: ['concurrency-users'] })
      void queryClient.invalidateQueries({ queryKey: ['concurrency-status'] })
    },
    onError: (error) =>
      handleServerError(error, t('Failed to update concurrency setting')),
  })

  const saveCapacity = async () => {
    if (!Number.isSafeInteger(capacity) || capacity < 0) {
      toast.error(t('Global capacity must be a non-negative integer'))
      return
    }
    try {
      await updateOption.mutateAsync({
        key: 'concurrency_setting.global_capacity',
        value: capacity,
      })
      void queryClient.invalidateQueries({ queryKey: ['concurrency-status'] })
    } catch {
      // useUpdateOption 已负责显示服务端错误。
    }
  }

  const rows = usersQuery.data?.items ?? []
  const concurrency = useUserConcurrency(rows.map((user) => user.id))
  if (statusQuery.isPending || usersQuery.isPending) return <LoadingState />
  if (statusQuery.isError || usersQuery.isError) {
    return (
      <ErrorState
        title={t('Failed to load concurrency settings')}
        onRetry={() => {
          void statusQuery.refetch()
          void usersQuery.refetch()
        }}
      />
    )
  }

  const status = statusQuery.data
  const totalPages = Math.max(1, Math.ceil((usersQuery.data?.total ?? 0) / 20))
  const columns: StaticDataTableColumn<ConcurrencyUser>[] = [
    { id: 'id', header: t('User ID'), cell: (row) => row.id },
    { id: 'username', header: t('Username'), cell: (row) => row.username },
    {
      id: 'max',
      header: t('Concurrency'),
      cell: (row) => concurrency[row.id] ?? '—',
    },
    {
      id: 'reserved',
      header: t('Reserved concurrency'),
      cell: (row) => (
        <div className='flex items-center gap-2'>
          <Input
            className='h-8 w-24'
            type='number'
            min={0}
            step={1}
            disabled={usersQuery.isPlaceholderData || userMutation.isPending}
            aria-invalid={
              !Number.isSafeInteger(
                drafts[row.id] ?? row.reserved_concurrency
              ) || (drafts[row.id] ?? row.reserved_concurrency) < 0
            }
            aria-label={`${t('Reserved concurrency')} ${row.username}`}
            value={drafts[row.id] ?? row.reserved_concurrency}
            onChange={(event) =>
              setDrafts((previous) => ({
                ...previous,
                [row.id]: Number(event.target.value),
              }))
            }
          />
          <Button
            size='sm'
            variant='outline'
            disabled={
              usersQuery.isPlaceholderData ||
              userMutation.isPending ||
              !Number.isSafeInteger(
                drafts[row.id] ?? row.reserved_concurrency
              ) ||
              (drafts[row.id] ?? row.reserved_concurrency) < 0
            }
            onClick={() =>
              userMutation.mutate({
                id: row.id,
                reserved: drafts[row.id] ?? row.reserved_concurrency,
              })
            }
          >
            {t('Save')}
          </Button>
        </div>
      ),
    },
  ]

  return (
    <SettingsSection title={t('Concurrency management')}>
      <SettingsCard
        title={t('Global concurrency pool')}
        description={t(
          'Reserve capacity for selected users to reduce 429 responses. Set capacity to 0 to disable the shared pool.'
        )}
        className='shadow-none'
      >
        <div className='grid gap-4 md:grid-cols-[minmax(0,1fr)_auto] md:items-end'>
          <div>
            <Label htmlFor='global-concurrency-capacity'>
              {t('Global capacity')}
            </Label>
            <Input
              id='global-concurrency-capacity'
              type='number'
              min={0}
              step={1}
              aria-describedby='global-concurrency-description'
              aria-invalid={!Number.isSafeInteger(capacity) || capacity < 0}
              value={capacity}
              onChange={(event) =>
                setCapacityDraft({
                  saved: defaultCapacity,
                  value: Number(event.target.value),
                })
              }
            />
            <p
              id='global-concurrency-description'
              className='text-muted-foreground text-sm'
            >
              {t('0 means unlimited shared capacity.')}
            </p>
          </div>
          <Button
            onClick={() => void saveCapacity()}
            disabled={updateOption.isPending}
          >
            {t('Save')}
          </Button>
        </div>
        <div className='text-muted-foreground mt-4 text-sm'>
          {t('Active requests')}: {formatNumber(status?.active ?? 0, locale)} /{' '}
          {status?.capacity
            ? formatNumber(status.capacity, locale)
            : t('Unlimited')}
        </div>
      </SettingsCard>

      <SettingsCard
        title={t('User reservations')}
        description={t(
          'Reserved slots are protected from other users when the shared pool is full.'
        )}
        className='shadow-none'
      >
        <div className='mb-4 flex gap-2'>
          <Input
            value={keyword}
            placeholder={t('Search users')}
            aria-label={t('Search users')}
            onChange={(event) => {
              setKeyword(event.target.value)
              setPage(1)
            }}
          />
        </div>
        <StaticDataTable
          data={rows}
          columns={columns}
          getRowKey={(row) => row.id}
          emptyContent={t('No users found')}
          tableProps={{ 'aria-label': t('User reservations') }}
        />
        <div className='mt-4 flex items-center justify-between'>
          <span className='text-muted-foreground text-sm'>
            {t('Page')} {formatNumber(page, locale)} /{' '}
            {formatNumber(totalPages, locale)}
          </span>
          <div className='flex gap-2'>
            <Button
              variant='outline'
              size='sm'
              disabled={page <= 1}
              onClick={() => setPage((value) => value - 1)}
            >
              {t('Previous')}
            </Button>
            <Button
              variant='outline'
              size='sm'
              disabled={page >= totalPages}
              onClick={() => setPage((value) => value + 1)}
            >
              {t('Next')}
            </Button>
          </div>
        </div>
      </SettingsCard>
    </SettingsSection>
  )
}
