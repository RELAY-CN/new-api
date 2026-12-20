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
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import { SettingsCard } from '../components/settings-card'
import {
  SettingsControlChildren,
  SettingsControlGroup,
  SettingsFormGrid,
  SettingsSwitchField,
} from '../components/settings-form-layout'
import { safeNumberFieldProps } from '../utils/numeric-field'
import type { RoutingPolicyFormValues } from './routing-form'

function RetryNumberField({
  name,
  label,
}: {
  name:
    | 'StatusRetryMax'
    | 'StatusRetryIntervalMs'
    | 'StatusRetryMinMs'
    | 'StatusRetryMaxMs'
  label: string
}) {
  const { control } = useFormContext<RoutingPolicyFormValues>()
  return (
    <FormField
      control={control}
      name={name}
      render={({ field }) => (
        <FormItem>
          <FormLabel>{label}</FormLabel>
          <FormControl>
            <Input
              type='number'
              min={1}
              max={name === 'StatusRetryMax' ? 99 : 300000}
              step={1}
              {...safeNumberFieldProps(field)}
            />
          </FormControl>
          <FormMessage />
        </FormItem>
      )}
    />
  )
}

export function RetrySection() {
  const { t } = useTranslation()
  const form = useFormContext<RoutingPolicyFormValues>()
  const [enabled, mode] = useWatch({
    control: form.control,
    name: ['StatusRetryEnabled', 'StatusRetryMode'],
  })
  return (
    <SettingsCard title={t('Retry budget')} className='shadow-none'>
      <div className='space-y-4'>
        <FormField
          control={form.control}
          name='RetryTimes'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Maximum retries')}</FormLabel>
              <FormControl>
                <Input
                  type='number'
                  min={0}
                  max={99}
                  step={1}
                  {...safeNumberFieldProps(field)}
                />
              </FormControl>
              <FormDescription>
                {t('Excludes the first attempt. Counted per group.')}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
        />
        <FormField
          control={form.control}
          name='AutomaticRetryStatusCodes'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Auto-retry status codes')}</FormLabel>
              <FormControl>
                <Input
                  {...field}
                  placeholder={t('e.g. 401, 403, 429, 500-599')}
                />
              </FormControl>
              <FormDescription>
                {t('2xx, 504 and 524 are always excluded.')}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
        />
        <SettingsControlGroup>
          <FormField
            control={form.control}
            name='StatusRetryEnabled'
            render={({ field }) => (
              <SettingsSwitchField
                controlId='status-retry-enabled'
                label={t('Retry specific status codes')}
                description={t(
                  'For matching errors, this limit replaces the default. All retries count toward it, excluding the first attempt.'
                )}
                checked={field.value}
                onCheckedChange={field.onChange}
              />
            )}
          />
          {enabled && (
            <SettingsControlChildren className='space-y-5 pb-2'>
              <SettingsFormGrid>
                <FormField
                  control={form.control}
                  name='StatusRetryCodes'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Target status codes')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          placeholder={t('e.g. 401, 403, 429, 500-599')}
                        />
                      </FormControl>
                      <FormDescription>
                        {t(
                          'Use 4xx or 5xx codes and ranges. 504 and 524 are always excluded.'
                        )}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />
                <RetryNumberField
                  name='StatusRetryMax'
                  label={t('Retry limit for matching statuses')}
                />
              </SettingsFormGrid>
              <SettingsFormGrid>
                <FormField
                  control={form.control}
                  name='StatusRetryMode'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Retry timing')}</FormLabel>
                      <FormControl>
                        <NativeSelect className='w-full' {...field}>
                          <NativeSelectOption value='fixed'>
                            {t('Fixed interval')}
                          </NativeSelectOption>
                          <NativeSelectOption value='random'>
                            {t('Random interval within a range')}
                          </NativeSelectOption>
                          <NativeSelectOption value='codex'>
                            {t('Codex-style exponential backoff')}
                          </NativeSelectOption>
                        </NativeSelect>
                      </FormControl>
                      {mode === 'codex' && (
                        <FormDescription>
                          {t(
                            'Starts at 200 ms and doubles with each retry, with ±10% jitter and a 30-second cap.'
                          )}
                        </FormDescription>
                      )}
                      <FormMessage />
                    </FormItem>
                  )}
                />
                {mode === 'fixed' && (
                  <RetryNumberField
                    name='StatusRetryIntervalMs'
                    label={t('Retry interval (ms)')}
                  />
                )}
                {mode === 'random' && (
                  <SettingsFormGrid className='sm:grid-cols-2'>
                    <RetryNumberField
                      name='StatusRetryMinMs'
                      label={t('Minimum interval (ms)')}
                    />
                    <RetryNumberField
                      name='StatusRetryMaxMs'
                      label={t('Maximum interval (ms)')}
                    />
                  </SettingsFormGrid>
                )}
              </SettingsFormGrid>
            </SettingsControlChildren>
          )}
        </SettingsControlGroup>
      </div>
    </SettingsCard>
  )
}
