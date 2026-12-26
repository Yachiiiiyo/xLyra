import type {
  RouteGroup,
  RouteGroupAccess,
  RouteGroupAffinity,
  RouteGroupAPIKey,
  RouteGroupInput,
  RouteGroupMember,
  RouteGroupMemberInput,
  RouteGroupRuleConditions,
  RouteGroupRuleScope,
  RouteGroupStrategy,
} from '@/features/routes/api/route-groups'
import { ATTEMPT_BUDGET } from '@/features/routes/lib/route-group-plan'
import { parseTokens, ruleKind } from '@/features/routes/lib/route-group-rules'
import type { ModelDraft, SiteRow } from '@/features/routes/lib/route-group-sites'

export const MAX_MEMBERS = 200

export type RuleDraft = {
  key: string
  id?: string
  enabled: boolean
  conditions: RouteGroupRuleConditions
  tokens: string
  scope: RouteGroupRuleScope
  modelKey: string
  rowKey?: string
}

type SentRow = { row: SiteRow; modelKey: string; tier: number }

export type RouteGroupDraft = {
  modelName: string
  enabled: boolean
  models: ModelDraft[]
  strategy: RouteGroupStrategy
  affinity: RouteGroupAffinity
  timeoutSeconds: string
  maxAttempts: string
  access: RouteGroupAccess
  apiKeyIds: string[]
  rules: RuleDraft[]
  preserved?: { rows: SentRow[]; strategy: RouteGroupStrategy; signature: string }
}

export type RouteGroupDraftErrors = {
  modelName?: 'modelNameRequired'
  models?: 'modelsRequired'
  sites?: string[]
  timeout?: 'timeoutRange'
  attempts?: 'attemptsRange'
  members?: 'membersTooMany'
  tokens?: string[]
}

function memberRow(member: RouteGroupMember): SiteRow {
  return {
    key: member.id,
    id: member.id,
    kind: member.kind,
    canonicalModelId: member.canonical_model_id ?? undefined,
    siteModelId: member.site_model_id ?? undefined,
    credentialId: member.site_credential_id ?? undefined,
    siteId: member.site_id ?? undefined,
    siteName: member.site_name ?? '',
    upstreamName: member.upstream_name ?? '',
    credentialName: member.credential_name ?? '',
    same: false,
    weight: member.weight,
    enabled: member.enabled,
  }
}

function memberModelKey(member: RouteGroupMember) {
  return member.model_key || `member:${member.id}`
}

function signature(models: ModelDraft[], strategy: RouteGroupStrategy) {
  return JSON.stringify([strategy, models.map((model) => [
    model.key,
    model.sites.map((row) => [row.key, row.same, row.weight, row.enabled]),
  ])])
}

function loadMembers(group: RouteGroup) {
  const sorted = [...group.members].sort((a, b) => a.tier - b.tier)
  const ordered = group.strategy === 'ordered'
  const models = new Map<string, ModelDraft>()
  const lastLevel = new Map<string, number>()
  let level = -1
  let levelModel = ''
  let expressible = true
  sorted.forEach((member, index) => {
    const key = memberModelKey(member)
    if (ordered || index === 0 || member.tier !== sorted[index - 1].tier) {
      level += 1
      levelModel = key
      const previous = lastLevel.get(key)
      if (previous !== undefined && previous !== level - 1) expressible = false
    } else if (key !== levelModel) {
      expressible = false
    }
    const model = models.get(key) ?? { key, modelKey: member.model_key ?? '', sites: [] }
    models.set(key, model)
    model.sites.push({ ...memberRow(member), same: lastLevel.get(key) === level })
    lastLevel.set(key, level)
  })
  return { models: [...models.values()], expressible }
}

export function draftFromGroup(group: RouteGroup | null): RouteGroupDraft {
  const { models, expressible } = group ? loadMembers(group) : { models: [], expressible: true }
  const strategy = group ? (group.strategy === 'ordered' ? 'smart' : group.strategy) : 'smart'
  const rules = [...(group?.rules ?? [])].sort((a, b) => a.position - b.position).flatMap((rule): RuleDraft[] => {
    const target = group?.members.find((member) => member.id === rule.member_id) ?? group?.members[rule.member_index]
    if (!target) return []
    const scope = rule.scope ?? 'member'
    return [{
      key: rule.id,
      id: rule.id,
      enabled: rule.enabled,
      conditions: rule.conditions,
      tokens: rule.conditions.min_input_tokens == null ? '' : String(rule.conditions.min_input_tokens),
      scope,
      modelKey: memberModelKey(target),
      rowKey: scope === 'member' ? target.id : undefined,
    }]
  })
  return {
    modelName: group?.model_name ?? '',
    enabled: group?.enabled ?? true,
    models,
    strategy,
    affinity: group?.affinity || 'auto',
    timeoutSeconds: group?.first_output_timeout_ms == null ? '' : String(group.first_output_timeout_ms / 1000),
    maxAttempts: String(group?.max_attempts || ATTEMPT_BUDGET),
    access: group?.access ?? 'all',
    apiKeyIds: (group?.api_keys ?? []).map((apiKey) => apiKey.id),
    rules,
    preserved: group && !expressible
      ? {
          rows: group.members.map((member) => ({ row: memberRow(member), modelKey: memberModelKey(member), tier: member.tier })),
          strategy: group.strategy,
          signature: signature(models, strategy),
        }
      : undefined,
  }
}

export function isPreserved(draft: RouteGroupDraft) {
  return Boolean(draft.preserved && draft.preserved.signature === signature(draft.models, draft.strategy))
}

export function flattenModels(models: ModelDraft[]): SentRow[] {
  let tier = 0
  return models.flatMap((model) => model.sites.map((row, index) => {
    if (index === 0 || !row.same) tier += 1
    return { row, modelKey: model.key, tier }
  }))
}

function sentRows(draft: RouteGroupDraft) {
  return draft.preserved && isPreserved(draft) ? draft.preserved.rows : flattenModels(draft.models)
}

export function syncRules(rules: RuleDraft[], models: ModelDraft[]) {
  return rules.flatMap((rule): RuleDraft[] => {
    const model = models.find((item) => item.key === rule.modelKey)
    if (!model) return []
    if (rule.scope === 'member' && !model.sites.some((row) => row.key === rule.rowKey)) {
      return [{ ...rule, scope: 'model', rowKey: undefined }]
    }
    return [rule]
  })
}

export function withModels(draft: RouteGroupDraft, models: ModelDraft[]): RouteGroupDraft {
  return { ...draft, models, rules: syncRules(draft.rules, models) }
}

export function withAPIKeys(draft: RouteGroupDraft, apiKeyIds: string[]): RouteGroupDraft {
  let { access } = draft
  if (!apiKeyIds.length && draft.apiKeyIds.length) access = 'all'
  else if (apiKeyIds.length && !draft.apiKeyIds.length && access === 'all') access = 'selected'
  return { ...draft, apiKeyIds, access }
}

function parseTimeoutMs(value: string): number | null | false {
  const trimmed = value.trim()
  if (!trimmed) return null
  const parsed = Math.round(Number(trimmed) * 1000)
  return Number.isFinite(parsed) && parsed >= 1000 && parsed <= 600000 ? parsed : false
}

export function parseMaxAttempts(value: string): number | null {
  const trimmed = value.trim()
  const parsed = Number(trimmed)
  return /^\d+$/.test(trimmed) && parsed >= 1 && parsed <= 20 ? parsed : null
}

export function validateDraft(draft: RouteGroupDraft) {
  const errors: RouteGroupDraftErrors = {}
  if (!draft.modelName.trim()) errors.modelName = 'modelNameRequired'
  if (!draft.models.length) errors.models = 'modelsRequired'
  const empty = draft.models.filter((model) => !model.sites.length).map((model) => model.key)
  if (empty.length) errors.sites = empty
  if (parseTimeoutMs(draft.timeoutSeconds) === false) errors.timeout = 'timeoutRange'
  if (parseMaxAttempts(draft.maxAttempts) === null) errors.attempts = 'attemptsRange'
  if (sentRows(draft).length > MAX_MEMBERS) errors.members = 'membersTooMany'
  const tokens = draft.rules.filter((rule) => ruleKind(rule.conditions) === 'long' && parseTokens(rule.tokens) === null).map((rule) => rule.key)
  if (tokens.length) errors.tokens = tokens
  return errors
}

export function hasDraftErrors(errors: RouteGroupDraftErrors) {
  return Object.keys(errors).length > 0
}

function memberInput({ row, tier }: SentRow): RouteGroupMemberInput {
  const whole = row.kind === 'model'
  return {
    id: row.id,
    tier,
    weight: row.weight,
    enabled: row.enabled,
    canonical_model_id: whole ? row.canonicalModelId : undefined,
    site_model_id: whole ? undefined : row.siteModelId,
    site_credential_id: whole ? undefined : row.credentialId,
  }
}

function ruleConditions(rule: RuleDraft): RouteGroupRuleConditions {
  if (ruleKind(rule.conditions) !== 'long') return rule.conditions
  const tokens = parseTokens(rule.tokens)
  return tokens === null ? rule.conditions : { ...rule.conditions, min_input_tokens: tokens }
}

function sameIds(a: string[], b: string[]) {
  if (a.length !== b.length) return false
  const set = new Set(a)
  return b.every((id) => set.has(id))
}

export function buildRouteGroupInput(draft: RouteGroupDraft, original: RouteGroup | null): RouteGroupInput {
  const timeout = parseTimeoutMs(draft.timeoutSeconds)
  const keysUnchanged = original && sameIds(draft.apiKeyIds, (original.api_keys ?? []).map((apiKey) => apiKey.id))
  const rows = sentRows(draft)
  const name = draft.modelName.trim()
  return {
    name,
    description: original?.description ?? '',
    enabled: draft.enabled,
    model_name: name,
    strategy: draft.preserved && isPreserved(draft) ? draft.preserved.strategy : draft.strategy,
    access: draft.access,
    affinity: draft.affinity,
    first_output_timeout_ms: timeout === false ? null : timeout,
    max_attempts: parseMaxAttempts(draft.maxAttempts) ?? ATTEMPT_BUDGET,
    members: rows.map(memberInput),
    rules: draft.rules.map((rule) => ({
      id: rule.id,
      member_index: rows.findIndex((item) => (rule.scope === 'member' ? item.row.key === rule.rowKey : item.modelKey === rule.modelKey)),
      scope: rule.scope,
      enabled: rule.enabled,
      conditions: ruleConditions(rule),
    })),
    api_key_ids: keysUnchanged ? undefined : draft.apiKeyIds,
  }
}

type Target = Pick<RouteGroupMemberInput, 'enabled' | 'canonical_model_id' | 'site_model_id' | 'site_credential_id'> | RouteGroupMember

function rangeSignature(members: Target[]) {
  return members
    .filter((member) => member.enabled)
    .map((member) => (member.site_model_id
      ? `site:${member.site_model_id}:${member.site_credential_id ?? ''}`
      : `model:${member.canonical_model_id ?? ''}`))
    .sort()
    .join('|')
}

export function affectedRestrictedKeys(original: RouteGroup | null, draft: RouteGroupDraft): RouteGroupAPIKey[] {
  if (!original || rangeSignature(original.members) === rangeSignature(sentRows(draft).map(memberInput))) return []
  const selected = new Set(draft.apiKeyIds)
  return (original.api_keys ?? []).filter((apiKey) => apiKey.restricted && selected.has(apiKey.id))
}

export function formatShare(value: number) {
  const percent = value * 100
  if (percent > 0 && percent < 1) return '<1%'
  return `${Math.round(percent)}%`
}
