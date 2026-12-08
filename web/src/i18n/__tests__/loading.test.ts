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
import i18next from 'i18next'
import { expect, test, vi } from 'vitest'

test('loads the detected language and loads other languages only when switched', async () => {
  const savedLanguage = localStorage.getItem('i18nextLng')
  localStorage.setItem('i18nextLng', 'zh-TW')
  // 全局测试环境指定了英语；移除固定语言才能测试真实浏览器检测。
  i18next.options.lng = undefined
  const { default: i18n, i18nReady } = await import('../config')
  try {
    await i18nReady
    expect(i18n.language).toBe('zhTW')
    expect(i18n.t('Save')).toBe('儲存')
    expect(i18n.hasResourceBundle('en', 'translation')).toBe(true)
    expect(i18n.hasResourceBundle('fr', 'translation')).toBe(false)
    for (const [language, translation] of [
      ['zhCN', '保存'],
      ['fr', 'Enregistrer'],
      ['ja', '保存'],
      ['ru', 'Сохранить'],
      ['vi', 'Lưu'],
      ['en', 'Save'],
    ]) {
      await i18n.changeLanguage(language)
      expect(i18n.t('Save')).toBe(translation)
    }
    await i18n.changeLanguage('unknown')
    expect(i18n.t('Save')).toBe('Save')
  } finally {
    await i18n.changeLanguage('en')
    if (savedLanguage === null) localStorage.removeItem('i18nextLng')
    else localStorage.setItem('i18nextLng', savedLanguage)
  }
})

test('falls back to English when loading a language chunk fails', async () => {
  const { default: i18n, i18nReady } = await import('../config')
  await i18nReady
  const savedLanguage = localStorage.getItem('i18nextLng')
  const savedBundle = i18n.getResourceBundle('fr', 'translation')
  i18n.removeResourceBundle('fr', 'translation')
  await i18n.loadNamespaces('translation')
  // 只模拟资源加载边界，保留 i18next 的真实失败处理与英语兜底。
  const read = vi
    .spyOn(i18n.services.backendConnector.backend, 'read')
    .mockRejectedValue(new Error('Locale chunk unavailable'))
  try {
    await i18n.changeLanguage('fr')
    expect(read).toHaveBeenCalled()
    expect(i18n.t('Save')).toBe('Save')
    expect(i18n.resolvedLanguage).toBe('en')
  } finally {
    read.mockRestore()
    if (savedBundle) i18n.addResourceBundle('fr', 'translation', savedBundle)
    await i18n.changeLanguage('en')
    if (savedLanguage === null) localStorage.removeItem('i18nextLng')
    else localStorage.setItem('i18nextLng', savedLanguage)
  }
})
