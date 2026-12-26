import type { RouteGroupRule, RouteGroupRuleConditions } from '@/features/routes/api/route-groups'

export const MAX_RULES = 20
export const DEFAULT_LONG_INPUT_TOKENS = 100000
export const HIGH_EFFORTS = ['high', 'xhigh', 'max', 'ultra']
export const RULE_KINDS = ['image', 'long', 'effort'] as const

export type RuleKind = (typeof RULE_KINDS)[number]

export function ruleKind(conditions: RouteGroupRuleConditions): RuleKind | null {
  const keys = Object.entries(conditions).filter(([, value]) => value !== undefined && value !== null).map(([key]) => key)
  if (keys.length !== 1) return null
  if (keys[0] === 'has_image') return conditions.has_image === true ? 'image' : null
  if (keys[0] === 'min_input_tokens') return 'long'
  if (keys[0] !== 'reasoning_efforts') return null
  const efforts = conditions.reasoning_efforts ?? []
  return efforts.length && efforts.every((effort) => HIGH_EFFORTS.includes(effort)) ? 'effort' : null
}

export function kindConditions(kind: RuleKind): RouteGroupRuleConditions {
  if (kind === 'image') return { has_image: true }
  if (kind === 'long') return { min_input_tokens: DEFAULT_LONG_INPUT_TOKENS }
  return { reasoning_efforts: [...HIGH_EFFORTS] }
}

export function parseTokens(value: string): number | null {
  const trimmed = value.trim()
  const parsed = Number(trimmed)
  return /^\d+$/.test(trimmed) && Number.isSafeInteger(parsed) ? parsed : null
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
