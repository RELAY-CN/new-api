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
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { FieldError } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'

import type { updateConcurrencyUser } from '../api'
import type { ConcurrencyUser } from '../types'

type Changes = Parameters<typeof updateConcurrencyUser>[1]

type Props = {
  users: ConcurrencyUser[]
  pending: boolean
  failures?: Map<number, string>
  onClose: () => void
  onSave: (changes: Changes) => void
}

type DraftValue = number | undefined

function isValidDraft(value: DraftValue) {
  return value === undefined || (Number.isSafeInteger(value) && value >= 0)
}

export function ConcurrencyBatchDialog({
  users,
  pending,
  failures,
  onClose,
  onSave,
}: Props) {
  const { t } = useTranslation()
  const [maximum, setMaximum] = useState<DraftValue>()
  const [reserved, setReserved] = useState<DraftValue>()

  const invalidMaximum = !isValidDraft(maximum)
  const invalidReserved = !isValidDraft(reserved)
  const conflict =
    maximum !== undefined &&
    reserved !== undefined &&
    maximum > 0 &&
    reserved > maximum
  const canSave =
    !pending &&
    !invalidMaximum &&
    !invalidReserved &&
    !conflict &&
    (maximum !== undefined || reserved !== undefined)
  const failureUsers = useMemo(
    () => new Map(users.map((user) => [user.id, user.username])),
    [users]
  )

  const handleSave = () => {
    if (!canSave) return
    const changes: Changes = {}
    if (maximum !== undefined) changes.max_concurrency = maximum
    if (reserved !== undefined) changes.reserved_concurrency = reserved
    onSave(changes)
  }

  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => {
        if (!open && !pending) onClose()
      }}
      title={t('Batch Edit')}
      desc={t('Selected {{count}}', { count: users.length })}
      disabled={!canSave}
      isLoading={pending}
      confirmText={t('Save changes')}
      handleConfirm={handleSave}
    >
      <div className='space-y-4'>
        <p className='text-muted-foreground text-sm'>
          {t('Leave empty to keep unchanged')}
        </p>
        <div className='grid gap-4 sm:grid-cols-2'>
          <div className='space-y-2'>
            <Label htmlFor='batch-maximum-concurrency'>
              {t('Maximum concurrency')}
            </Label>
            <Input
              id='batch-maximum-concurrency'
              type='number'
              min={0}
              step={1}
              value={Number.isNaN(maximum) ? '' : (maximum ?? '')}
              aria-invalid={invalidMaximum || conflict}
              onChange={(event) =>
                setMaximum(
                  event.target.value === ''
                    ? undefined
                    : event.target.valueAsNumber
                )
              }
            />
            {invalidMaximum && (
              <FieldError>
                {t('Maximum concurrency must be non-negative')}
              </FieldError>
            )}
          </div>
          <div className='space-y-2'>
            <Label htmlFor='batch-reserved-concurrency'>
              {t('Reserved concurrency')}
            </Label>
            <Input
              id='batch-reserved-concurrency'
              type='number'
              min={0}
              step={1}
              value={Number.isNaN(reserved) ? '' : (reserved ?? '')}
              aria-invalid={invalidReserved || conflict}
              onChange={(event) =>
                setReserved(
                  event.target.value === ''
                    ? undefined
                    : event.target.valueAsNumber
                )
              }
            />
            {invalidReserved && (
              <FieldError>
                {t('Reserved concurrency must be non-negative')}
              </FieldError>
            )}
          </div>
        </div>
        {conflict && (
          <FieldError>
            {t('Reserved concurrency cannot exceed maximum concurrency')}
          </FieldError>
        )}
        {failures && failures.size > 0 && (
          <div className='space-y-2' role='alert'>
            <p className='text-destructive text-sm'>
              {t('Failed to update concurrency setting')}
            </p>
            <ul className='text-destructive list-disc space-y-1 pl-5 text-sm'>
              {[...failures].map(([id, message]) => (
                <li key={id}>
                  {failureUsers.get(id) ?? id}: {message}
                </li>
              ))}
            </ul>
          </div>
        )}
      </div>
    </ConfirmDialog>
  )
}
