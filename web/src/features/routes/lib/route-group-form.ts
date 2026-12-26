import type {
  RouteGroup,
  RouteGroupAccess,
  RouteGroupAffinity,
  RouteGroupAPIKey,
  RouteGroupInput,
  RouteGroupMember,
  RouteGroupStrategy,
  RouteGroupUsage,
} from '@/features/routes/api/route-groups'
import {
  buildRuleInputs,
  draftRules,
  MAX_RULES,
  validateRule,
  type RuleDraft,
  type RuleDraftErrors,
} from '@/features/routes/lib/route-group-rules'

export const MAX_MEMBERS = 50
export const MAX_TIER = 100
export const MAX_WEIGHT = 100

export type MemberDraft = Omit<RouteGroupMember, 'id' | 'weight'> & {
  key: string
  id?: string
  weight: string
}

export type RouteGroupDraft = {
  name: string
  description: string
  enabled: boolean
  modelName: string
  strategy: RouteGroupStrategy
  access: RouteGroupAccess
  affinity: RouteGroupAffinity
  timeoutSeconds: string
  members: MemberDraft[]
  rules: RuleDraft[]
  apiKeyIds: string[]
}

export type RouteGroupDraftErrors = {
  name?: 'nameRequired'
  modelName?: 'modelNameRequired'
  timeout?: 'timeoutRange'
  members?: 'membersRequired' | 'membersTooMany'
  byMember: Record<string, { weight?: 'weightRange'; tier?: 'tierRange'; target?: 'duplicateMember' }>
  rules?: 'rulesTooMany'
  byRule: Record<string, RuleDraftErrors>
}

export function usesWeight(strategy: RouteGroupStrategy) {
  return strategy === 'weighted' || strategy === 'fastest' || strategy === 'smart'
}

export function draftFromGroup(group: RouteGroup | null): RouteGroupDraft {
  return {
    name: group?.name ?? '',
    description: group?.description ?? '',
    enabled: group?.enabled ?? true,
    modelName: group?.model_name ?? '',
    strategy: group?.strategy ?? 'weighted',
    access: group?.access ?? 'all',
    affinity: group?.affinity || 'auto',
    timeoutSeconds: group?.first_output_timeout_ms == null ? '' : String(group.first_output_timeout_ms / 1000),
    members: sortByTier((group?.members ?? []).map((member) => ({ ...member, key: member.id, weight: String(member.weight) }))),
    rules: draftRules(group?.rules ?? []),
    apiKeyIds: (group?.api_keys ?? []).map((apiKey) => apiKey.id),
  }
}

export function sortByTier<T extends { tier: number }>(members: T[]) {
  return [...members].sort((a, b) => a.tier - b.tier)
}

export function groupByTier<T extends { tier: number }>(members: T[]) {
  const tiers = new Map<number, T[]>()
  for (const member of sortByTier(members)) {
    const items = tiers.get(member.tier)
    if (items) items.push(member)
    else tiers.set(member.tier, [member])
  }
  return [...tiers].map(([tier, items]) => ({ tier, members: items }))
}

export function setMemberTier(members: MemberDraft[], key: string, tier: number) {
  const target = members.find((member) => member.key === key)
  if (!target || target.tier === tier) return members
  return sortByTier([...members.filter((member) => member.key !== key), { ...target, tier }])
}

export function moveMember(members: MemberDraft[], sourceKey: string, targetKey: string) {
  const from = members.findIndex((member) => member.key === sourceKey)
  const to = members.findIndex((member) => member.key === targetKey)
  if (from < 0 || to < 0 || from === to) return members
  const next = [...members]
  const [source] = next.splice(from, 1)
  next.splice(to, 0, { ...source, tier: members[to].tier })
  return next
}

export function removeMember(draft: Pick<RouteGroupDraft, 'members' | 'rules'>, key: string) {
  return {
    members: draft.members.filter((member) => member.key !== key),
    rules: draft.rules.filter((rule) => rule.memberKey !== key),
  }
}

export function memberTarget(member: Pick<MemberDraft, 'canonical_model_id' | 'site_model_id' | 'site_credential_id'>) {
  return member.site_model_id
    ? `site:${member.site_model_id}:${member.site_credential_id ?? ''}`
    : `model:${member.canonical_model_id ?? ''}`
}

function parseWeight(value: string) {
  const parsed = Number(value.trim())
  return Number.isInteger(parsed) && parsed >= 1 && parsed <= MAX_WEIGHT ? parsed : null
}

function parseTimeoutMs(value: string): number | null | false {
  const trimmed = value.trim()
  if (!trimmed) return null
  const parsed = Math.round(Number(trimmed) * 1000)
  return Number.isFinite(parsed) && parsed >= 1000 && parsed <= 600000 ? parsed : false
}

export function validateDraft(draft: RouteGroupDraft) {
  const errors: RouteGroupDraftErrors = { byMember: {}, byRule: {} }
  if (!draft.name.trim()) errors.name = 'nameRequired'
  if (!draft.modelName.trim()) errors.modelName = 'modelNameRequired'
  if (parseTimeoutMs(draft.timeoutSeconds) === false) errors.timeout = 'timeoutRange'
  if (!draft.members.length) errors.members = 'membersRequired'
  else if (draft.members.length > MAX_MEMBERS) errors.members = 'membersTooMany'

  const seen = new Set<string>()
  for (const member of draft.members) {
    const issue: RouteGroupDraftErrors['byMember'][string] = {}
    const target = memberTarget(member)
    if (seen.has(target)) issue.target = 'duplicateMember'
    seen.add(target)
    if (!Number.isInteger(member.tier) || member.tier < 1 || member.tier > MAX_TIER) issue.tier = 'tierRange'
    if (usesWeight(draft.strategy) && parseWeight(member.weight) == null) issue.weight = 'weightRange'
    if (Object.keys(issue).length) errors.byMember[member.key] = issue
  }
  if (draft.rules.length > MAX_RULES) errors.rules = 'rulesTooMany'
  const memberKeys = new Set(draft.members.map((member) => member.key))
  for (const rule of draft.rules) {
    const issue = validateRule(rule, memberKeys)
    if (Object.keys(issue).length) errors.byRule[rule.key] = issue
  }
  return errors
}

export function hasDraftErrors(errors: RouteGroupDraftErrors) {
  return Boolean(errors.name || errors.modelName || errors.timeout || errors.members || errors.rules
    || Object.keys(errors.byMember).length || Object.keys(errors.byRule).length)
}

function sameIds(a: string[], b: string[]) {
  if (a.length !== b.length) return false
  const set = new Set(a)
  return b.every((id) => set.has(id))
}

export function buildRouteGroupInput(draft: RouteGroupDraft, original: RouteGroup | null): RouteGroupInput {
  const timeout = parseTimeoutMs(draft.timeoutSeconds)
  const keysUnchanged = original && sameIds(draft.apiKeyIds, (original.api_keys ?? []).map((apiKey) => apiKey.id))
  const members = sortByTier(draft.members)
  return {
    name: draft.name.trim(),
    description: draft.description.trim(),
    enabled: draft.enabled,
    model_name: draft.modelName.trim(),
    strategy: draft.strategy,
    access: draft.access,
    affinity: draft.affinity,
    first_output_timeout_ms: timeout === false ? null : timeout,
    members: members.map((member) => ({
      id: member.id,
      tier: member.tier,
      weight: parseWeight(member.weight) ?? 1,
      enabled: member.enabled,
      canonical_model_id: member.site_model_id ? undefined : member.canonical_model_id ?? undefined,
      site_model_id: member.site_model_id ?? undefined,
      site_credential_id: member.site_model_id ? member.site_credential_id ?? undefined : undefined,
    })),
    rules: buildRuleInputs(draft.rules, members.map((member) => member.key)),
    api_key_ids: keysUnchanged ? undefined : draft.apiKeyIds,
  }
}

export function configuredShares(members: Array<{ key: string; tier: number; weight: string | number; enabled: boolean }>) {
  const totals = new Map<number, number>()
  const weights = members.map((member) => ({
    member,
    weight: member.enabled ? parseWeight(String(member.weight)) ?? 0 : 0,
  }))
  for (const { member, weight } of weights) totals.set(member.tier, (totals.get(member.tier) ?? 0) + weight)
  return new Map(weights.flatMap(({ member, weight }) => (
    weight > 0 ? [[member.key, weight / (totals.get(member.tier) ?? weight)] as const] : []
  )))
}

export function usageShares(members: Array<{ id: string; tier: number }>, usage: RouteGroupUsage) {
  const requests = new Map(usage.members.map((item) => [item.member_id, item.requests]))
  const tierRequests = new Map<number, number>()
  for (const member of members) {
    tierRequests.set(member.tier, (tierRequests.get(member.tier) ?? 0) + (requests.get(member.id) ?? 0))
  }
  return new Map(members.map((member) => {
    const count = requests.get(member.id) ?? 0
    const total = tierRequests.get(member.tier) ?? 0
    return [member.id, { requests: count, share: total > 0 ? count / total : null }] as const
  }))
}

function rangeSignature(members: Array<Pick<MemberDraft, 'canonical_model_id' | 'site_model_id' | 'site_credential_id' | 'enabled'>>) {
  return members.filter((member) => member.enabled).map(memberTarget).sort().join('|')
}

export function affectedRestrictedKeys(original: RouteGroup | null, draft: RouteGroupDraft): RouteGroupAPIKey[] {
  if (!original || rangeSignature(original.members) === rangeSignature(draft.members)) return []
  const selected = new Set(draft.apiKeyIds)
  return (original.api_keys ?? []).filter((apiKey) => apiKey.restricted && selected.has(apiKey.id))
}

export function formatShare(value: number) {
  const percent = value * 100
  if (percent > 0 && percent < 1) return '<1%'
  return `${Math.round(percent)}%`
}

export function memberLabel(
  member: Pick<RouteGroupMember, 'kind' | 'model_key' | 'model_display_name' | 'site_name' | 'upstream_name' | 'credential_name'>,
  allSitesLabel: string,
) {
  if (member.kind === 'model') return `${member.model_display_name || member.model_key || '-'} · ${allSitesLabel}`
  const target = `${member.site_name || '-'} → ${member.upstream_name || '-'}`
  return member.kind === 'credential' ? `${target} · ${member.credential_name || '-'}` : target
}
