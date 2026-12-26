import { createInstance } from 'i18next'
import { renderToStaticMarkup } from 'react-dom/server'
import { I18nextProvider } from 'react-i18next'
import { beforeAll, describe, expect, it } from 'vitest'
import en from '@/locales/en/routes.json'
import jp from '@/locales/jp/routes.json'
import zh from '@/locales/zh/routes.json'
import { RouteExcludedList } from './route-excluded-list'

const i18n = createInstance()
beforeAll(async () => {
  await i18n.init({ lng: 'zh', defaultNS: 'routes', resources: { zh: { routes: zh } }, interpolation: { escapeValue: false } })
})

function keys(value: object, prefix = ''): string[] {
  return Object.entries(value).flatMap(([key, item]) => (
    typeof item === 'object' ? keys(item as object, `${prefix}${key}.`) : [`${prefix}${key}`]
  )).sort()
}

describe('route excluded list', () => {
  it('translates excluded reasons and falls back for unknown ones', () => {
    const item = { site_id: 's1', site_name: 'Alpha', site_model_id: 'm1', upstream_model_name: 'model-x' }
    const html = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <RouteExcludedList items={[{ ...item, reason: 'no_key' }, { ...item, reason: 'brand_new' }]} />
      </I18nextProvider>,
    )

    expect(html).toContain('没有可用的 Key')
    expect(html).toContain('其他原因')
    expect(html).not.toContain('brand_new')
  })

  it('keeps the route group texts complete in every language', () => {
    expect(keys(en.groups)).toEqual(keys(zh.groups))
    expect(keys(jp.groups)).toEqual(keys(zh.groups))
  })
})
