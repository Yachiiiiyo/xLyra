import type { RouteGroupMemberKind } from '@/features/routes/api/route-groups'
import { modelOptions, optionLabel, type CatalogOption, type RouteGroupCatalog } from '@/features/routes/lib/route-group-catalog'
import { newId } from '@/lib/id'

export type SiteRow = {
  key: string
  id?: string
  kind: RouteGroupMemberKind
  canonicalModelId?: string
  siteModelId?: string
  credentialId?: string
  siteId?: string
  siteName: string
  upstreamName: string
  credentialName: string
  same: boolean
  weight: number
  enabled: boolean
}

export type ModelDraft = {
  key: string
  modelKey: string
  sites: SiteRow[]
}

export function modelName(model: ModelDraft) {
  return model.modelKey || model.sites[0]?.upstreamName || '-'
}

export function optionRow(option: CatalogOption): SiteRow {
  return {
    key: newId(),
    kind: 'site_model',
    siteModelId: option.siteModelId,
    siteId: option.siteId,
    siteName: option.siteName,
    upstreamName: option.upstreamName,
    credentialName: '',
    same: false,
    weight: 1,
    enabled: true,
  }
}

export function rowLabel(row: SiteRow, modelKey: string, catalog: RouteGroupCatalog | undefined, allSites: string) {
  if (row.kind === 'model') return allSites
  if (row.kind === 'credential') return `${row.siteName || '-'} · ${row.credentialName || '-'}`
  const options = modelOptions(catalog, modelKey)
  const option = options.find((item) => item.siteModelId === row.siteModelId)
  return option ? optionLabel(option, options) : row.siteName || row.upstreamName || '-'
}

export function isAvailable(row: SiteRow, modelKey: string, catalog: RouteGroupCatalog | undefined) {
  if (!catalog) return true
  const options = modelOptions(catalog, modelKey)
  return row.kind === 'model' ? options.length > 0 : options.some((option) => option.siteModelId === row.siteModelId)
}

export function siteIds(rows: SiteRow[], modelKey: string, catalog: RouteGroupCatalog | undefined) {
  return new Set(rows.flatMap((row) => (
    row.kind === 'model' ? modelOptions(catalog, modelKey).map((option) => option.siteId) : [row.siteId || row.siteModelId || row.key]
  )))
}

export function groupSiteCount(models: ModelDraft[], catalog: RouteGroupCatalog | undefined) {
  if (!catalog && models.some((model) => model.sites.some((row) => row.kind === 'model'))) return null
  return new Set(models.flatMap((model) => [...siteIds(model.sites, model.modelKey, catalog)])).size
}

export function levels<T extends { same: boolean }>(rows: T[]) {
  const result: T[][] = []
  for (const row of rows) {
    if (row.same && result.length) result[result.length - 1].push(row)
    else result.push([row])
  }
  return result
}

export function normalize(rows: SiteRow[]) {
  return rows.map((row, index) => (index === 0 && row.same ? { ...row, same: false } : row))
}

export function filterRows(rows: SiteRow[], keep: (row: SiteRow) => boolean) {
  return levels(rows).flatMap((level) => level
    .filter(keep)
    .map((row, index) => (row.same === index > 0 ? row : { ...row, same: index > 0 })))
}

export function move<T>(items: T[], from: number, to: number) {
  if (to < 0 || to >= items.length || from === to) return items
  const next = [...items]
  const [item] = next.splice(from, 1)
  next.splice(to, 0, item)
  return next
}

export function moveSite(rows: SiteRow[], from: number, to: number) {
  return move(rows, from, to).map((row, index) => (row.same === rows[index].same ? row : { ...row, same: rows[index].same }))
}

export function chosenSiteModels(rows: SiteRow[]) {
  return [...new Set(rows.flatMap((row) => (row.kind !== 'model' && row.siteModelId ? [row.siteModelId] : [])))]
}

export function pickSites(current: SiteRow[], siteModelIds: string[], options: CatalogOption[]) {
  const wanted = new Set(siteModelIds)
  const present = new Set(chosenSiteModels(current))
  const kept = filterRows(current, (row) => row.kind === 'model' || wanted.has(row.siteModelId ?? ''))
  const added = options.filter((option) => wanted.has(option.siteModelId) && !present.has(option.siteModelId))
    .sort((a, b) => b.priority - a.priority)
  return normalize([...kept, ...added.map(optionRow)])
}

export function followSites(target: ModelDraft, source: ModelDraft | undefined, catalog: RouteGroupCatalog | undefined) {
  if (!source) return []
  const options = modelOptions(catalog, target.modelKey)
  const sources = levels(source.sites).flatMap((level) => level
    .filter((row) => row.enabled && isAvailable(row, source.modelKey, catalog))
    .flatMap((row) => (row.kind === 'model' ? modelOptions(catalog, source.modelKey).map((option) => option.siteId) : [row.siteId ?? '']))
    .map((siteId, index) => ({ siteId, same: index > 0 })))
  const taken = new Set<string>()
  let pendingLevel = false
  return normalize(sources.flatMap(({ siteId, same }) => {
    if (!same) pendingLevel = true
    const option = options.find((item) => item.siteId === siteId)
    if (!option || taken.has(siteId)) return []
    taken.add(siteId)
    const existing = target.sites.find((row) => row.kind === 'site_model' && row.siteModelId === option.siteModelId)
    const joined = !pendingLevel
    pendingLevel = false
    return [{ ...(existing ?? optionRow(option)), same: joined }]
  }))
}
