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
import { expect, test } from 'vitest'

import en from '../locales/en.json'
import fr from '../locales/fr.json'
import ja from '../locales/ja.json'
import ru from '../locales/ru.json'
import vi from '../locales/vi.json'
import zhTW from '../locales/zh-TW.json'
import zh from '../locales/zh.json'

test.each([
  ['en', en, 'Timing'],
  ['fr', fr, 'Durée'],
  ['ja', ja, '所要時間'],
  ['ru', ru, 'Длительность'],
  ['vi', vi, 'Thời lượng'],
  ['zh', zh, '耗时'],
  ['zh-TW', zhTW, '耗時'],
] as const)(
  '%s distinguishes request duration from its timestamp',
  (_language, locale, duration) => {
    expect(locale.translation.Timing).toBe(duration)
    expect(locale.translation.Timing).not.toBe(locale.translation.Time)
  }
)
