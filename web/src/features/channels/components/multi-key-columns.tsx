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
import type { TFunction } from 'i18next'

import type { StaticDataTableColumn } from '@/components/data-table'
import { Input } from '@/components/ui/input'

import type { KeyMetadataDraft } from '../lib/multi-key-utils'

export function multiKeyColumns<
  T extends { index: number; draft: KeyMetadataDraft },
>(
  t: TFunction,
  onChange: (row: T, draft: KeyMetadataDraft) => void,
  disabled = false
): StaticDataTableColumn<T>[] {
  const fields = [
    {
      id: 'weight',
      header: t('Weight'),
      label: t('Key weight'),
      props: { type: 'number', min: 1, max: 1_000_000 },
    },
    {
      id: 'max_concurrency',
      header: t('Maximum concurrency'),
      label: t('Maximum concurrency'),
      props: { type: 'number', min: 0, title: t('0 means unlimited') },
    },
    {
      id: 'remark',
      header: t('Remark'),
      label: t('Key remark'),
      props: { type: 'text', maxLength: 255 },
    },
  ] as const
  return [
    {
      id: 'index',
      header: t('Index'),
      className: 'w-16',
      cellClassName: 'font-mono text-sm',
      cell: (row) => `#${row.index + 1}`,
    },
    ...fields.map(({ id, header, label, props }) => ({
      id,
      header,
      className: id === 'remark' ? 'min-w-36' : 'w-28 min-w-24',
      cell: (row: T) => (
        <Input
          {...props}
          aria-label={label}
          value={row.draft[id]}
          disabled={disabled}
          onChange={(event) =>
            onChange(row, { ...row.draft, [id]: event.target.value })
          }
          className='h-8'
        />
      ),
    })),
  ]
}
