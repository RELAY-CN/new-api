import type { TFunction } from 'i18next'
import { z } from 'zod'

import { parseHttpStatusCodeRules } from '@/lib/http-status-code-rules'

import { defaultRequestPolicySettings as defaults } from './defaults'

const intervalFields = {
  fixed: ['StatusRetryIntervalMs'],
  random: ['StatusRetryMinMs', 'StatusRetryMaxMs'],
  codex: [],
} as const

export function createRoutingPolicySchema(t: TFunction) {
  return z
    .object({
      RetryTimes: z.number().int().min(0).max(99),
      StatusRetryEnabled: z.boolean(),
      StatusRetryCodes: z.string(),
      StatusRetryMax: z.number(),
      StatusRetryMode: z.enum(['fixed', 'random', 'codex']),
      StatusRetryIntervalMs: z.number(),
      StatusRetryMinMs: z.number(),
      StatusRetryMaxMs: z.number(),
      AutomaticRetryStatusCodes: z
        .string()
        .refine(
          (value) => parseHttpStatusCodeRules(value).ok,
          t('Invalid status code rules')
        ),
      channel_affinity_setting: z.object({
        enabled: z.boolean(),
        session_mode: z.enum(['', 'off', 'prefer', 'strict']),
        switch_on_success: z.boolean(),
        keep_on_channel_disabled: z.boolean(),
        max_entries: z.number().int().min(0),
        default_ttl_seconds: z.number().int().min(0),
        rules: z.string().superRefine((value, context) => {
          try {
            const rules: unknown = JSON.parse(value)
            if (!Array.isArray(rules)) {
              context.addIssue({
                code: 'custom',
                message: t('Rules JSON must be an array'),
              })
            }
          } catch {
            context.addIssue({
              code: 'custom',
              message: t('Invalid rules JSON format'),
            })
          }
        }),
      }),
    })
    .superRefine((values, context) => {
      if (!values.StatusRetryEnabled) return
      const codes = parseHttpStatusCodeRules(values.StatusRetryCodes)
      if (
        !codes.ok ||
        codes.ranges.some(({ start }) => start < 400) ||
        !codes.ranges.some(
          ({ start, end }) => start !== end || ![504, 524].includes(start)
        )
      ) {
        context.addIssue({
          code: 'custom',
          path: ['StatusRetryCodes'],
          message: t('Invalid status code rules'),
        })
      }
      if (
        !Number.isInteger(values.StatusRetryMax) ||
        values.StatusRetryMax < 1 ||
        values.StatusRetryMax > 99
      ) {
        context.addIssue({
          code: 'custom',
          path: ['StatusRetryMax'],
          message: t('Enter an integer from 1 to 99'),
        })
      }
      for (const key of intervalFields[values.StatusRetryMode]) {
        if (
          !Number.isInteger(values[key]) ||
          values[key] < 1 ||
          values[key] > 300000
        ) {
          context.addIssue({
            code: 'custom',
            path: [key],
            message: t('Enter an interval from 1 to 300000 ms'),
          })
        }
      }
      if (
        values.StatusRetryMode === 'random' &&
        values.StatusRetryMinMs > values.StatusRetryMaxMs
      ) {
        context.addIssue({
          code: 'custom',
          path: ['StatusRetryMaxMs'],
          message: t('Maximum interval must be at least the minimum'),
        })
      }
    })
}

export type RoutingPolicyFormValues = z.infer<
  ReturnType<typeof createRoutingPolicySchema>
>

export function routingPolicyFormValues(
  options: Record<string, string>
): RoutingPolicyFormValues {
  return {
    RetryTimes: Number(options.RetryTimes),
    StatusRetryEnabled: options.StatusRetryEnabled === 'true',
    StatusRetryCodes: options.StatusRetryCodes ?? defaults.StatusRetryCodes,
    StatusRetryMax: Number(options.StatusRetryMax ?? defaults.StatusRetryMax),
    StatusRetryMode: (options.StatusRetryMode ??
      defaults.StatusRetryMode) as RoutingPolicyFormValues['StatusRetryMode'],
    StatusRetryIntervalMs: Number(
      options.StatusRetryIntervalMs ?? defaults.StatusRetryIntervalMs
    ),
    StatusRetryMinMs: Number(
      options.StatusRetryMinMs ?? defaults.StatusRetryMinMs
    ),
    StatusRetryMaxMs: Number(
      options.StatusRetryMaxMs ?? defaults.StatusRetryMaxMs
    ),
    AutomaticRetryStatusCodes: options.AutomaticRetryStatusCodes,
    channel_affinity_setting: {
      enabled: options['channel_affinity_setting.enabled'] === 'true',
      session_mode: (options['channel_affinity_setting.session_mode'] ||
        '') as RoutingPolicyFormValues['channel_affinity_setting']['session_mode'],
      switch_on_success:
        options['channel_affinity_setting.switch_on_success'] === 'true',
      keep_on_channel_disabled:
        options['channel_affinity_setting.keep_on_channel_disabled'] === 'true',
      max_entries: Number(options['channel_affinity_setting.max_entries']),
      default_ttl_seconds: Number(
        options['channel_affinity_setting.default_ttl_seconds']
      ),
      rules: options['channel_affinity_setting.rules'] || '[]',
    },
  }
}

export function routingPolicyOptions(
  values: RoutingPolicyFormValues
): Record<string, string> {
  return {
    RetryTimes: String(values.RetryTimes),
    StatusRetryEnabled: String(values.StatusRetryEnabled),
    // 只提交生效的字段，切换模式时不覆盖其他已保存的间隔。
    ...(values.StatusRetryEnabled && {
      StatusRetryCodes: parseHttpStatusCodeRules(values.StatusRetryCodes)
        .normalized,
      StatusRetryMax: String(values.StatusRetryMax),
      StatusRetryMode: values.StatusRetryMode,
      ...Object.fromEntries(
        intervalFields[values.StatusRetryMode].map((key) => [
          key,
          String(values[key]),
        ])
      ),
    }),
    AutomaticRetryStatusCodes: values.AutomaticRetryStatusCodes,
    ...Object.fromEntries(
      Object.entries(values.channel_affinity_setting).map(([key, value]) => [
        `channel_affinity_setting.${key}`,
        String(value),
      ])
    ),
  }
}
