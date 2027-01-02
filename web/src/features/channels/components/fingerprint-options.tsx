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
import { useId } from 'react'
import { useTranslation } from 'react-i18next'

import { SettingsSwitchField } from '@/features/system-settings/components/settings-form-layout'

import type { FingerprintOptions } from '../types'

export function FingerprintControls(props: {
  value: FingerprintOptions
  onChange: (value: FingerprintOptions) => void
  webSocketSupported?: boolean
  disabled?: boolean
}) {
  const { t } = useTranslation()
  const id = useId()
  const fields = [
    ['stream', t('Prefer streaming')],
    ['parallel', t('Parallel requests')],
    ['strict', t('Strict mode')],
    ['websocket', t('Use Responses WebSocket')],
    ['tokenizer', t('Tokenizer probe')],
    ['image', t('Image mode')],
  ] as const

  return (
    <div className='flex min-w-0 flex-col gap-2'>
      <div className='grid gap-x-6 sm:grid-cols-2'>
        {fields.map(([key, label]) => {
          const unsupported =
            key === 'websocket' && props.webSocketSupported === false
          return (
            <SettingsSwitchField
              key={key}
              controlId={`${id}-${key}`}
              label={label}
              disabled={props.disabled || unsupported}
              checked={!unsupported && props.value[key]}
              onCheckedChange={(checked) =>
                props.onChange({ ...props.value, [key]: checked })
              }
            />
          )
        })}
      </div>
      <p className='text-muted-foreground text-sm'>
        {t(
          'HTTP is used by default. WebSocket requires a compatible channel with Responses WebSocket enabled.'
        )}
      </p>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Relaxed mode can rank partial samples. Three valid samples are required for a public result.'
        )}
      </p>
      {(props.value.tokenizer || props.value.image) && (
        <p className='text-muted-foreground text-sm'>
          {t(
            'The tokenizer probe adds two short requests. Image mode requires vision input.'
          )}
        </p>
      )}
    </div>
  )
}
