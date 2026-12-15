import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import {
  StaticDataTable,
  type StaticDataTableColumn,
} from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getChannelIDReorderPreview, reorderChannelIDs } from '../api'
import { SettingsCard } from '../components/settings-card'
import { SettingsSection } from '../components/settings-section'
import type { ChannelIDReorderChange, ChannelIDReorderIssue } from '../types'

export function DatabaseMaintenanceSection() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const queryClient = useQueryClient()
  const [confirmOpen, setConfirmOpen] = useState(false)
  const [previewRequested, setPreviewRequested] = useState(false)
  const previewQuery = useQuery({
    queryKey: ['channel-id-reorder-preview'],
    enabled: previewRequested,
    refetchOnWindowFocus: false,
    gcTime: 0,
    retry: false,
    queryFn: async ({ signal }) =>
      requireServerSuccess(await getChannelIDReorderPreview(signal)).data,
  })
  const reorderMutation = useMutation({
    mutationFn: async () =>
      requireServerSuccess(await reorderChannelIDs()).data,
    onSuccess: (result) => {
      setConfirmOpen(false)
      if (result.completed) toast.success(t('Channel IDs reordered'))
      void queryClient.invalidateQueries({
        queryKey: ['channel-id-reorder-preview'],
      })
    },
    onError: (error) =>
      handleServerError(error, t('Failed to reorder channel IDs')),
  })

  if (previewQuery.isError) {
    return (
      <ErrorState
        title={t('Failed to load database maintenance')}
        onRetry={() => void previewQuery.refetch()}
      />
    )
  }

  const preview = previewQuery.data
  const changeColumns: StaticDataTableColumn<ChannelIDReorderChange>[] = [
    { id: 'old', header: t('Old value'), cell: (row) => row.old_id },
    { id: 'new', header: t('New value'), cell: (row) => row.new_id },
  ]
  const issueColumns: StaticDataTableColumn<ChannelIDReorderIssue>[] = [
    { id: 'table', header: t('Table'), cell: (row) => row.table },
    { id: 'row', header: t('Record'), cell: (row) => row.row_id ?? '-' },
    { id: 'path', header: t('Path'), cell: (row) => row.path ?? '-' },
    { id: 'channel', header: t('Channel ID'), cell: (row) => row.channel_id },
  ]

  return (
    <SettingsSection title={t('Database maintenance')}>
      <SettingsCard
        title={t('Reorder channel IDs')}
        description={t(
          'This changes channel primary keys and migrates historical references. Run it during a maintenance window.'
        )}
        className='shadow-none'
      >
        {!preview ? (
          <Button
            variant='outline'
            disabled={previewQuery.isFetching}
            onClick={() => setPreviewRequested(true)}
          >
            {previewQuery.isFetching ? t('Loading') : t('Preview')}
          </Button>
        ) : (
          <>
            <div className='flex flex-wrap items-center gap-3'>
              <span className='text-muted-foreground text-sm'>
                {t('Channels')}: {formatNumber(preview.channel_count, locale)} ·{' '}
                {t('Changes')}: {formatNumber(preview.changes.length, locale)}
              </span>
              <Button
                variant='outline'
                onClick={() => void previewQuery.refetch()}
                disabled={previewQuery.isFetching}
              >
                {t('Preview again')}
              </Button>
              <Button
                variant='destructive'
                onClick={() => setConfirmOpen(true)}
                disabled={
                  !preview.can_execute ||
                  previewQuery.isFetching ||
                  reorderMutation.isPending
                }
              >
                {t('Apply changes')}
              </Button>
            </div>

            {reorderMutation.data && !reorderMutation.data.completed && (
              <div
                role='alert'
                className='text-destructive mt-4 rounded-md border p-3 text-sm'
              >
                <p>
                  {t(
                    'Channel IDs were migrated, but maintenance is incomplete. Keep traffic stopped and retry after resolving the error.'
                  )}
                </p>
                <p>
                  {reorderMutation.data.sequence_error ||
                    reorderMutation.data.completion_error}
                </p>
              </div>
            )}

            {preview.blockers.length > 0 && (
              <div className='text-destructive mt-4 rounded-md border p-3 text-sm'>
                <p className='font-medium'>{t('Operation blocked')}</p>
                <ul className='mt-2 list-disc space-y-1 pl-5'>
                  {preview.blockers.map((blocker) => (
                    <li key={blocker}>{t(blocker)}</li>
                  ))}
                </ul>
              </div>
            )}

            <StaticDataTable
              className='mt-4'
              data={preview.changes}
              columns={changeColumns}
              getRowKey={(row) => `${row.old_id}-${row.new_id}`}
              emptyContent={t('No changes')}
              tableProps={{ 'aria-label': t('Channel ID changes') }}
            />

            {preview.issues.length > 0 && (
              <div className='mt-4'>
                <p className='text-destructive mb-2 text-sm font-medium'>
                  {t('Historical references without a mapping')}
                </p>
                <StaticDataTable
                  data={preview.issues}
                  columns={issueColumns}
                  getRowKey={(row, index) =>
                    `${row.table}-${row.row_id}-${index}`
                  }
                  tableProps={{ 'aria-label': t('Historical references') }}
                />
              </div>
            )}
          </>
        )}
      </SettingsCard>

      <ConfirmDialog
        open={confirmOpen}
        onOpenChange={setConfirmOpen}
        title={t('Confirm channel ID reorder')}
        desc={t(
          'This operation changes channel primary keys and historical references. Continue only after stopping traffic and background jobs.'
        )}
        destructive
        confirmText={t('Apply changes')}
        isLoading={reorderMutation.isPending}
        handleConfirm={() => reorderMutation.mutate()}
      />
    </SettingsSection>
  )
}
