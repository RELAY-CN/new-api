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

export type ClientHeaderPreset = 'codex' | 'claude-code'
export type ClientHeaderPresetState = 'enabled' | 'disabled' | 'invalid'

export const CLIENT_HEADER_PRESETS: Record<
  ClientHeaderPreset,
  Record<string, string>
> = {
  // 预设写入静态身份字段，覆盖适配器默认头以满足上游客户端指纹校验。
  // Codex 窗口 ID 优先沿用真实客户端值，缺失时由其他 x-codex 头完成指纹识别。
  // shortcut: 版本值跟随当前 Sub2API 校验，升级上游客户端后需要同步。
  codex: {
    originator: 'codex_cli_rs',
    'User-Agent': 'codex_cli_rs/0.177.3 (Ubuntu 22.4.0; x86_64) xterm-256color',
    version: '0.177.3',
    'x-codex-beta-features': 'responses_websockets_v2',
    'x-codex-window-id': '{client_header:x-codex-window-id}',
  },
  'claude-code': {
    'User-Agent': 'claude-cli/2.1.321 (external, cli)',
    'x-app': 'cli',
    'anthropic-version': '2023-06-01',
    'anthropic-beta': 'claude-code-20250219',
  },
}

function parseHeaderOverrideObject(
  headerOverride: string | undefined
): Record<string, unknown> | null {
  const trimmed = headerOverride?.trim()
  if (!trimmed) return {}
  try {
    const parsed: unknown = JSON.parse(trimmed)
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return parsed as Record<string, unknown>
    }
  } catch {
    // Invalid JSON cannot be edited structurally.
  }
  return null
}

function hasHeaderValue(
  headers: Record<string, unknown>,
  name: string,
  value: string
): boolean {
  const entry = Object.entries(headers).find(
    ([key]) => key.toLowerCase() === name.toLowerCase()
  )
  return entry?.[1] === value
}

function removeHeaderNames(
  headers: Record<string, unknown>,
  names: Iterable<string>
): Record<string, unknown> {
  const namesLower = new Set([...names].map((name) => name.toLowerCase()))
  return Object.fromEntries(
    Object.entries(headers).filter(
      ([key]) => !namesLower.has(key.toLowerCase())
    )
  )
}

function removePresetHeaders(
  headers: Record<string, unknown>,
  presetHeaders: Record<string, string>
): Record<string, unknown> {
  return Object.fromEntries(
    Object.entries(headers).filter(([key, value]) => {
      const presetEntry = Object.entries(presetHeaders).find(
        ([name]) => name.toLowerCase() === key.toLowerCase()
      )
      return !presetEntry || value !== presetEntry[1]
    })
  )
}

export function getClientHeaderPresetState(
  headerOverride: string | undefined,
  preset: ClientHeaderPreset
): ClientHeaderPresetState {
  const parsed = parseHeaderOverrideObject(headerOverride)
  if (parsed === null) return 'invalid'
  const presetHeaders = CLIENT_HEADER_PRESETS[preset]
  return Object.entries(presetHeaders).every(([name, value]) =>
    hasHeaderValue(parsed, name, value)
  )
    ? 'enabled'
    : 'disabled'
}

/**
 * Writes one static client identity, removing the other identity only when
 * enabling a preset. Unrelated custom header overrides remain in the JSON object.
 */
export function setClientHeaderPreset(
  headerOverride: string | undefined,
  preset: ClientHeaderPreset,
  enabled: boolean
): string {
  const parsed = parseHeaderOverrideObject(headerOverride)
  if (parsed === null) return headerOverride ?? ''

  const presetHeaders = CLIENT_HEADER_PRESETS[preset]
  if (!enabled) {
    const next = removePresetHeaders(parsed, presetHeaders)
    return Object.keys(next).length === 0 ? '' : JSON.stringify(next, null, 2)
  }

  const otherPreset = preset === 'codex' ? 'claude-code' : 'codex'
  const next = {
    ...removeHeaderNames(
      parsed,
      Object.keys(CLIENT_HEADER_PRESETS[otherPreset])
    ),
    ...presetHeaders,
  }

  return Object.keys(next).length === 0 ? '' : JSON.stringify(next, null, 2)
}
