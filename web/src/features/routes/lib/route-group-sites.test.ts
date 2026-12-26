import { describe, expect, it } from 'vitest'
import type { SiteGroup } from '@/features/settings/api/site-groups'
import type { CanonicalModelItem, Site, SiteModel } from '@/features/sites/api/sites'
import { buildCatalog, modelOptions, selectableModels } from './route-group-catalog'
import { chosenSiteModels, filterRows, followSites, groupSiteCount, isAvailable, optionRow, pickSites, rowLabel, type ModelDraft, type SiteRow } from './route-group-sites'

const canonical = [
  { id: 'c1', model_key: 'Alpha', status: 'active', provider: '' },
  { id: 'c2', model_key: 'Beta', status: 'active', provider: '' },
  { id: 'c3', model_key: 'Empty', status: 'active', provider: '' },
  { id: 'c4', model_key: 'Old', status: 'archived', provider: '' },
] as CanonicalModelItem[]
const site = (id: string, priority: number, patch: Partial<Site> = {}) => ({ id, name: id, enabled: true, status: 'active', routing_priority: priority, ...patch }) as Site
const siteModel = (id: string, canonicalId: string, status = 'active') => ({ id, canonical_model_id: canonicalId, upstream_model_name: id, status }) as SiteModel

const catalog = buildCatalog(
  canonical,
  [site('one', 1), site('two', 5), site('off', 9, { enabled: false }), site('down', 9, { status: 'error' })],
  {
    one: [siteModel('a-one', 'c1'), siteModel('b-one', 'c2'), siteModel('old-one', 'c4'), siteModel('c-one', 'c3', 'disabled')],
    two: [siteModel('a-two', 'c1'), siteModel('a-two-fast', 'c1'), siteModel('b-two', 'c2')],
    off: [siteModel('a-off', 'c1')],
    down: [siteModel('a-down', 'c1')],
  },
  [{ id: 'g', name: 'G', enabled: false, sites: [] }] as unknown as SiteGroup[],
)
const options = modelOptions(catalog, 'Alpha')
const draft = (modelKey: string, sites: SiteRow[]): ModelDraft => ({ key: modelKey, modelKey, sites })
const credential: SiteRow = { ...optionRow(options[2]), key: 'pinned', kind: 'credential', credentialId: 'k', credentialName: 'main' }

describe('route group catalog and sites', () => {
  it('offers only active models on enabled, active sites', () => {
    expect(selectableModels(catalog).map((model) => model.key)).toEqual(['Alpha', 'Beta'])
    expect(options.map((option) => option.siteModelId)).toEqual(['a-two', 'a-two-fast', 'a-one'])
    expect(catalog.siteGroups).toEqual([])
  })

  it('labels sites and never flags rows before the catalog loads', () => {
    expect(rowLabel(optionRow(options[0]), 'Alpha', catalog, 'all')).toBe('two · a-two')
    expect(rowLabel(optionRow(options[2]), 'Alpha', catalog, 'all')).toBe('one')
    expect(rowLabel(credential, 'Alpha', catalog, 'all')).toBe('one · main')
    const gone = { ...credential, siteModelId: 'gone' }
    expect(isAvailable(gone, 'Alpha', undefined)).toBe(true)
    expect(isAvailable(gone, 'Alpha', catalog)).toBe(false)
  })

  it('keeps pinned and whole rows when picking sites', () => {
    const wholeRow: SiteRow = { ...optionRow(options[0]), key: 'whole', kind: 'model', siteModelId: undefined }
    const rows = [wholeRow, credential]

    expect(chosenSiteModels(rows)).toEqual(['a-one'])
    expect(pickSites(rows, ['a-one'], options)).toEqual(rows)
    expect(pickSites(rows, ['a-one', 'a-two'], options).map((row) => row.siteModelId)).toEqual([undefined, 'a-one', 'a-two'])
    expect(pickSites(rows, [], options)).toEqual([wholeRow])
  })

  it('copies the sites of another model in their order', () => {
    const source = draft('Alpha', [credential, { ...optionRow(options[0]), same: true }])

    expect(followSites(draft('Beta', []), source, catalog).map((row) => [row.siteModelId, row.same])).toEqual([['b-one', false], ['b-two', true]])
  })

  it('counts the sites behind a whole model once the catalog is there', () => {
    const models = [draft('Alpha', [{ ...credential, kind: 'model' }])]

    expect(groupSiteCount(models, undefined)).toBeNull()
    expect(groupSiteCount(models, catalog)).toBe(2)
  })
})

describe('removing site rows', () => {
  const rows = (...levels: string[]) => levels.flatMap((level) => level.split('').map((key, index): SiteRow => ({
    ...optionRow({ siteModelId: key, siteId: key, siteName: key, upstreamName: key, priority: 0 }),
    key,
    same: index > 0,
  })))
  const shape = (items: SiteRow[]) => items.map((row) => [row.key, row.same])
  const without = (items: SiteRow[], ...keys: string[]) => filterRows(items, (row) => !keys.includes(row.key))

  it('hands the head of a level to its next row', () => {
    expect(shape(without(rows('A', 'BC'), 'B'))).toEqual([['A', false], ['C', false]])
    expect(shape(without(rows('A', 'BCD'), 'B', 'C'))).toEqual([['A', false], ['D', false]])
  })

  it('keeps level boundaries when deselecting sites', () => {
    const items = rows('A', 'BC')

    expect(shape(pickSites(items, ['A', 'C'], []))).toEqual([['A', false], ['C', false]])
  })

  it('leaves other rows unchanged when a later row of a level goes', () => {
    const items = rows('A', 'BCD')
    const next = without(items, 'C')

    expect(shape(next)).toEqual([['A', false], ['B', false], ['D', true]])
    expect(next).toEqual([items[0], items[1], items[3]])
  })
})
