import type {
  RouteGroupRule,
  RouteGroupRuleConditions,
  RouteGroupRuleInput,
  RouteRequestFeatures,
} from '@/features/routes/api/route-groups'

export const MAX_RULES = 20
export const RULE_PROTOCOLS = ['chat', 'responses', 'messages', 'gemini']
export const RULE_EFFORTS = ['auto', 'none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra']

export type RuleImage = 'any' | 'with' | 'without'

export type RuleDraft = {
  key: string
  id?: string
  memberKey: string
  enabled: boolean
  protocols: string[]
  minTokens: string
  maxTokens: string
  image: RuleImage
  efforts: string[]
  timeStart: string
  timeEnd: string
}

export type RuleDraftErrors = {
  member?: 'ruleMemberRequired'
  conditions?: 'ruleConditionRequired'
  minTokens?: 'ruleTokens'
  maxTokens?: 'ruleTokens' | 'ruleTokenOrder'
  timeStart?: 'ruleTimePair' | 'ruleTimeFormat'
  timeEnd?: 'ruleTimePair' | 'ruleTimeFormat' | 'ruleTimeSame'
}

export type PreviewFeatureDraft = {
  protocol: string
  inputTokens: string
  hasImage: boolean
  effort: string
  time: string
}

export const EMPTY_PREVIEW_FEATURES: PreviewFeatureDraft = { protocol: '', inputTokens: '', hasImage: false, effort: '', time: '' }

const TIME_PATTERN = /^([01]\d|2[0-3]):[0-5]\d$/

export function emptyRule(key: string, memberKey: string): RuleDraft {
  return { key, memberKey, enabled: true, protocols: [], minTokens: '', maxTokens: '', image: 'any', efforts: [], timeStart: '', timeEnd: '' }
}

export function draftRules(rules: RouteGroupRule[]): RuleDraft[] {
  return [...rules].sort((a, b) => a.position - b.position).map((rule) => ({
    key: rule.id,
    id: rule.id,
    memberKey: rule.member_id,
    enabled: rule.enabled,
    protocols: rule.conditions.protocols ?? [],
    minTokens: rule.conditions.min_input_tokens == null ? '' : String(rule.conditions.min_input_tokens),
    maxTokens: rule.conditions.max_input_tokens == null ? '' : String(rule.conditions.max_input_tokens),
    image: rule.conditions.has_image == null ? 'any' : rule.conditions.has_image ? 'with' : 'without',
    efforts: rule.conditions.reasoning_efforts ?? [],
    timeStart: rule.conditions.time_start ?? '',
    timeEnd: rule.conditions.time_end ?? '',
  }))
}

export function parseTokens(value: string): number | undefined | null {
  const trimmed = value.trim()
  if (!trimmed) return undefined
  const parsed = Number(trimmed)
  return /^\d+$/.test(trimmed) && Number.isSafeInteger(parsed) ? parsed : null
}

export function ruleConditions(rule: RuleDraft): RouteGroupRuleConditions {
  const conditions: RouteGroupRuleConditions = {}
  if (rule.protocols.length) conditions.protocols = rule.protocols
  const min = parseTokens(rule.minTokens)
  const max = parseTokens(rule.maxTokens)
  if (min != null) conditions.min_input_tokens = min
  if (max != null) conditions.max_input_tokens = max
  if (rule.image !== 'any') conditions.has_image = rule.image === 'with'
  if (rule.efforts.length) conditions.reasoning_efforts = rule.efforts
  if (rule.timeStart) conditions.time_start = rule.timeStart
  if (rule.timeEnd) conditions.time_end = rule.timeEnd
  return conditions
}

export function validateRule(rule: RuleDraft, memberKeys: Set<string>): RuleDraftErrors {
  const errors: RuleDraftErrors = {}
  if (!memberKeys.has(rule.memberKey)) errors.member = 'ruleMemberRequired'
  const min = parseTokens(rule.minTokens)
  const max = parseTokens(rule.maxTokens)
  if (min === null) errors.minTokens = 'ruleTokens'
  if (max === null) errors.maxTokens = 'ruleTokens'
  else if (min != null && max != null && min > max) errors.maxTokens = 'ruleTokenOrder'
  if (rule.timeStart || rule.timeEnd) {
    if (!rule.timeStart) errors.timeStart = 'ruleTimePair'
    else if (!TIME_PATTERN.test(rule.timeStart)) errors.timeStart = 'ruleTimeFormat'
    if (!rule.timeEnd) errors.timeEnd = 'ruleTimePair'
    else if (!TIME_PATTERN.test(rule.timeEnd)) errors.timeEnd = 'ruleTimeFormat'
    else if (rule.timeEnd === rule.timeStart) errors.timeEnd = 'ruleTimeSame'
  }
  const empty = !rule.protocols.length && !rule.minTokens.trim() && !rule.maxTokens.trim()
    && rule.image === 'any' && !rule.efforts.length && !rule.timeStart && !rule.timeEnd
  if (empty) errors.conditions = 'ruleConditionRequired'
  return errors
}

export function buildRuleInputs(rules: RuleDraft[], memberKeys: string[]): RouteGroupRuleInput[] {
  return rules.map((rule) => ({
    id: rule.id,
    member_index: memberKeys.indexOf(rule.memberKey),
    enabled: rule.enabled,
    conditions: ruleConditions(rule),
  }))
}

export function moveRule(rules: RuleDraft[], index: number, offset: number) {
  const target = index + offset
  if (target < 0 || target >= rules.length) return rules
  const next = [...rules]
  const [rule] = next.splice(index, 1)
  next.splice(target, 0, rule)
  return next
}

export function previewFeatures(draft: PreviewFeatureDraft): RouteRequestFeatures | null {
  const tokens = parseTokens(draft.inputTokens)
  if (tokens === null || (draft.time && !TIME_PATTERN.test(draft.time))) return null
  const features: RouteRequestFeatures = {}
  if (draft.protocol) features.protocol = draft.protocol
  if (tokens !== undefined) features.input_tokens = tokens
  if (draft.hasImage) features.has_image = true
  if (draft.effort) features.reasoning_effort = draft.effort
  if (draft.time) features.time = draft.time
  return features
}

export function ruleNumber(rules: RouteGroupRule[], id: string) {
  const index = [...rules].sort((a, b) => a.position - b.position).findIndex((rule) => rule.id === id)
  return index < 0 ? null : index + 1
}

export function ruleSummary(
  conditions: RouteGroupRuleConditions,
  t: (key: string, options?: Record<string, unknown>) => string,
) {
  const names = (group: string, values: string[]) => values
    .map((value) => t(`groups.rules.${group}.${value}`, { defaultValue: value }))
    .join(' / ')
  const parts: string[] = []
  if (conditions.protocols?.length) parts.push(names('protocolNames', conditions.protocols))
  if (conditions.min_input_tokens != null) parts.push(t('groups.rules.summary.min', { value: conditions.min_input_tokens }))
  if (conditions.max_input_tokens != null) parts.push(t('groups.rules.summary.max', { value: conditions.max_input_tokens }))
  if (conditions.has_image != null) parts.push(t(conditions.has_image ? 'groups.rules.image.with' : 'groups.rules.image.without'))
  if (conditions.reasoning_efforts?.length) {
    parts.push(t('groups.rules.summary.effort', { value: names('effortNames', conditions.reasoning_efforts) }))
  }
  if (conditions.time_start && conditions.time_end) {
    parts.push(t('groups.rules.summary.time', { start: conditions.time_start, end: conditions.time_end }))
  }
  return parts.join(' · ')
}
