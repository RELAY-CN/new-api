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
import { zodResolver } from '@hookform/resolvers/zod'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { ErrorState } from '@/components/error-state'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { FingerprintControls } from '@/features/channels/components/fingerprint-options'
import { fingerprintOptionsSchema } from '@/features/channels/types'
import { handleServerError } from '@/lib/handle-server-error'

import {
  SettingsControlGroup,
  SettingsForm,
  SettingsSwitchField,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useSettingsForm } from '../hooks/use-settings-form'
import { safeJsonParse } from '../utils/json-parser'
import { safeNumberFieldProps } from '../utils/numeric-field'
import type { FingerprintSettings } from './defaults'
import { ScheduledTestTargets } from './scheduled-test-targets'
import { useSavePolicy } from './use-save-policy'

export function FingerprintSection(props: {
  defaultValues: FingerprintSettings
}) {
  const { t } = useTranslation()
  const save = useSavePolicy()
  const defaults = props.defaultValues
  const schema = z.object({
    monitor_setting: z.object({
      auto_test_fingerprint_enabled: z.boolean(),
      auto_test_fingerprint_minutes: z
        .number()
        .int()
        .min(1, t('Interval must be at least 1 minute')),
      fingerprint_test_concurrency: z
        .number()
        .int()
        .min(1, t('Channel test concurrency must be between 1 and 32'))
        .max(32, t('Channel test concurrency must be between 1 and 32')),
      fingerprint_test_targets: z.string(),
      fingerprint_options: z.string(),
    }),
  })
  const { form, handleSubmit, isSubmitting } = useSettingsForm<
    z.infer<typeof schema>
  >({
    resolver: zodResolver(schema),
    defaultValues: {
      monitor_setting: {
        auto_test_fingerprint_enabled:
          defaults['monitor_setting.auto_test_fingerprint_enabled'],
        auto_test_fingerprint_minutes:
          defaults['monitor_setting.auto_test_fingerprint_minutes'],
        fingerprint_test_concurrency:
          defaults['monitor_setting.fingerprint_test_concurrency'],
        fingerprint_test_targets:
          defaults['monitor_setting.fingerprint_test_targets'],
        fingerprint_options: defaults['monitor_setting.fingerprint_options'],
      },
    },
    onSubmit: async (_, changes) => {
      await save.mutateAsync(
        Object.fromEntries(
          Object.entries(changes).map(([key, value]) => [key, String(value)])
        )
      )
    },
  })

  const submit = (event?: React.FormEvent<HTMLFormElement>) => {
    void handleSubmit(event).catch(handleServerError)
  }
  return (
    <SettingsSection title={t('Dubias fingerprint detection')}>
      <Form {...form}>
        <SettingsForm onSubmit={submit}>
          <SettingsPageFormActions onSave={submit} isSaving={isSubmitting} />
          <SettingsControlGroup>
            <FormField
              control={form.control}
              name='monitor_setting.auto_test_fingerprint_enabled'
              render={({ field }) => (
                <SettingsSwitchField
                  controlId={field.name}
                  label={t('Scheduled fingerprint tests')}
                  checked={field.value}
                  onCheckedChange={field.onChange}
                />
              )}
            />
            <FormField
              control={form.control}
              name='monitor_setting.fingerprint_test_targets'
              render={({ field }) => (
                <ScheduledTestTargets
                  fingerprint
                  value={field.value}
                  onChange={field.onChange}
                />
              )}
            />
          </SettingsControlGroup>
          <FormField
            control={form.control}
            name='monitor_setting.auto_test_fingerprint_minutes'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Test interval (minutes)')}</FormLabel>
                <FormControl>
                  <Input
                    type='number'
                    min={1}
                    step={1}
                    {...safeNumberFieldProps(field)}
                  />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
          <FormField
            control={form.control}
            name='monitor_setting.fingerprint_test_concurrency'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Channel test concurrency')}</FormLabel>
                <FormControl>
                  <Input
                    type='number'
                    min={1}
                    max={32}
                    step={1}
                    {...safeNumberFieldProps(field)}
                  />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
          <SettingsControlGroup>
            <h3 className='pt-2 text-sm font-medium'>
              {t('Fingerprint settings')}
            </h3>
            <FormField
              control={form.control}
              name='monitor_setting.fingerprint_options'
              render={({ field }) => {
                const options = fingerprintOptionsSchema.safeParse(
                  safeJsonParse(field.value)
                )
                if (!options.success) {
                  return <ErrorState title={t('Invalid parameters')} />
                }
                return (
                  <FingerprintControls
                    value={options.data}
                    onChange={(next) => field.onChange(JSON.stringify(next))}
                  />
                )
              }}
            />
          </SettingsControlGroup>
        </SettingsForm>
      </Form>
    </SettingsSection>
  )
}
