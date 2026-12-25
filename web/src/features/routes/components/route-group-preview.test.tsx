import { createInstance } from 'i18next'
import { renderToStaticMarkup } from 'react-dom/server'
import { I18nextProvider } from 'react-i18next'
import { beforeAll, describe, expect, it } from 'vitest'
import type { RouteGroup, RouteGroupCandidate } from '@/features/routes/api/route-groups'
import translations from '@/locales/zh/routes.json'
import { RouteExcludedList } from './route-excluded-list'
import { RouteGroupCandidateList, RouteGroupUsageList } from './route-group-preview'
import { RouteGroupSummary } from './route-group-summary'

const i18n = createInstance()
beforeAll(async () => {
  await i18n.init({ lng: 'zh', defaultNS: 'routes', resources: { zh: { routes: translations } }, interpolation: { escapeValue: false } })
})

const group = {
  id: 'group-1', name: 'Coding', model_name: 'coding-main', enabled: true, strategy: 'weighted', access: 'selected', overrides_model: true,
  members: [
    { id: 'a', tier: 1, weight: 3, enabled: true, kind: 'site_model', site_name: 'Alpha', upstream_name: 'model-x' },
    { id: 'b', tier: 1, weight: 1, enabled: true, kind: 'model', model_key: 'model-y' },
  ],
} as RouteGroup

function render(node: React.ReactNode) {
  return renderToStaticMarkup(<I18nextProvider i18n={i18n}>{node}</I18nextProvider>)
}

describe('route group views', () => {
  it('summarizes members, availability and takeover', () => {
    const html = render(<RouteGroupSummary group={group} />)

    expect(html).toContain('coding-main')
    expect(html).toContain('仅指定 Key')
    expect(html).toContain('接管同名模型')
    expect(html).toContain('model-y · 全部站点')
  })

  it('shows tier, pinned key, share and cooling state', () => {
    const candidate = {
      site: { id: 's1', name: 'Alpha' },
      model: { site_model_id: 'm1', upstream_model_name: 'model-x' },
      credential: { id: 'c1', name: 'primary', routing_priority: 0, upstream_cost_multiplier: 1 },
      member: { id: 'a', tier: 1, weight: 3 },
      credential_pinned: true,
      expected_share: 0.75,
      cooling: true,
    } as RouteGroupCandidate
    const html = render(<RouteGroupCandidateList items={[candidate]} />)

    for (const text of ['Alpha → model-x', '第 1 层', 'primary', '预期 75%', '冷却中']) expect(html).toContain(text)
  })

  it('translates excluded reasons and falls back for unknown ones', () => {
    const item = { site_id: 's1', site_name: 'Alpha', site_model_id: 'm1', upstream_model_name: 'model-x' }
    const html = render(<RouteExcludedList items={[{ ...item, reason: 'no_key' }, { ...item, reason: 'brand_new' }]} />)

    expect(html).toContain('没有可用的 Key')
    expect(html).toContain('其他原因')
    expect(html).not.toContain('brand_new')
  })

  it('places configured share next to actual share', () => {
    const html = render(<RouteGroupUsageList group={group} usage={{ window_hours: 24, total: 4, members: [{ member_id: 'a', requests: 2, share: 0.5 }, { member_id: 'b', requests: 2, share: 0.5 }] }} />)

    expect(html).toContain('配置 75% · 实际 50%（2 次）')
  })
})
