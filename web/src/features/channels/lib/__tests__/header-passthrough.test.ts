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
import { describe, expect, test } from 'vitest'

import {
  CLIENT_HEADER_PRESETS,
  getClientHeaderPresetState,
  setClientHeaderPreset,
} from '../client-header-presets'
import {
  getHeaderPassthroughState,
  setHeaderPassthrough,
} from '../header-passthrough'

describe('getHeaderPassthroughState', () => {
  test.each([
    ['undefined', undefined, 'disabled'],
    ['empty string', '', 'disabled'],
    ['whitespace only', '  \n', 'disabled'],
    ['empty object', '{}', 'disabled'],
    ['object without wildcard', '{"X-Foo":"bar"}', 'disabled'],
    ['regex rule only', '{"re:^X-Trace-.*$": true}', 'disabled'],
    ['wildcard with boolean value', '{"*": true}', 'enabled'],
    ['wildcard with empty string value', '{"*": ""}', 'enabled'],
    ['padded wildcard key', '{" * ": true}', 'enabled'],
    ['wildcard among other rules', '{"X-Foo":"bar","*":true}', 'enabled'],
    ['invalid JSON', '{"*": tru', 'invalid'],
    ['JSON array', '["*"]', 'invalid'],
    ['JSON string', '"*"', 'invalid'],
  ] as const)('reports %s as %s', (_label, headerOverride, expected) => {
    expect(getHeaderPassthroughState(headerOverride)).toBe(expected)
  })
})

describe('setHeaderPassthrough', () => {
  test('enabling on an empty field writes the wildcard rule alone', () => {
    expect(JSON.parse(setHeaderPassthrough('', true))).toEqual({ '*': true })
    expect(JSON.parse(setHeaderPassthrough(undefined, true))).toEqual({
      '*': true,
    })
  })

  test('enabling keeps existing overrides and lists the wildcard first', () => {
    const next = setHeaderPassthrough(
      '{"Authorization":"Bearer {api_key}","X-Foo":"{client_header:X-Foo}"}',
      true
    )
    expect(JSON.parse(next)).toEqual({
      '*': true,
      Authorization: 'Bearer {api_key}',
      'X-Foo': '{client_header:X-Foo}',
    })
    expect(Object.keys(JSON.parse(next))[0]).toBe('*')
  })

  test('enabling when already enabled normalizes a padded key to "*"', () => {
    expect(JSON.parse(setHeaderPassthrough('{" * ": ""}', true))).toEqual({
      '*': true,
    })
  })

  test('disabling removes only the wildcard rule and keeps other entries', () => {
    const next = setHeaderPassthrough(
      '{"*": true, "re:^X-Trace-.*$": true, "X-Foo": "bar"}',
      false
    )
    expect(JSON.parse(next)).toEqual({
      're:^X-Trace-.*$': true,
      'X-Foo': 'bar',
    })
  })

  test('disabling the last rule clears the field to an empty string', () => {
    expect(setHeaderPassthrough('{"*": true}', false)).toBe('')
    expect(setHeaderPassthrough('', false)).toBe('')
  })

  test('invalid JSON is returned unchanged in both directions', () => {
    expect(setHeaderPassthrough('{"*": tru', true)).toBe('{"*": tru')
    expect(setHeaderPassthrough('{"*": tru', false)).toBe('{"*": tru')
  })

  test('output is pretty-printed with two-space indentation', () => {
    expect(setHeaderPassthrough('', true)).toBe('{\n  "*": true\n}')
  })
})

describe('client header presets', () => {
  test.each([
    ['codex', 'Originator', 'X-App'],
    ['claude-code', 'X-App', 'Version'],
    ['antigravity', 'user-agent', 'X-Goog-Api-Client'],
  ] as const)(
    'enabling %s replaces only its own header names',
    (preset, key, custom) => {
      const original = JSON.stringify({ [key]: 'old', [custom]: 'business' })
      const next = setClientHeaderPreset(original, preset, true)

      expect(JSON.parse(next)).toEqual({
        [custom]: 'business',
        ...CLIENT_HEADER_PRESETS[preset],
      })
      expect(getClientHeaderPresetState(next, preset)).toBe('enabled')
      expect(JSON.parse(setClientHeaderPreset(next, preset, false))).toEqual({
        [custom]: 'business',
      })
    }
  )

  test('keeps an individually configured header even if its value matches another preset', () => {
    const original = '{"anthropic-version":"2023-06-01"}'
    const next = setClientHeaderPreset(original, 'codex', true)

    expect(JSON.parse(next)['anthropic-version']).toBe('2023-06-01')
  })

  test('recognizes padded names on reload and clears them when switching presets', () => {
    const { version, ...rest } = CLIENT_HEADER_PRESETS.codex
    const headers = JSON.stringify({
      ...rest,
      ' Version ': version,
    })
    expect(getClientHeaderPresetState(headers, 'codex')).toBe('enabled')
    expect(
      JSON.parse(setClientHeaderPreset(headers, 'claude-code', true))
    ).toEqual(CLIENT_HEADER_PRESETS['claude-code'])
  })

  test('reapplying a preset resolves duplicate names regardless of their order', () => {
    const headers = JSON.stringify({
      ...CLIENT_HEADER_PRESETS.codex,
      Originator: 'old',
    })
    expect(getClientHeaderPresetState(headers, 'codex')).toBe('disabled')
    expect(JSON.parse(setClientHeaderPreset(headers, 'codex', true))).toEqual(
      CLIENT_HEADER_PRESETS.codex
    )
  })

  test('enabling Codex headers preserves custom overrides', () => {
    const next = setClientHeaderPreset('{"X-Foo":"bar"}', 'codex', true)

    expect(JSON.parse(next)).toEqual({
      'X-Foo': 'bar',
      ...CLIENT_HEADER_PRESETS.codex,
    })
    expect(getClientHeaderPresetState(next, 'codex')).toBe('enabled')
    expect(getClientHeaderPresetState(next, 'claude-code')).toBe('disabled')
  })

  test('switching to Claude headers removes the Codex preset', () => {
    const codex = setClientHeaderPreset('{"X-Foo":"bar"}', 'codex', true)
    const claude = setClientHeaderPreset(codex, 'claude-code', true)

    expect(JSON.parse(claude)).toEqual({
      'X-Foo': 'bar',
      ...CLIENT_HEADER_PRESETS['claude-code'],
    })
    expect(getClientHeaderPresetState(claude, 'codex')).toBe('disabled')
    expect(getClientHeaderPresetState(claude, 'claude-code')).toBe('enabled')
  })

  test('switching from Codex to Antigravity removes Codex-only headers', () => {
    const codex = setClientHeaderPreset('{"*":true}', 'codex', true)
    const next = setClientHeaderPreset(codex, 'antigravity', true)

    expect(JSON.parse(next)).toEqual({
      '*': true,
      ...CLIENT_HEADER_PRESETS.antigravity,
    })
  })

  test('disabling a preset keeps unrelated overrides', () => {
    const enabled = setClientHeaderPreset('{"X-Foo":"bar"}', 'codex', true)
    const disabled = setClientHeaderPreset(enabled, 'codex', false)

    expect(JSON.parse(disabled)).toEqual({ 'X-Foo': 'bar' })
    expect(getClientHeaderPresetState(disabled, 'codex')).toBe('disabled')
  })

  test('disabling a preset keeps a different preset value with the same header name', () => {
    const headers = JSON.stringify({
      ...CLIENT_HEADER_PRESETS.codex,
      'x-app': 'cli',
    })
    const disabled = setClientHeaderPreset(headers, 'claude-code', false)

    expect(JSON.parse(disabled)).toEqual(CLIENT_HEADER_PRESETS.codex)
  })

  test('disabling an inactive preset does not remove the active preset', () => {
    const claude = JSON.stringify(CLIENT_HEADER_PRESETS['claude-code'])
    const unchanged = setClientHeaderPreset(claude, 'codex', false)

    expect(JSON.parse(unchanged)).toEqual(CLIENT_HEADER_PRESETS['claude-code'])
  })

  test('invalid JSON remains invalid and is not rewritten', () => {
    const invalid = '{"User-Agent":'

    expect(setClientHeaderPreset(invalid, 'codex', true)).toBe(invalid)
    expect(getClientHeaderPresetState(invalid, 'codex')).toBe('invalid')
  })
})
