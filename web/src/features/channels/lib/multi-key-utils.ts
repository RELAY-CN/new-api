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
import {
  MULTI_KEY_STATUS_CONFIG,
  MULTI_KEY_CONFIRM_MESSAGES,
} from '../constants'
import type { ChannelInfo, KeyStatus, MultiKeyConfirmAction } from '../types'

// 渠道详情只含配置，状态表中未记录的行默认启用。始终保留服务端下标。
export function savedKeyRows(info?: ChannelInfo): KeyStatus[] {
  if (!info?.is_multi_key) return []
  return Array.from({ length: info.multi_key_size }, (_, index) => ({
    index,
    status: info.multi_key_status_list?.[index] ?? 1,
    weight: info.multi_key_weight?.[index],
    remark: info.multi_key_remark?.[index],
    max_concurrency: info.multi_key_max_concurrency?.[index],
  }))
}

export function keyLabel(row: { index: number; remark?: string }) {
  return [`#${row.index + 1}`, row.remark].filter(Boolean).join(' ')
}

export function keyMetadataDraft(key?: KeyStatus) {
  return {
    weight: String(key?.weight ?? 1),
    max_concurrency: String(key?.max_concurrency ?? 0),
    remark: key?.remark ?? '',
  }
}

export type KeyMetadataDraft = ReturnType<typeof keyMetadataDraft>

export function parseKeyMetadata(draft: KeyMetadataDraft) {
  const weight = Number(draft.weight)
  const max_concurrency = Number(draft.max_concurrency)
  const remark = draft.remark.trim()
  if (!Number.isInteger(weight) || weight < 1 || weight > 1_000_000) {
    return { error: 'Key weight must be between 1 and 1000000' }
  }
  if (
    !draft.max_concurrency.trim() ||
    !Number.isSafeInteger(max_concurrency) ||
    max_concurrency < 0
  ) {
    return { error: 'Maximum concurrency must be non-negative' }
  }
  if ([...remark].length > 255) {
    return { error: 'Key remark cannot exceed 255 characters' }
  }
  return { data: { weight, max_concurrency, remark } }
}

// 仅在创建抽屉内用密钥和出现次数匹配草稿，提交配置只使用原始行号。
export function multiKeyInputs(text: string, vertex: boolean) {
  let items: unknown[]
  if (vertex) {
    try {
      const parsed: unknown = JSON.parse(text)
      if (!Array.isArray(parsed)) return []
      items = parsed
    } catch {
      // 输入未完成时不显示错误的行，提交时由服务端校验整个 JSON。
      return []
    }
  } else {
    items = text.split('\n')
  }
  const occurrences = new Map<string, number>()
  const rows: { index: number; identity: string }[] = []
  items.forEach((item, index) => {
    const value = typeof item === 'string' ? item.trim() : JSON.stringify(item)
    if (!value) return
    const occurrence = occurrences.get(value) ?? 0
    occurrences.set(value, occurrence + 1)
    rows.push({ index, identity: `${occurrence}:${value}` })
  })
  return rows
}

/**
 * Get status badge configuration for multi-key status
 */
export function getMultiKeyStatusConfig(status: number) {
  return (
    MULTI_KEY_STATUS_CONFIG[status as keyof typeof MULTI_KEY_STATUS_CONFIG] || {
      variant: 'neutral' as const,
      label: 'Unknown',
    }
  )
}

/**
 * Get confirmation message for multi-key action
 */
export function getMultiKeyConfirmMessage(
  action: MultiKeyConfirmAction | null
): string {
  if (!action) return ''

  switch (action.type) {
    case 'delete':
      return MULTI_KEY_CONFIRM_MESSAGES.DELETE
    case 'enable':
      return MULTI_KEY_CONFIRM_MESSAGES.ENABLE
    case 'disable':
      return MULTI_KEY_CONFIRM_MESSAGES.DISABLE
    case 'enable-all':
      return MULTI_KEY_CONFIRM_MESSAGES.ENABLE_ALL
    case 'disable-all':
      return MULTI_KEY_CONFIRM_MESSAGES.DISABLE_ALL
    case 'delete-disabled':
      return MULTI_KEY_CONFIRM_MESSAGES.DELETE_DISABLED
    default:
      return ''
  }
}

/**
 * Check if action is destructive
 */
export function isDestructiveAction(
  action: MultiKeyConfirmAction | null
): boolean {
  if (!action) return false
  return (
    action.type === 'delete' ||
    action.type === 'delete-disabled' ||
    action.type === 'disable-all'
  )
}
