import type { SiteGroup } from '@/features/settings/api/site-groups'
import type { CanonicalModelItem, Site, SiteModel } from '@/features/sites/api/sites'

export type CatalogOption = {
  siteModelId: string
  siteId: string
  siteName: string
  upstreamName: string
  priority: number
}

export type CatalogModel = {
  id: string
  key: string
  provider: string
  active: boolean
  options: CatalogOption[]
}

export type CatalogSiteGroup = { id: string; name: string; siteIds: string[] }

export type RouteGroupCatalog = {
  models: Map<string, CatalogModel>
  siteGroups: CatalogSiteGroup[]
}

export function buildCatalog(
  canonicalModels: CanonicalModelItem[],
  sites: Site[],
  siteModels: Record<string, SiteModel[]>,
  siteGroups: SiteGroup[],
): RouteGroupCatalog {
  const options = new Map<string, CatalogOption[]>()
  for (const site of sites) {
    if (!site.enabled || site.status !== 'active') continue
    for (const model of siteModels[site.id] ?? []) {
      if (model.status !== 'active' || !model.canonical_model_id) continue
      const option = {
        siteModelId: model.id,
        siteId: site.id,
        siteName: site.name,
        upstreamName: model.upstream_model_name,
        priority: site.routing_priority,
      }
      const items = options.get(model.canonical_model_id)
      if (items) items.push(option)
      else options.set(model.canonical_model_id, [option])
    }
  }
  return {
    models: new Map(canonicalModels.map((model) => {
      const active = model.status === 'active'
      const items = active ? [...(options.get(model.id) ?? [])] : []
      items.sort((a, b) => b.priority - a.priority || a.siteName.localeCompare(b.siteName) || a.upstreamName.localeCompare(b.upstreamName))
      return [model.model_key, { id: model.id, key: model.model_key, provider: model.provider, active, options: items }]
    })),
    siteGroups: siteGroups
      .filter((group) => group.enabled)
      .map((group) => ({ id: group.id, name: group.name, siteIds: group.sites.map((site) => site.site_id) })),
  }
}

export function modelOptions(catalog: RouteGroupCatalog | undefined, modelKey: string) {
  return catalog?.models.get(modelKey)?.options ?? []
}

export function selectableModels(catalog: RouteGroupCatalog | undefined) {
  return [...(catalog?.models.values() ?? [])]
    .filter((model) => model.options.length)
    .sort((a, b) => a.key.localeCompare(b.key))
}

export function optionLabel(option: CatalogOption, options: CatalogOption[]) {
  const several = options.some((item) => item.siteId === option.siteId && item.siteModelId !== option.siteModelId)
  return several ? `${option.siteName} · ${option.upstreamName}` : option.siteName
}

export function takesOverModel(catalog: RouteGroupCatalog | undefined, name: string) {
  const wanted = name.trim().toLowerCase()
  if (!wanted) return false
  return [...(catalog?.models.values() ?? [])].some((model) => model.active && model.key.toLowerCase() === wanted)
}
