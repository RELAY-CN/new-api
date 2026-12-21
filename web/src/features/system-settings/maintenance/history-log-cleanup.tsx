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
import { useEffect, useId, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { DateTimePicker } from '@/components/datetime-picker'
import { RiskAcknowledgementDialog } from '@/components/risk-acknowledgement-dialog'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { createServerError } from '@/lib/server-error-message'

import {
  getCurrentLogCleanupTask,
  getSystemTask,
  LOG_PURGE_CONFIRMATION,
  startDatabaseLogPurge,
  startLogCleanupTask,
} from '../api'
import type { LogCleanupTask } from '../types'

const HOURS_IN_DAY = 24

const getDateHoursAgo = (hours: number) => {
  const date = new Date()
  date.setHours(date.getHours() - hours)
  return date
}

const getDateDaysAgo = (days: number) => getDateHoursAgo(days * HOURS_IN_DAY)

const quickSelectOptions = [
  {
    label: '24 hours ago',
    getValue: () => getDateHoursAgo(24),
  },
  {
    label: '7 days ago',
    getValue: () => getDateDaysAgo(7),
  },
  {
    label: '30 days ago',
    getValue: () => getDateDaysAgo(30),
  },
]

function isActiveLogCleanupTask(task: LogCleanupTask | null) {
  return task?.status === 'pending' || task?.status === 'running'
}

/** Tracks the shared background task for date-based and full log cleanup. */
export function HistoryLogCleanup() {
  const { t } = useTranslation()
  const titleId = useId()
  const [purgeDate, setPurgeDate] = useState<Date | undefined>(() =>
    getDateDaysAgo(30)
  )
  const [isStartingLogCleanup, setIsStartingLogCleanup] = useState(false)
  const [logCleanupTask, setLogCleanupTask] = useState<LogCleanupTask | null>(
    null
  )
  const [showConfirmDialog, setShowConfirmDialog] = useState(false)
  const [showPurgeDialog, setShowPurgeDialog] = useState(false)
  const [statusUnavailable, setStatusUnavailable] = useState(false)
  const verification = useSecureVerification()

  useEffect(() => {
    let cancelled = false

    async function fetchCurrentLogCleanupTask() {
      try {
        const res = await getCurrentLogCleanupTask()
        if (!cancelled && res.success && res.data) {
          setLogCleanupTask((current) => current ?? res.data ?? null)
        }
      } catch (error) {
        if (!cancelled) handleServerError(error)
      }
    }

    fetchCurrentLogCleanupTask()

    return () => {
      cancelled = true
    }
  }, [])

  const purgeTimestamp = useMemo(() => {
    if (!purgeDate) return null
    return Math.floor(purgeDate.getTime() / 1000)
  }, [purgeDate])

  const formattedPurgeDate = useMemo(() => {
    if (!purgeDate) return ''
    return formatTimestampToDate(purgeDate.getTime(), 'milliseconds')
  }, [purgeDate])

  const logCleanupActive = isActiveLogCleanupTask(logCleanupTask)
  const isFullPurge = logCleanupTask?.payload?.purge_all
  const logCleanupState = logCleanupTask?.state
  const logCleanupProgress = Math.min(
    100,
    Math.max(0, logCleanupState?.progress ?? 0)
  )
  const logCleanupProcessed = logCleanupState?.processed ?? 0
  const logCleanupTotal = logCleanupState?.total ?? 0
  const logCleanupTaskId = logCleanupTask?.task_id

  useEffect(() => {
    if (!logCleanupTaskId || !logCleanupActive) return

    let cancelled = false
    // 压缩期间数据库可能被锁住，等上一次查询结束后再轮询。
    const refresh = async () => {
      try {
        const res = await getSystemTask(logCleanupTaskId)
        if (cancelled) return
        setStatusUnavailable(!res.success || !res.data)
        if (!res.success || !res.data) return

        setLogCleanupTask(res.data)
        if (!isActiveLogCleanupTask(res.data)) {
          if (res.data.status === 'succeeded' && !res.data.payload?.purge_all) {
            const count =
              res.data.result?.deleted_count ?? res.data.state?.processed ?? 0
            toast.success(
              count > 0
                ? t('{{count}} log entries removed.', { count })
                : t('No log entries matched the selected time.')
            )
          } else if (res.data.status === 'failed') {
            handleServerError(res.data, t('Failed to clean logs'))
          }
        }
      } catch {
        if (!cancelled) setStatusUnavailable(true)
      } finally {
        if (!cancelled) timer = window.setTimeout(refresh, 1000)
      }
    }
    let timer = window.setTimeout(refresh, 1000)

    return () => {
      cancelled = true
      window.clearTimeout(timer)
    }
  }, [logCleanupActive, logCleanupTaskId, t])

  const handleRequestCleanLogs = () => {
    if (!purgeTimestamp) {
      toast.error(t('Select a timestamp before clearing logs.'))
      return
    }

    setShowConfirmDialog(true)
  }

  const handleCleanLogs = async () => {
    if (!purgeTimestamp) {
      toast.error(t('Select a timestamp before clearing logs.'))
      return
    }

    setIsStartingLogCleanup(true)
    try {
      const res = await startLogCleanupTask(purgeTimestamp)
      if (!res.success) {
        throw createServerError(res, t('Failed to clean logs'))
      }
      if (!res.data) {
        throw new Error(t('Failed to clean logs'))
      }
      setLogCleanupTask(res.data)
      setShowConfirmDialog(false)
      toast.success(t('Log cleanup task started.'))
    } catch (error) {
      const message =
        error instanceof Error ? error.message : t('Failed to clean logs')
      handleServerError(error, message)
    } finally {
      setIsStartingLogCleanup(false)
    }
  }

  const handlePurge = async () => {
    setShowPurgeDialog(false)
    setIsStartingLogCleanup(true)
    try {
      const proof = await verification.requestVerification({
        scope: 'admin.logs.purge',
        title: t('Delete all database logs'),
        description: t(
          'Verification starts the cleanup immediately. This action cannot be undone.'
        ),
      })
      if (!proof) return
      setLogCleanupTask(await startDatabaseLogPurge(proof.proof_token))
      toast.success(t('Log cleanup task started.'))
    } catch (error) {
      handleServerError(error, t('Failed to clean logs'))
    } finally {
      setIsStartingLogCleanup(false)
    }
  }

  return (
    <div
      role='group'
      aria-labelledby={titleId}
      className='flex min-w-0 flex-col gap-4'
    >
      <div>
        <h4 id={titleId} className='font-medium'>
          {t('Clean history logs')}
        </h4>
        <p className='text-muted-foreground mt-1 text-xs'>
          {t('Remove all log entries created before the selected timestamp.')}
        </p>
      </div>
      <DateTimePicker value={purgeDate} onChange={setPurgeDate} />
      <div className='flex flex-wrap gap-3'>
        {quickSelectOptions.map((option) => (
          <Button
            key={option.label}
            type='button'
            variant='outline'
            onClick={() => setPurgeDate(option.getValue())}
          >
            {t(option.label)}
          </Button>
        ))}
        <Button
          type='button'
          variant='destructive'
          onClick={handleRequestCleanLogs}
          disabled={isStartingLogCleanup || logCleanupActive}
        >
          {logCleanupActive && !isFullPurge
            ? t('Cleaning...')
            : t('Clean logs')}
        </Button>
      </div>
      {logCleanupTask && !isFullPurge && (
        <div className='rounded-md border p-3'>
          <div className='mb-2 flex items-center justify-between gap-3 text-sm'>
            <span className='font-medium'>{t('Log cleanup progress')}</span>
            <span className='text-muted-foreground tabular-nums'>
              {logCleanupProgress}%
            </span>
          </div>
          <Progress value={logCleanupProgress} />
          <div className='text-muted-foreground mt-2 text-xs'>
            {t('{{processed}} of {{total}} log entries processed.', {
              processed: logCleanupProcessed,
              total: logCleanupTotal,
            })}
          </div>
          {logCleanupTask.status === 'failed' && logCleanupTask.error && (
            <div className='text-destructive mt-2 text-xs'>
              {logCleanupTask.error}
            </div>
          )}
        </div>
      )}

      <div className='border-destructive/30 flex flex-col items-start gap-3 rounded-lg border p-4'>
        <p className='text-sm font-medium'>{t('Database log cleanup')}</p>
        <p className='text-muted-foreground text-sm'>
          {t(
            'Delete logs for all users across all dates, then optimize the database to reclaim space.'
          )}
        </p>
        <Button
          type='button'
          variant='destructive'
          disabled={isStartingLogCleanup || logCleanupActive}
          onClick={() => setShowPurgeDialog(true)}
        >
          {t('Delete all database logs')}
        </Button>
        {isFullPurge && logCleanupTask.status === 'failed' && (
          <div role='alert' className='text-destructive text-sm'>
            <p>
              {t(
                'Cleanup or optimization failed. Some data may already have been deleted.'
              )}
            </p>
            {logCleanupTask.error && <p>{t(logCleanupTask.error)}</p>}
          </div>
        )}
        {isFullPurge &&
          (logCleanupActive || logCleanupTask.status === 'succeeded') && (
            <p role='status' className='text-sm'>
              {logCleanupActive
                ? t('Cleaning logs and optimizing the database…')
                : t('Logs deleted and database optimized.')}
            </p>
          )}
      </div>
      {logCleanupActive && statusUnavailable && (
        <p role='status' className='text-muted-foreground text-sm'>
          {t('Unable to refresh task status. Retrying…')}
        </p>
      )}

      <RiskAcknowledgementDialog
        open={showPurgeDialog}
        onOpenChange={setShowPurgeDialog}
        title={t('Delete all database logs')}
        description={t('This action cannot be undone.')}
        items={[
          t(
            'Deletes all usage, error and audit logs and old system task records. Deleted calls no longer count toward token list price totals.'
          ),
          t(
            'Keeps quota history, 24-hour usage totals, usage rankings and performance metrics.'
          ),
          t(
            'Keeps users, balances, channels, settings, orders, subscriptions, business tasks and the latest system task of each type.'
          ),
          t(
            'Back up the main and log databases, pause traffic and stop other nodes. Optimization may lock tables and require temporary disk space.'
          ),
        ]}
        requiredText={LOG_PURGE_CONFIRMATION}
        confirmText={t('Continue')}
        isLoading={isStartingLogCleanup || logCleanupActive}
        onConfirm={handlePurge}
      />
      <SecureVerificationDialog {...verification.dialogProps} />

      <AlertDialog open={showConfirmDialog} onOpenChange={setShowConfirmDialog}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('Confirm log cleanup')}</AlertDialogTitle>
            <AlertDialogDescription>
              {formattedPurgeDate
                ? t(
                    'This will permanently remove all log entries created before {{date}}.',
                    { date: formattedPurgeDate }
                  )
                : t(
                    'This will permanently remove log entries before the selected timestamp.'
                  )}{' '}
              {t('This action cannot be undone.')}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={isStartingLogCleanup}>
              {t('Cancel')}
            </AlertDialogCancel>
            <AlertDialogAction
              variant='destructive'
              onClick={handleCleanLogs}
              disabled={isStartingLogCleanup}
            >
              {isStartingLogCleanup ? t('Cleaning...') : t('Delete logs')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}
