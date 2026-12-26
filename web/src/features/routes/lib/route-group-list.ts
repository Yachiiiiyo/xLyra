import type { RouteGroup } from '@/features/routes/api/route-groups'
import type { RouteGroupCatalog } from '@/features/routes/lib/route-group-catalog'
import { draftFromGroup } from '@/features/routes/lib/route-group-form'
import { groupSiteCount, isAvailable, levels, modelName, rowLabel, type ModelDraft } from '@/features/routes/lib/route-group-sites'

type Translate = (key: string, options?: Record<string, unknown>) => string

export type RouteGroupListRow = {
  group: RouteGroup
  models: ModelDraft[]
}

export function listRows(groups: RouteGroup[]): RouteGroupListRow[] {
  return groups.map((group) => ({ group, models: draftFromGroup(group).models }))
}

export function filterRows(rows: RouteGroupListRow[], search: string) {
  const keyword = search.trim().toLowerCase()
  return rows.filter((row) => [row.group.model_name, ...row.models.map(modelName)].join(' ').toLowerCase().includes(keyword))
}

export function primarySites(model: ModelDraft | undefined, catalog: RouteGroupCatalog | undefined, allSites: string) {
  if (!model) return '-'
  const first = levels(model.sites)
    .map((level) => level.filter((row) => row.enabled && isAvailable(row, model.modelKey, catalog)))
    .find((level) => level.length)
  return first?.map((row) => rowLabel(row, model.modelKey, catalog, allSites)).join(' / ') ?? '-'
}

export function siteCountText(row: RouteGroupListRow, catalog: RouteGroupCatalog | undefined, t: Translate) {
  const count = groupSiteCount(row.models, catalog)
  return count === null ? '-' : t('groups.models.siteCount', { count })
}

export function keysText(group: RouteGroup, t: Translate) {
  if (group.access === 'all') return t('groups.list.keysAll')
  const keys = group.api_keys ?? []
  if (!keys.length) return t('groups.list.keysNone')
  return keys.length === 1 ? keys[0].name : t('groups.list.keyCount', { count: keys.length })
}

export function keysTitle(group: RouteGroup) {
  return (group.api_keys ?? []).map((apiKey) => apiKey.name).join(', ') || undefined
}
