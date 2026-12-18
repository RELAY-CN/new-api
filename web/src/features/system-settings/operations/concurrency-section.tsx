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
import { Checkbox } from '@/components/ui/checkbox'
import { FieldError } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useUserConcurrency } from '@/hooks/use-user-concurrency'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import {
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'

import {
  getConcurrencyStatus,
  getConcurrencyUsers,
  updateConcurrencyUser,
} from '../api'
import { SettingsCard } from '../components/settings-card'
import { SettingsSection } from '../components/settings-section'
import { useUpdateOption } from '../hooks/use-update-option'
import type { ConcurrencyUser, OperationsSettings } from '../types'
import { ConcurrencyBatchDialog } from './concurrency-batch-dialog'

type Props = {
  defaultValues: Pick<OperationsSettings, 'concurrency_setting.global_capacity'>
}

type Changes = Parameters<typeof updateConcurrencyUser>[1]
type UserUpdate = {
  users: ConcurrencyUser[]
  changes: Changes
  batch: boolean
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
  const [drafts, setDrafts] = useState<Record<number, Changes>>({})
  const [selectedIds, setSelectedIds] = useState<number[]>([])
  const [batchOpen, setBatchOpen] = useState(false)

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
    mutationFn: async ({ users, changes, batch }: UserUpdate) => {
      const failures = new Map<number, string>()
      // 服务端逐人锁定全局并发池，先释放保底名额，再为其他用户分配。
      const targets =
        changes.reserved_concurrency === undefined
          ? users
          : [...users].sort(
              (a, b) => b.reserved_concurrency - a.reserved_concurrency
            )
      for (const user of targets) {
        try {
          requireServerSuccess(await updateConcurrencyUser(user.id, changes))
        } catch (error) {
          if (!batch) throw error
          failures.set(
            user.id,
            getServerErrorMessage(
              error,
              t('Failed to update concurrency setting')
            )
          )
        }
      }
      return failures
    },
    onSuccess: (failures, { users, changes, batch }) => {
      setDrafts((previous) => {
        const next = { ...previous }
        for (const { id } of users) {
          if (!next[id] || failures.has(id)) continue
          // 批量编辑留空的字段可能有未保存的行内修改。
          const remaining = { ...next[id] }
          if (changes.max_concurrency !== undefined) {
            delete remaining.max_concurrency
          }
          if (changes.reserved_concurrency !== undefined) {
            delete remaining.reserved_concurrency
          }
          if (Object.keys(remaining).length) next[id] = remaining
          else delete next[id]
        }
        return next
      })
      if (batch) {
        setSelectedIds([...failures.keys()])
        if (failures.size) return
        setBatchOpen(false)
      }
      toast.success(t('Concurrency setting updated'))
    },
    onError: (error) =>
      handleServerError(error, t('Failed to update concurrency setting')),
    // 配置发布失败时数据库也可能已写入，整批结束后统一读取实际状态。
    onSettled: () =>
      Promise.all(
        [
          'concurrency-users',
          'concurrency-status',
          'user-concurrency',
          'users',
        ].map((key) => queryClient.invalidateQueries({ queryKey: [key] }))
      ),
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
  const disabled = usersQuery.isPlaceholderData || userMutation.isPending
  const selected = rows.filter((row) => selectedIds.includes(row.id))
  const fields = [
    { key: 'max_concurrency', label: t('Maximum concurrency') },
    { key: 'reserved_concurrency', label: t('Reserved concurrency') },
  ] as const
  const editableRows = rows.map((row) => {
    const changes = drafts[row.id] ?? {}
    const max = changes.max_concurrency ?? row.max_concurrency
    const reserved = changes.reserved_concurrency ?? row.reserved_concurrency
    const conflict = max > 0 && reserved > max
    return {
      ...row,
      changes,
      conflict,
      max_concurrency: max,
      reserved_concurrency: reserved,
    }
  })
  const columns: StaticDataTableColumn<(typeof editableRows)[number]>[] = [
    {
      id: 'select',
      className: 'w-10',
      header: (
        <Checkbox
          aria-label={t('Select all')}
          disabled={disabled || !rows.length}
          checked={rows.length > 0 && selected.length === rows.length}
          indeterminate={selected.length > 0 && selected.length < rows.length}
          onCheckedChange={(checked) =>
            setSelectedIds(checked ? rows.map((row) => row.id) : [])
          }
        />
      ),
      cell: (row) => (
        <Checkbox
          aria-label={`${t('Select row')} ${row.username}`}
          disabled={disabled}
          checked={selectedIds.includes(row.id)}
          onCheckedChange={(checked) =>
            setSelectedIds(
              checked
                ? [...selectedIds, row.id]
                : selectedIds.filter((id) => id !== row.id)
            )
          }
        />
      ),
    },
    { id: 'id', header: t('User ID'), cell: (row) => row.id },
    { id: 'username', header: t('Username'), cell: (row) => row.username },
    {
      id: 'current',
      header: t('Concurrency'),
      cell: (row) => concurrency[row.id] ?? '—',
    },
    ...fields.map(
      ({
        key,
        label,
      }): StaticDataTableColumn<(typeof editableRows)[number]> => ({
        id: key,
        header: label,
        cell: (row, index) => (
          <Input
            className='w-24'
            type='number'
            min={0}
            step={1}
            disabled={disabled}
            aria-invalid={
              row.conflict || !Number.isSafeInteger(row[key]) || row[key] < 0
            }
            aria-label={`${label} ${row.username}`}
            value={Number.isNaN(row[key]) ? '' : row[key]}
            onChange={(event) => {
              const value = event.target.valueAsNumber
              const changes = { ...row.changes, [key]: value }
              if (value === rows[index][key]) delete changes[key]
              setDrafts((previous) => ({ ...previous, [row.id]: changes }))
            }}
          />
        ),
      })
    ),
    {
      id: 'actions',
      header: t('Actions'),
      cell: (row) => (
        <>
          <Button
            size='sm'
            variant='outline'
            disabled={
              disabled ||
              row.conflict ||
              !Object.keys(row.changes).length ||
              fields.some(
                ({ key }) => !Number.isSafeInteger(row[key]) || row[key] < 0
              )
            }
            onClick={() =>
              userMutation.mutate({
                users: [row],
                changes: row.changes,
                batch: false,
              })
            }
          >
            {userMutation.isPending &&
            !userMutation.variables?.batch &&
            userMutation.variables?.users[0]?.id === row.id
              ? t('Saving...')
              : t('Save')}
          </Button>
          {row.conflict && (
            <FieldError className='max-w-48 whitespace-normal'>
              {t('Reserved concurrency cannot exceed maximum concurrency')}
            </FieldError>
          )}
        </>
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
        title={t('Users')}
        description={`${t('Maximum simultaneous requests for this user. Set to 0 for no limit.')} ${t('Reserved slots are protected from other users when the shared pool is full.')}`}
        className='shadow-none'
      >
        <div className='mb-4 flex flex-wrap items-center gap-2'>
          <Input
            className='min-w-40 flex-1'
            value={keyword}
            disabled={userMutation.isPending}
            placeholder={t('Search users')}
            aria-label={t('Search users')}
            onChange={(event) => {
              setKeyword(event.target.value)
              setPage(1)
              setSelectedIds([])
            }}
          />
          <Button
            variant='outline'
            disabled={disabled || !selected.length}
            onClick={() => {
              userMutation.reset()
              setBatchOpen(true)
            }}
          >
            {t('Batch Edit')} ({formatNumber(selected.length, locale)})
          </Button>
        </div>
        {batchOpen && (
          <ConcurrencyBatchDialog
            users={selected}
            pending={userMutation.isPending}
            failures={userMutation.data}
            onClose={() => setBatchOpen(false)}
            onSave={(changes) =>
              userMutation.mutate({ users: selected, changes, batch: true })
            }
          />
        )}
        <StaticDataTable
          data={editableRows}
          columns={columns}
          getRowKey={(row) => row.id}
          emptyContent={t('No users found')}
          tableProps={{ 'aria-label': t('Users') }}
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
              disabled={disabled || page <= 1}
              onClick={() => {
                setSelectedIds([])
                setPage(page - 1)
              }}
            >
              {t('Previous')}
            </Button>
            <Button
              variant='outline'
              size='sm'
              disabled={disabled || page >= totalPages}
              onClick={() => {
                setSelectedIds([])
                setPage(page + 1)
              }}
            >
              {t('Next')}
            </Button>
          </div>
        </div>
      </SettingsCard>
    </SettingsSection>
  )
}
