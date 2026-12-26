import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createInstance } from 'i18next'
import { renderToStaticMarkup } from 'react-dom/server'
import { I18nextProvider } from 'react-i18next'
import { beforeAll, describe, expect, it } from 'vitest'
import type { RouteGroup, RouteGroupCandidate } from '@/features/routes/api/route-groups'
import translations from '@/locales/zh/routes.json'
import { RouteExcludedList } from './route-excluded-list'
import { RouteGroupCandidateList, RouteGroupMatchedRule, RouteGroupPreview, RouteGroupUsageList } from './route-group-preview'
import { RouteGroupRulesEditor } from './route-group-rules-editor'
import { emptyRule } from '@/features/routes/lib/route-group-rules'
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

const ruled = {
  ...group,
  strategy: 'smart',
  rules: [{ id: 'rule-1', member_id: 'a', member_index: 0, position: 3, enabled: true, conditions: { protocols: ['messages'], has_image: true, time_start: '22:00', time_end: '06:00' } }],
} as RouteGroup

describe('route group rules and factors', () => {
  const candidate = {
    site: { id: 's1', name: 'Alpha' },
    model: { site_model_id: 'm1', upstream_model_name: 'model-x' },
    credential: { id: null },
    factors: { health: 1, speed: 0.5, price: 0.25, quota: 1.5, first_output_ms: 820 },
    effective_weight: 1.5,
  } as unknown as RouteGroupCandidate

  it('shows every factor for smart and only speed data for fastest', () => {
    const smart = render(<RouteGroupCandidateList items={[candidate]} strategy="smart" />)
    for (const text of ['首字时间 820 ms', '健康 ×1', '速度 ×0.5', '价格 ×0.25', '剩余额度 ×1.5', '有效权重 1.5']) expect(smart).toContain(text)

    const fastest = render(<RouteGroupCandidateList items={[candidate]} strategy="fastest" />)
    expect(fastest).toContain('首字时间 820 ms')
    expect(fastest).toContain('速度 中')
    expect(fastest).not.toContain('价格')
    expect(fastest).not.toContain('剩余额度')
  })

  it('names the matched rule by its order and describes it', () => {
    const html = render(<RouteGroupMatchedRule group={ruled} rule={{ id: 'rule-1', position: 3 }} />)

    expect(html).toContain('命中规则 1')
    expect(html).toContain('Messages · 带图片 · 22:00 至 06:00')
    expect(render(<RouteGroupMatchedRule group={ruled} rule={null} />)).toContain('没有命中规则')
  })

  it('offers request features only for groups with rules', () => {
    const preview = (value: RouteGroup) => render(
      <QueryClientProvider client={new QueryClient()}>
        <RouteGroupPreview group={value} />
      </QueryClientProvider>,
    )

    expect(preview(ruled)).toContain('查看会命中哪条规则')
    expect(preview(group)).not.toContain('查看会命中哪条规则')
  })

  it('states the time zone and shows rule errors beside the rule', () => {
    const html = render(
      <RouteGroupRulesEditor
        rules={[emptyRule('r', 'a')]}
        members={group.members.map((item) => ({ ...item, key: item.id, weight: '1' }))}
        errors={{ r: { conditions: 'ruleConditionRequired', timeEnd: 'ruleTimePair' } }}
        onChange={() => undefined}
      />,
    )

    for (const text of ['服务器时区', '至少设置一个条件', '开始和结束时间需同时填写']) expect(html).toContain(text)
  })
})
