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
import { useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import * as z from 'zod'

import { JsonCodeEditor } from '@/components/json-code-editor'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
} from '@/components/ui/form'

import {
  SettingsForm,
  SettingsSwitchField,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useSettingsForm } from '../hooks/use-settings-form'
import { useUpdateOption } from '../hooks/use-update-option'

const clientRuleSchema = z
  .object({
    originator: z.string().nullable().optional(),
    ua_contains: z.array(z.string()).nullable().optional(),
  })
  .strict()
  .refine((rule) => {
    const markers = rule.ua_contains ?? []
    return (
      markers.every((marker) => marker.trim().length > 0) &&
      (Boolean(rule.originator?.trim()) || markers.length > 0)
    )
  }, 'Invalid downstream client policy')

const clientPolicySchema = z
  .object({
    enabled: z.boolean(),
    allow: z.array(clientRuleSchema).nullable().optional(),
    deny: z.array(clientRuleSchema).nullable().optional(),
  })
  .strict()

type ClientRule = z.infer<typeof clientRuleSchema>
type ClientPolicy = z.infer<typeof clientPolicySchema>

type ClientPreset = {
  label: string
  marker: string
  originator?: string
}

const CLIENTS: ClientPreset[] = [
  {
    label: 'Codex',
    originator: 'codex_cli_rs',
    marker: 'codex_cli_rs/',
  },
  { label: 'Claude Code', marker: 'claude-cli/' },
  { label: 'Magpie', marker: 'magpie/' },
  { label: 'Antigravity', marker: 'antigravity/' },
  { label: 'ZCode', marker: 'zcode/' },
  { label: 'OpenCode', marker: 'opencode/' },
  { label: 'Pi', marker: 'pi/' },
  { label: 'DeepSeek H', marker: 'deepseek-harness/' },
]

const policySchema = z.object({
  downstream_client_policy: z
    .string()
    .refine(parsePolicy, 'Invalid downstream client policy'),
})

type PolicyFormValues = z.infer<typeof policySchema>

type DownstreamClientSectionProps = {
  defaultValues: {
    'global.downstream_client_policy': string
  }
}

function parsePolicy(value: string): ClientPolicy | undefined {
  try {
    const result = clientPolicySchema.safeParse(JSON.parse(value))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}

function matchesClientMarker(marker: string, client: ClientPreset): boolean {
  return marker.trim().toLowerCase().startsWith(client.marker)
}

function matchesClient(rule: ClientRule, client: ClientPreset): boolean {
  return Boolean(
    (client.originator &&
      rule.originator?.trim().toLowerCase() === client.originator) ||
    rule.ua_contains?.some((marker) => matchesClientMarker(marker, client))
  )
}

function updateClientRules(
  policy: ClientPolicy,
  list: 'allow' | 'deny',
  client: ClientPreset,
  selected: boolean
): ClientRule[] {
  const current = policy[list] ?? []
  if (selected) {
    return [
      ...current,
      { originator: client.originator, ua_contains: [client.marker] },
    ]
  }
  // 白名单整条匹配，黑名单的各条件独立生效，取消一个客户端时要保留其他拒绝条件。
  if (list === 'allow') {
    return current.filter((rule) => !matchesClient(rule, client))
  }
  return current.flatMap((rule) => {
    if (!matchesClient(rule, client)) return [rule]
    const remaining = { ...rule }
    if (remaining.originator?.trim().toLowerCase() === client.originator) {
      delete remaining.originator
    }
    remaining.ua_contains = rule.ua_contains?.filter(
      (marker) => !matchesClientMarker(marker, client)
    )
    if (!remaining.ua_contains?.length) delete remaining.ua_contains
    return remaining.originator?.trim() || remaining.ua_contains
      ? [remaining]
      : []
  })
}

export function DownstreamClientSection({
  defaultValues,
}: DownstreamClientSectionProps) {
  const { t } = useTranslation()
  const updateOption = useUpdateOption()
  const { form, handleSubmit } = useSettingsForm<PolicyFormValues>({
    resolver: zodResolver(policySchema),
    defaultValues: {
      downstream_client_policy:
        defaultValues['global.downstream_client_policy'],
    },
    onSubmit: async (values) => {
      await updateOption.mutateAsync({
        key: 'global.downstream_client_policy',
        value: values.downstream_client_policy,
      })
    },
  })

  const value = useWatch({
    control: form.control,
    name: 'downstream_client_policy',
  })
  const policy = parsePolicy(value)

  const changePolicy = (next: ClientPolicy) => {
    form.setValue('downstream_client_policy', JSON.stringify(next, null, 2), {
      shouldDirty: true,
      shouldValidate: true,
    })
  }

  return (
    <SettingsSection title={t('Downstream Client Restrictions')}>
      <Form {...form}>
        <SettingsForm onSubmit={handleSubmit}>
          <SettingsPageFormActions
            onSave={handleSubmit}
            isSaveDisabled={!policy}
            isSaving={updateOption.isPending}
            saveLabel='Save client restrictions'
          />
          <SettingsSwitchField
            controlId='downstream-client-enabled'
            label={t('Enable downstream client restrictions')}
            description={t(
              'Restrictions check Originator and User-Agent after token authentication. These headers can be changed by clients.'
            )}
            checked={policy?.enabled ?? false}
            disabled={!policy}
            onCheckedChange={(enabled) =>
              policy && changePolicy({ ...policy, enabled })
            }
          />
          <p className='text-muted-foreground text-sm'>
            {t(
              'Blacklist rules take priority. An empty whitelist allows all other clients.'
            )}
          </p>
          {(['allow', 'deny'] as const).map((list) => (
            <fieldset key={list} className='min-w-0 space-y-2'>
              <legend className='text-sm leading-none font-medium'>
                {list === 'allow' ? t('Whitelist') : t('Blacklist')}
              </legend>
              <div className='grid gap-3 sm:grid-cols-2 lg:grid-cols-3'>
                {CLIENTS.map((client) => (
                  <label
                    key={client.marker}
                    className='flex min-h-10 items-center gap-2 rounded-md border px-3 py-2 text-sm'
                  >
                    <Checkbox
                      checked={
                        policy?.[list]?.some((rule) =>
                          matchesClient(rule, client)
                        ) ?? false
                      }
                      disabled={!policy?.enabled}
                      onCheckedChange={(checked) =>
                        policy &&
                        changePolicy({
                          ...policy,
                          [list]: updateClientRules(
                            policy,
                            list,
                            client,
                            checked === true
                          ),
                        })
                      }
                    />
                    <span>{t(client.label)}</span>
                  </label>
                ))}
              </div>
            </fieldset>
          ))}
          <FormField
            control={form.control}
            name='downstream_client_policy'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Downstream client policy')}</FormLabel>
                <FormControl>
                  <JsonCodeEditor
                    value={field.value}
                    onChange={field.onChange}
                    name={field.name}
                    onBlur={field.onBlur}
                    textareaRef={field.ref}
                    ariaLabel={t('Downstream client policy')}
                    aria-invalid={!policy}
                  />
                </FormControl>
                {!policy && (
                  <p role='alert' className='text-destructive text-sm'>
                    {t('Invalid downstream client policy')}
                  </p>
                )}
              </FormItem>
            )}
          />
        </SettingsForm>
      </Form>
    </SettingsSection>
  )
}
