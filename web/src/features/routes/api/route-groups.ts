import { APIError, apiFetch } from '@/lib/http'
import type { RouteCandidateItem } from '@/features/routes/api/routes'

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

export type RouteGroupRule = {
  id: string
  member_id: string
  member_index: number
  position: number
  enabled: boolean
  conditions: RouteGroupRuleConditions
}

export type RouteGroupRuleInput = {
  id?: string
  member_index: number
  enabled: boolean
  conditions: RouteGroupRuleConditions
}

export type RouteRequestFeatures = {
  protocol?: string
  input_tokens?: number
  has_image?: boolean
  reasoning_effort?: string
  time?: string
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
  members: RouteGroupMemberInput[]
  rules: RouteGroupRuleInput[]
  api_key_ids?: string[]
}

export type RouteGroupMemberOption = {
  site_model_id: string
  site_id: string
  site_name: string
  upstream_name: string
  credentials: Array<{ id: string; name: string }>
}

export type RouteGroupUsage = {
  window_hours: number
  total: number
  members: Array<{ member_id: string; requests: number; share: number }>
}

export type RouteGroupCandidate = RouteCandidateItem & {
  member?: { id: string; tier: number; weight: number } | null
  credential_pinned?: boolean
  canonical_model?: { id: string; model_key: string }
  factors?: RouteSeatFactors | null
  effective_weight?: number | null
}

export type RouteExcludedCandidate = {
  site_id: string
  site_name: string
  site_slug?: string
  site_model_id: string
  upstream_model_name: string
  reason: string
}

export type RouteGroupPreviewResult = {
  items: RouteGroupCandidate[]
  excluded: RouteExcludedCandidate[]
  rule: { id: string; position: number } | null
}

export const routeGroupQueryKeys = {
  all: ['route-groups'] as const,
  list: () => [...routeGroupQueryKeys.all, 'list'] as const,
  memberOptions: (canonicalModelId: string) => [...routeGroupQueryKeys.all, 'member-options', canonicalModelId] as const,
  usage: (groupId: string) => [...routeGroupQueryKeys.all, 'usage', groupId] as const,
  preview: (groupId: string, session: string, features: RouteRequestFeatures = {}) =>
    [...routeGroupQueryKeys.all, 'preview', groupId, session, features] as const,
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

export async function listRouteGroupMemberOptions(canonicalModelId: string) {
  const params = new URLSearchParams({ canonical_model_id: canonicalModelId })
  return apiFetch<{ items: RouteGroupMemberOption[] }>(`/api/v1/route-groups/member-options?${params.toString()}`)
}

export async function getRouteGroupUsage(groupId: string) {
  return apiFetch<RouteGroupUsage>(`/api/v1/route-groups/${groupId}/usage`)
}

export async function previewRouteGroup(
  groupId: string,
  session: string,
  features: RouteRequestFeatures = {},
): Promise<RouteGroupPreviewResult> {
  try {
    const result = await apiFetch<{
      selected: RouteGroupCandidate
      failover?: RouteGroupCandidate[] | null
      excluded?: RouteExcludedCandidate[] | null
      rule?: RouteGroupPreviewResult['rule']
    }>('/api/v1/routes/select', {
      method: 'POST',
      body: { route_group_id: groupId, session: session || undefined, failover_limit: 200, ...features },
    })
    return { items: [result.selected, ...(result.failover ?? [])], excluded: result.excluded ?? [], rule: result.rule ?? null }
  } catch (error) {
    if (!(error instanceof APIError) || error.code !== 'route_select_failed') throw error
    const params = new URLSearchParams({ group_id: groupId })
    if (session) params.set('session', session)
    for (const [key, value] of Object.entries(features)) {
      if (value !== undefined) params.set(key, String(value))
    }
    const result = await apiFetch<{
      items?: RouteGroupCandidate[] | null
      excluded?: RouteExcludedCandidate[] | null
      rule?: RouteGroupPreviewResult['rule']
    }>(`/api/v1/routes/candidates?${params.toString()}`)
    return { items: result.items ?? [], excluded: result.excluded ?? [], rule: result.rule ?? null }
  }
}
