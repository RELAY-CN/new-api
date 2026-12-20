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
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'

import { keyLabel } from '../../lib/multi-key-utils'
import type { KeyModelResult } from '../../types'

export function KeyModelChoiceDialog({
  results,
  onSelect,
}: {
  results?: KeyModelResult[]
  onSelect: (models?: string[]) => void
}) {
  const { t } = useTranslation()
  if (!results?.length) return null
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onSelect()
      }}
      title={t('Choose a model list')}
      description={t(
        'The keys returned different results. Choose which model list to use.'
      )}
      bodyClassName='space-y-3'
      contentHeight='auto'
      footer={
        <Button type='button' variant='outline' onClick={() => onSelect()}>
          {t('Cancel')}
        </Button>
      }
    >
      {results.map((row) => (
        <div key={row.index} className='space-y-1.5'>
          <Button
            type='button'
            variant='outline'
            className='h-auto min-h-9 w-full justify-between text-left whitespace-normal'
            disabled={Boolean(row.error)}
            onClick={() => onSelect(row.models ?? [])}
          >
            <span className='min-w-0 break-all'>{keyLabel(row)}</span>
            <span className='shrink-0'>
              {row.error
                ? t('Failed')
                : t('{{count}} models', { count: row.models?.length ?? 0 })}
            </span>
          </Button>
          <p
            className={
              row.error
                ? 'text-destructive text-sm break-all'
                : 'text-muted-foreground max-h-28 overflow-y-auto text-xs break-all'
            }
          >
            {row.error || row.models?.join(', ')}
          </p>
        </div>
      ))}
    </Dialog>
  )
}
