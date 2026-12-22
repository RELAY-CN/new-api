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
import { AlertTriangle, Info } from 'lucide-react'
import { type ReactNode, useId, useState } from 'react'
import { type UseFormReturn, useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { Field, FieldGroup, FieldLabel } from '@/components/ui/field'
import { Label } from '@/components/ui/label'
import {
  Popover,
  PopoverContent,
  PopoverTitle,
  PopoverTrigger,
} from '@/components/ui/popover'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { ChannelHealthSource } from '@/features/system-settings/request-policies/related-policy-link'
import { cn } from '@/lib/utils'

import {
  CHANNEL_TYPE_TASK_PLUGIN,
  CHAT_TO_IMAGE_CHANNEL_TYPES,
  MODEL_FETCHABLE_TYPES,
} from '../constants'
import type { ChannelFormValues } from '../lib/channel-form'
import {
  getClientHeaderPresetState,
  setClientHeaderPreset,
  type ClientHeaderPreset,
} from '../lib/client-header-presets'
import {
  getHeaderPassthroughState,
  setHeaderPassthrough,
} from '../lib/header-passthrough'
import { supportsResponsesWebSocket } from '../lib/responses-websocket'
import type { PassthroughKind } from './dialogs/passthrough-warning-dialog'

type ChannelQuickOptionsProps = {
  channelType: number
  /** Overrides the channel type rule, e.g. for a plugin with relay routes. */
  modelFetchable?: boolean
  /** Overrides the channel type rule, e.g. for a plugin that can serve it. */
  responsesWebsocket?: boolean
  sensitiveLocked: boolean
  disabled: boolean
  /** 表单内显示标题和说明入口，宽屏抽屉顶部只显示控件。 */
  layout?: 'stacked' | 'inline'
  /** Required when rendered outside the form provider, e.g. in the drawer header. */
  form?: UseFormReturn<ChannelFormValues>
  /**
   * Asks the user to acknowledge the consequences before a passthrough option
   * is switched on. Resolves `false` when they decline; switching off never asks.
   */
  confirmEnablePassthrough: (kind: PassthroughKind) => Promise<boolean>
}

type QuickOption = {
  key: string
  label: string
  description: ReactNode
  checked: boolean
  onCheckedChange: (value: boolean) => void
  disabled: boolean
  /** Shows the switch in the warning color while it is on. */
  warnWhenOn?: boolean
}

const WARNING_SWITCH_CLASS = 'data-checked:bg-warning'

export function ChannelQuickOptions(props: ChannelQuickOptionsProps) {
  const { t } = useTranslation()
  const id = useId()
  const formContext = useFormContext<ChannelFormValues>()
  const form = props.form ?? formContext
  const [
    passthrough,
    headerOverride,
    autoBan,
    modelCheck,
    websocket,
    chatToImage,
    noChargeEmptyFailure,
  ] = useWatch({
    control: form.control,
    name: [
      'pass_through_body_enabled',
      'header_override',
      'auto_ban',
      'upstream_model_update_check_enabled',
      'responses_websocket_enabled',
      'chat_to_image_enabled',
      'no_charge_empty_failure',
    ],
  })
  const [noChargeConfirmOpen, setNoChargeConfirmOpen] = useState(false)
  const sensitiveDisabled = props.sensitiveLocked || props.disabled
  const setOption = (
    name:
      | 'pass_through_body_enabled'
      | 'upstream_model_update_check_enabled'
      | 'responses_websocket_enabled'
      | 'chat_to_image_enabled'
      | 'no_charge_empty_failure',
    value: boolean
  ) => form.setValue(name, value, { shouldDirty: true, shouldValidate: true })
  // The header switch is a shortcut for the "*" rule in Request Header
  // Override, so it reads and writes that JSON instead of a separate flag.
  const headerPassthroughState = getHeaderPassthroughState(headerOverride)
  const applyHeaderPassthrough = (value: boolean) =>
    form.setValue(
      'header_override',
      setHeaderPassthrough(form.getValues('header_override'), value),
      { shouldDirty: true, shouldValidate: true }
    )
  const presetItems = [
    { value: 'none', label: t('None') },
    { value: 'codex', label: t('Codex') },
    { value: 'claude-code', label: t('Claude') },
    { value: 'antigravity', label: t('Antigravity') },
  ] as const
  const activePreset = presetItems.find(
    ({ value }) =>
      value !== 'none' &&
      getClientHeaderPresetState(headerOverride, value) === 'enabled'
  )?.value
  const applyClientHeaderPreset = (
    value: ClientHeaderPreset | 'none' | null
  ) => {
    const preset = value === 'none' ? activePreset : value
    if (!preset || preset === 'none') return
    form.setValue(
      'header_override',
      setClientHeaderPreset(
        form.getValues('header_override'),
        preset,
        value !== 'none'
      ),
      { shouldDirty: true, shouldValidate: true }
    )
  }

  const showRequestOptions = props.channelType !== CHANNEL_TYPE_TASK_PLUGIN
  const options: QuickOption[] = []
  if (showRequestOptions) {
    options.push({
      key: 'passthrough-headers',
      label: t('Pass Through Request Headers'),
      description:
        headerPassthroughState === 'invalid'
          ? t('Fix the Request Header Override JSON first')
          : t(
              'Enable when the upstream needs client information from Codex or Claude Code headers; may expose client information'
            ),
      checked: headerPassthroughState === 'enabled',
      onCheckedChange: (value) => {
        if (!value) {
          applyHeaderPassthrough(false)
          return
        }
        void props.confirmEnablePassthrough('headers').then((confirmed) => {
          if (confirmed) applyHeaderPassthrough(true)
        })
      },
      disabled: sensitiveDisabled || headerPassthroughState === 'invalid',
    })
    options.push({
      key: 'passthrough',
      label: t('Pass Through Body'),
      description: t(
        'Preserve upstream-specific fields when API formats match; bypasses model redirect, parameter override and format conversion'
      ),
      checked: passthrough === true,
      onCheckedChange: (value) => {
        if (!value) {
          setOption('pass_through_body_enabled', false)
          return
        }
        void props.confirmEnablePassthrough('body').then((confirmed) => {
          if (confirmed) setOption('pass_through_body_enabled', true)
        })
      },
      disabled: sensitiveDisabled,
    })
  }

  // Waiving these failures leaves the operator paying any upstream charge for
  // them, so switching it on needs the same acknowledgement as passthrough.
  const noChargeConfirmDialog = (
    <ConfirmDialog
      open={noChargeConfirmOpen}
      onOpenChange={setNoChargeConfirmOpen}
      title={
        <span className='text-destructive flex items-center gap-2'>
          <AlertTriangle className='size-5 shrink-0' aria-hidden='true' />
          {t("Don't charge failures without output?")}
        </span>
      }
      desc={
        <div className='text-destructive space-y-1 text-sm font-semibold'>
          {/* Repeated on purpose so the risk is not skimmed past. */}
          {[0, 1, 2].map((line) => (
            <p key={line} aria-hidden={line > 0 || undefined}>
              {t('The upstream may still bill; you cover the loss yourself')}
            </p>
          ))}
        </div>
      }
      confirmText={t('OK, I understand the risk of loss')}
      destructive
      handleConfirm={() => {
        setOption('no_charge_empty_failure', true)
        setNoChargeConfirmOpen(false)
      }}
    />
  )
  options.push({
    key: 'auto-ban',
    label: t('Auto-disable channel'),
    description: <ChannelHealthSource autoBan={(autoBan ?? 1) === 1} />,
    checked: (autoBan ?? 1) === 1,
    onCheckedChange: (value) =>
      form.setValue('auto_ban', value ? 1 : 0, {
        shouldDirty: true,
        shouldValidate: true,
      }),
    disabled: props.disabled,
  })
  if (props.modelFetchable ?? MODEL_FETCHABLE_TYPES.has(props.channelType)) {
    options.push({
      key: 'model-check',
      label: t('Detect model updates'),
      description: t('Check for new upstream models'),
      checked: modelCheck === true,
      onCheckedChange: (value) =>
        setOption('upstream_model_update_check_enabled', value),
      disabled: sensitiveDisabled,
    })
  }
  if (
    props.responsesWebsocket ??
    supportsResponsesWebSocket(props.channelType)
  ) {
    options.push({
      key: 'websocket',
      label: t('Responses WebSocket'),
      description: t('Requires upstream WebSocket support'),
      checked: websocket === true,
      onCheckedChange: (value) =>
        setOption('responses_websocket_enabled', value),
      disabled: sensitiveDisabled,
    })
  }

  if (CHAT_TO_IMAGE_CHANNEL_TYPES.has(props.channelType)) {
    options.push({
      key: 'chat-to-image',
      label: t('Chat to Images'),
      description: t(
        'For image models, send the last user message to the image generation or edit endpoint. Body passthrough disables conversion.'
      ),
      checked: chatToImage === true,
      onCheckedChange: (value) => setOption('chat_to_image_enabled', value),
      disabled: sensitiveDisabled || passthrough === true,
    })
  }

  // 渠道少一个可选开关时，利用预设下方的空间，保持两组同类开关纵向对齐。
  const pairWithPreset = showRequestOptions && options.length % 2 === 0
  if (showRequestOptions) {
    const noChargeOption: QuickOption = {
      key: 'no-charge-empty-failure',
      label: t("Don't charge failures without output"),
      description: t(
        'Users are not charged when the upstream returns nothing. If the upstream still bills, you pay.'
      ),
      checked: noChargeEmptyFailure === true,
      warnWhenOn: true,
      onCheckedChange: (value) => {
        if (value) {
          setNoChargeConfirmOpen(true)
          return
        }
        setOption('no_charge_empty_failure', false)
      },
      disabled: sensitiveDisabled,
    }
    if (pairWithPreset) options.unshift(noChargeOption)
    else options.push(noChargeOption)
  }

  const inline = props.layout === 'inline'
  const invalidHeaders =
    showRequestOptions && headerPassthroughState === 'invalid'
  return (
    <>
      <section
        role='group'
        aria-label={t('Quick options')}
        className={cn(
          'min-w-0',
          inline ? 'max-w-full' : 'border-border/60 border-t pt-3 pb-2'
        )}
      >
        {!inline && (
          <div className='mb-1.5 flex items-center gap-1'>
            <h3 className='text-sm font-semibold'>{t('Quick options')}</h3>
            <Popover>
              <PopoverTrigger
                render={
                  <Button
                    type='button'
                    variant='ghost'
                    size='icon'
                    className='text-muted-foreground size-6'
                    aria-label={t('Details')}
                  />
                }
              >
                <Info className='size-3.5' aria-hidden='true' />
              </PopoverTrigger>
              <PopoverContent
                align='start'
                className='max-h-(--available-height) w-[min(22rem,calc(100vw-2rem))] overflow-y-auto p-3'
              >
                <PopoverTitle>{t('Quick options')}</PopoverTitle>
                {options.map((option) => (
                  <div key={option.key} className='text-xs leading-relaxed'>
                    <p className='font-medium'>{option.label}</p>
                    <p className='text-muted-foreground'>
                      {option.description}
                    </p>
                  </div>
                ))}
              </PopoverContent>
            </Popover>
          </div>
        )}
        <FieldGroup
          className={cn(
            'border-border/60 bg-muted/30 @container-normal/field-group grid w-fit max-w-full auto-cols-max grid-flow-col items-center gap-x-3 gap-y-0 overflow-x-auto rounded-lg border px-3 py-1.5',
            showRequestOptions && 'grid-rows-2',
            inline && 'gap-x-6'
          )}
        >
          {showRequestOptions && (
            <Field
              orientation={pairWithPreset ? 'horizontal' : 'vertical'}
              className={cn(
                'w-auto',
                pairWithPreset
                  ? 'justify-between gap-2'
                  : 'border-border/70 row-span-2 justify-center gap-1 border-r pr-3'
              )}
            >
              <FieldLabel
                htmlFor={`${id}-preset`}
                className='text-muted-foreground text-xs'
              >
                {t('Request header preset')}
              </FieldLabel>
              <Select<ClientHeaderPreset | 'none'>
                items={presetItems}
                value={activePreset ?? 'none'}
                disabled={sensitiveDisabled || invalidHeaders}
                onValueChange={applyClientHeaderPreset}
              >
                <SelectTrigger
                  id={`${id}-preset`}
                  size='sm'
                  className='bg-background min-w-28 text-xs'
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent align='start' alignItemWithTrigger={false}>
                  <SelectGroup>
                    {presetItems.map((item) => (
                      <SelectItem key={item.value} value={item.value}>
                        {item.label}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
            </Field>
          )}
          {options.map((option) => (
            <div
              key={option.key}
              title={
                typeof option.description === 'string'
                  ? option.description
                  : undefined
              }
              className={cn(
                'flex min-h-8 items-center gap-2 rounded-md',
                option.warnWhenOn &&
                  option.checked &&
                  'bg-warning/10 ring-warning/20 ring-1'
              )}
            >
              <Switch
                id={`${id}-${option.key}`}
                aria-description={
                  typeof option.description === 'string'
                    ? option.description
                    : undefined
                }
                size='sm'
                checked={option.checked}
                onCheckedChange={option.onCheckedChange}
                disabled={option.disabled}
                className={option.warnWhenOn ? WARNING_SWITCH_CLASS : undefined}
              />
              <Label
                htmlFor={`${id}-${option.key}`}
                className='flex-1 cursor-pointer self-stretch text-xs whitespace-nowrap peer-data-disabled:cursor-not-allowed peer-data-disabled:opacity-60'
              >
                {option.label}
              </Label>
            </div>
          ))}
        </FieldGroup>
        {invalidHeaders && (
          <p className='text-destructive mt-1 text-xs' role='alert'>
            {t('Fix the Request Header Override JSON first')}
          </p>
        )}
      </section>
      {noChargeConfirmDialog}
    </>
  )
}
