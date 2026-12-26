import { describe, expect, it } from 'vitest'
import type { RouteGroupCatalog } from './route-group-catalog'
import type { RuleDraft } from './route-group-form'
import { planRoute } from './route-group-plan'
import type { ModelDraft, SiteRow } from './route-group-sites'

function row(model: string, site: string, patch: Partial<SiteRow> = {}): SiteRow {
  return { key: `${model}-${site}`, kind: 'site_model', siteModelId: `${model}:${site}`, siteId: site, siteName: site, upstreamName: model, credentialName: '', same: false, weight: 1, enabled: true, ...patch }
}

function catalog(models: Record<string, string[]>): RouteGroupCatalog {
  return {
    siteGroups: [],
    models: new Map(Object.entries(models).map(([key, sites]) => [key, {
      id: key,
      key,
      provider: '',
      active: true,
      options: sites.map((site) => ({ siteModelId: `${key}:${site}`, siteId: site, siteName: site, upstreamName: key, priority: 0 })),
    }])),
  }
}

const sites = ['s1', 's2', 's3', 's4', 's5', 's6', 's7']
const all = catalog({ Alpha: sites, Beta: sites, Gamma: sites })
const model = (key: string, count: number): ModelDraft => ({ key, modelKey: key, sites: sites.slice(0, count).map((site) => row(key, site)) })
const reached = (steps: ReturnType<typeof planRoute>) => steps.filter((step) => step.reach).map((step) => `${step.modelKey}:${step.siteId}`)
const rule = (patch: Partial<RuleDraft>): RuleDraft => ({ key: 'r', enabled: true, conditions: { has_image: true }, tokens: '', scope: 'model', modelKey: 'Beta', ...patch })

describe('route plan', () => {
  it('shares six attempts and keeps seats for later models', () => {
    const steps = planRoute([model('Alpha', 7), model('Beta', 3), model('Gamma', 3)], undefined, all)

    expect(reached(steps)).toEqual(['Alpha:s1', 'Alpha:s2', 'Alpha:s3', 'Alpha:s4', 'Beta:s1', 'Gamma:s1'])
    expect(steps.filter((step) => step.reach).map((step) => step.order)).toEqual([1, 2, 3, 4, 5, 6])
  })

  it('shares a configured number of attempts between models', () => {
    const models = [model('Alpha', 4), model('Beta', 4), model('Gamma', 4)]

    expect(reached(planRoute(models, undefined, all, 1))).toEqual(['Alpha:s1'])
    expect(reached(planRoute(models, undefined, all, 3))).toEqual(['Alpha:s1', 'Beta:s1', 'Gamma:s1'])
    expect(reached(planRoute(models, undefined, all, 10))).toEqual(['Alpha:s1', 'Alpha:s2', 'Alpha:s3', 'Alpha:s4', 'Beta:s1', 'Beta:s2', 'Beta:s3', 'Beta:s4', 'Gamma:s1', 'Gamma:s2'])
  })

  it('skips disabled and unavailable rows and ranks load balanced rows together', () => {
    const value: ModelDraft = {
      key: 'Alpha',
      modelKey: 'Alpha',
      sites: [row('Alpha', 's1', { enabled: false }), row('Alpha', 's2', { same: true }), row('Alpha', 'gone'), row('Alpha', 's3')],
    }
    const steps = planRoute([value], undefined, all)

    expect(steps.map((step) => [step.siteId, step.rank])).toEqual([['s2', 0], ['s3', 1]])
  })

  it('limits a whole model to three attempts when other seats exist', () => {
    const wholeRow: ModelDraft = { key: 'Alpha', modelKey: 'Alpha', sites: [row('Alpha', 'whole', { kind: 'model' })] }

    expect(reached(planRoute([wholeRow], undefined, all))).toHaveLength(6)
    expect(reached(planRoute([wholeRow, model('Beta', 2)], undefined, all))).toEqual(['Alpha:s1', 'Alpha:s2', 'Alpha:s3', 'Beta:s1', 'Beta:s2'])
    expect(new Set(planRoute([wholeRow], undefined, all).map((step) => step.rank))).toEqual(new Set([0]))
  })

  it('leads with the model or member a rule targets', () => {
    const models = [model('Alpha', 2), model('Beta', 2)]

    expect(reached(planRoute(models, rule({}), all))).toEqual(['Beta:s1', 'Beta:s2', 'Alpha:s1', 'Alpha:s2'])
    expect(reached(planRoute(models, rule({ scope: 'member', rowKey: 'Beta-s2' }), all))).toEqual(['Beta:s2', 'Alpha:s1', 'Alpha:s2', 'Beta:s1'])
  })
})
