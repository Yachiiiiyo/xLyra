import type { DownstreamAPIKey } from '@/features/api-keys/api/api-keys'
import type { APIKeyFormValues } from '@/features/api-keys/lib/types'
import type { RouteGroup } from '@/features/routes/api/route-groups'

type ScopeValues = Pick<APIKeyFormValues, 'sitePolicy' | 'modelPolicy' | 'siteModelIds' | 'routeGroupIds'>

export function isRestrictedAPIKey(apiKey: Pick<DownstreamAPIKey, 'site_policy' | 'model_policy'>) {
  return apiKey.site_policy === 'allow_list' || apiKey.model_policy === 'allow_list'
}

function isRestrictedScope(values: ScopeValues) {
  return values.sitePolicy === 'allow_list' || values.modelPolicy === 'allow_list'
}

export function automaticRouteGroups(groups: RouteGroup[], values: ScopeValues) {
  if (isRestrictedScope(values)) return []
  return groups.filter((group) => group.enabled && group.access === 'all')
}

export function isRouteGroupOnlyScope(values: ScopeValues) {
  return values.modelPolicy === 'allow_list' && values.siteModelIds.length === 0 && (values.routeGroupIds?.length ?? 0) > 0
}

export function mappingTargetGroupNames(groups: RouteGroup[], values: ScopeValues) {
  const automatic = new Set(automaticRouteGroups(groups, values).map((group) => group.id))
  const selected = new Set(values.routeGroupIds ?? [])
  return [...new Set(groups
    .filter((group) => group.enabled && (automatic.has(group.id) || selected.has(group.id)))
    .map((group) => group.model_name))]
    .sort()
}
