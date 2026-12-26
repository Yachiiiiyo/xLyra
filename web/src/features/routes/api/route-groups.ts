import { apiFetch } from '@/lib/http'

export type RouteGroupStrategy = 'ordered' | 'weighted' | 'cheapest' | 'fastest' | 'smart'
export type RouteGroupAffinity = 'auto' | 'session' | 'off'

export type RouteGroupRuleConditions = {
  protocols?: string[]
  min_input_tokens?: number
  max_input_tokens?: number
  has_image?: boolean
  reasoning_efforts?: string[]
  time_start?: string
  time_end?: string
}

export type RouteGroupRuleScope = 'member' | 'model'

export type RouteGroupRule = {
  id: string
  member_id: string
  member_index: number
  scope?: RouteGroupRuleScope
  position: number
  enabled: boolean
  conditions: RouteGroupRuleConditions
}

export type RouteGroupRuleInput = {
  id?: string
  member_index: number
  scope?: RouteGroupRuleScope
  enabled: boolean
  conditions: RouteGroupRuleConditions
}

export type RouteSeatFactors = {
  health: number
  speed: number
  price: number
  quota: number
  first_output_ms?: number | null
}
export type RouteGroupAccess = 'all' | 'selected'
export type RouteGroupMemberKind = 'model' | 'site_model' | 'credential'

export type RouteGroupMember = {
  id: string
  tier: number
  weight: number
  enabled: boolean
  canonical_model_id?: string | null
  site_model_id?: string | null
  site_credential_id?: string | null
  kind: RouteGroupMemberKind
  model_key?: string | null
  model_display_name?: string | null
  site_id?: string | null
  site_name?: string | null
  upstream_name?: string | null
  credential_name?: string | null
}

export type RouteGroupAPIKey = {
  id: string
  name: string
  restricted: boolean
}

export type RouteGroup = {
  id: string
  name: string
  description?: string | null
  enabled: boolean
  model_name: string
  strategy: RouteGroupStrategy
  access: RouteGroupAccess
  affinity?: RouteGroupAffinity
  rules?: RouteGroupRule[] | null
  first_output_timeout_ms?: number | null
  max_attempts?: number | null
  overrides_model?: boolean
  created_at?: string
  updated_at?: string
  members: RouteGroupMember[]
  api_keys?: RouteGroupAPIKey[] | null
}

export type RouteGroupMemberInput = {
  id?: string
  tier: number
  weight: number
  enabled: boolean
  canonical_model_id?: string
  site_model_id?: string
  site_credential_id?: string
}

export type RouteGroupInput = {
  name: string
  description: string
  enabled: boolean
  model_name: string
  strategy: RouteGroupStrategy
  access: RouteGroupAccess
  affinity: RouteGroupAffinity
  first_output_timeout_ms: number | null
  max_attempts: number
  members: RouteGroupMemberInput[]
  rules: RouteGroupRuleInput[]
  api_key_ids?: string[]
}

export type RouteExcludedCandidate = {
  site_id: string
  site_name: string
  site_slug?: string
  site_model_id: string
  upstream_model_name: string
  reason: string
}

export const routeGroupQueryKeys = {
  all: ['route-groups'] as const,
  list: () => [...routeGroupQueryKeys.all, 'list'] as const,
}

export async function listRouteGroups() {
  return apiFetch<{ items: RouteGroup[] }>('/api/v1/route-groups')
}

export async function createRouteGroup(input: RouteGroupInput) {
  return apiFetch<RouteGroup>('/api/v1/route-groups', { method: 'POST', body: input })
}

export async function updateRouteGroup(groupId: string, input: RouteGroupInput) {
  return apiFetch<RouteGroup>(`/api/v1/route-groups/${groupId}`, { method: 'PUT', body: input })
}

export async function updateRouteGroupStatus(groupId: string, enabled: boolean) {
  return apiFetch<RouteGroup>(`/api/v1/route-groups/${groupId}/status`, { method: 'PUT', body: { enabled } })
}

export async function deleteRouteGroup(groupId: string) {
  return apiFetch<void>(`/api/v1/route-groups/${groupId}`, { method: 'DELETE' })
}
