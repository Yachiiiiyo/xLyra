import { describe, expect, it } from 'vitest'
import type { DownstreamAPIKey } from '@/features/api-keys/api/api-keys'
import { availableCanonicalModels, buildMappingModelKeys, formatCompactDollarQuota, hasResettableQuota } from '@/features/api-keys/lib/api-key-utils'
import type { CanonicalModelItem, Site, SiteModel } from '@/features/sites/api/sites'
import type { SiteGroup } from '@/features/settings/api/site-groups'

describe('formatCompactDollarQuota', () => {
  it.each([
    [999.5, '$999.50'],
    [1_000, '$1K'],
    [12_500, '$12.5K'],
    [1_250_000, '$1.25M'],
    [2_000_000_000, '$2B'],
  ])('formats %s as %s', (value, expected) => {
    expect(formatCompactDollarQuota(value)).toBe(expected)
  })
})

describe('hasResettableQuota', () => {
  const base = {
    quota_unlimited: true,
    quota_limit: null,
    quota_daily_unlimited: true,
    quota_daily_limit: null,
    quota_weekly_unlimited: true,
    quota_weekly_limit: null,
  } as DownstreamAPIKey

  it.each([
    { quota_unlimited: false, quota_limit: 100 },
    { quota_daily_unlimited: false, quota_daily_limit: 10 },
    { quota_weekly_unlimited: false, quota_weekly_limit: 50 },
  ])('returns true when a resettable quota is configured', (quota) => {
    expect(hasResettableQuota({ ...base, ...quota })).toBe(true)
  })

  it('returns false when every quota is unlimited', () => {
    expect(hasResettableQuota(base)).toBe(false)
  })
})

describe('buildMappingModelKeys', () => {
  const canonicalModels = [
    { id: 'canonical-live', model_key: 'live-model' },
    { id: 'canonical-built-in', model_key: 'built-in-only' },
  ] as CanonicalModelItem[]
  const siteModels = [
    { id: 'site-model-live', canonical_model_id: 'canonical-live' },
    { id: 'site-model-built-in', canonical_model_id: 'canonical-built-in' },
  ] as SiteModel[]

  it('only includes canonical models backed by the current site models', () => {
    expect(buildMappingModelKeys(canonicalModels, [siteModels[0]], [], [])).toEqual(['live-model'])
  })

  it('respects selected site models and retains saved targets', () => {
    expect(buildMappingModelKeys(canonicalModels, siteModels, ['site-model-live'], ['legacy-model'])).toEqual([
      'legacy-model',
      'live-model',
    ])
  })
})

describe('availableCanonicalModels', () => {
  const canonicalModels = ['a', 'b', 'c', 'off', 'gone', 'catalog-only'].map((id) => ({ id, model_key: id, status: 'active' }))
    .concat({ id: 'archived', model_key: 'archived', status: 'archived' }) as CanonicalModelItem[]
  const sites = [
    { id: 'site-1', enabled: true, status: 'active' },
    { id: 'site-2', enabled: true, status: 'active' },
    { id: 'site-3', enabled: false, status: 'active' },
  ] as Site[]
  const siteModel = (canonicalId: string, status = 'active') => ({ canonical_model_id: canonicalId, status }) as SiteModel
  const siteModels = {
    'site-1': [siteModel('a'), siteModel('off', 'disabled'), siteModel('gone', 'unavailable'), siteModel('archived')],
    'site-2': [siteModel('b')],
    'site-3': [siteModel('c')],
  }
  const siteGroups = [
    { id: 'group-on', enabled: true, sites: [{ site_id: 'site-2' }] },
    { id: 'group-off', enabled: false, sites: [{ site_id: 'site-2' }] },
  ] as SiteGroup[]
  const keysFor = (apiKey: Partial<DownstreamAPIKey>) => (
    availableCanonicalModels({ sites: [], ...apiKey } as DownstreamAPIKey, canonicalModels, sites, siteGroups, siteModels)
      .map((model) => model.model_key)
  )
  const site = (id: string, enabled = true) => ({ site_id: id, enabled })
  const group = (id: string) => ({ group_id: id, enabled: true })

  it('lists only models served by enabled sites when every site is allowed', () => {
    expect(keysFor({ site_policy: 'allow_all' })).toEqual(['a', 'b'])
  })

  it('limits models to the selected sites', () => {
    expect(keysFor({ site_policy: 'allow_list', sites: [site('site-1'), site('site-2', false), site('site-3')] })).toEqual(['a'])
  })

  it('includes sites from enabled groups only', () => {
    expect(keysFor({ site_policy: 'allow_list', site_groups: [group('group-on')] })).toEqual(['b'])
    expect(keysFor({ site_policy: 'allow_list', site_groups: [group('group-off')] })).toEqual([])
  })
})
