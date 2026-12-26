import { describe, expect, it } from 'vitest'
import type { RouteGroup, RouteGroupMember } from '@/features/routes/api/route-groups'
import { buildRouteGroupInput, draftFromGroup, hasDraftErrors, moveMember, removeMember, setMemberTier, validateDraft } from './route-group-form'
import { emptyRule, moveRule, previewFeatures, ruleConditions, ruleNumber } from './route-group-rules'
import { seatFactorEntries } from './route-seat-factors'

function member(id: string, patch: Partial<RouteGroupMember> = {}): RouteGroupMember {
  return { id, tier: 1, weight: 1, enabled: true, kind: 'model', canonical_model_id: `canonical-${id}`, ...patch }
}

const group: RouteGroup = {
  id: 'group-1',
  name: 'Coding',
  enabled: true,
  model_name: 'coding-main',
  strategy: 'smart',
  affinity: 'session',
  access: 'all',
  members: [member('a'), member('b', { tier: 2 })],
  rules: [
    { id: 'rule-2', member_id: 'a', member_index: 0, position: 1, enabled: false, conditions: { has_image: false, time_start: '22:00', time_end: '06:00' } },
    { id: 'rule-1', member_id: 'b', member_index: 1, position: 0, enabled: true, conditions: { protocols: ['messages'], min_input_tokens: 0, max_input_tokens: 9000, reasoning_efforts: ['high'] } },
  ],
}

describe('route group rules', () => {
  it('round-trips existing rules with their ids and order', () => {
    const input = buildRouteGroupInput(draftFromGroup(group), group)

    expect(input.affinity).toBe('session')
    expect(input.rules).toEqual([
      { id: 'rule-1', member_index: 1, enabled: true, conditions: group.rules![1].conditions },
      { id: 'rule-2', member_index: 0, enabled: false, conditions: group.rules![0].conditions },
    ])
  })

  it('always sends rules and defaults new groups to automatic stickiness', () => {
    expect(buildRouteGroupInput(draftFromGroup(null), null)).toMatchObject({ affinity: 'auto', rules: [] })
  })

  it('keeps rules on their member after adding, moving tiers and reordering', () => {
    const draft = draftFromGroup(group)
    draft.members = [...draft.members, { ...draft.members[0], key: 'new', id: undefined, tier: 2, canonical_model_id: 'canonical-new' }]
    draft.members = setMemberTier(draft.members, 'a', 3)
    draft.members = moveMember(draft.members, 'new', 'b')
    draft.rules = moveRule([...draft.rules, { ...emptyRule('added', 'new'), image: 'with' }], 2, -2)
    const input = buildRouteGroupInput(draft, group)
    const target = (index: number) => input.members[index].canonical_model_id

    expect(input.members.map((item) => item.canonical_model_id)).toEqual(['canonical-new', 'canonical-b', 'canonical-a'])
    expect(input.rules.map((rule) => [rule.id, target(rule.member_index)])).toEqual([
      [undefined, 'canonical-new'],
      ['rule-1', 'canonical-b'],
      ['rule-2', 'canonical-a'],
    ])
  })

  it('removes the rules of a removed member', () => {
    const next = removeMember(draftFromGroup(group), 'b')

    expect(next.members.map((item) => item.key)).toEqual(['a'])
    expect(next.rules.map((rule) => rule.id)).toEqual(['rule-2'])
  })

  it('mirrors the server validation beside each field', () => {
    const draft = draftFromGroup(group)
    draft.rules = [
      emptyRule('empty', 'a'),
      { ...emptyRule('order', 'a'), minTokens: '10', maxTokens: '9' },
      { ...emptyRule('number', 'gone'), minTokens: '-1', maxTokens: '1.5' },
      { ...emptyRule('pair', 'a'), timeStart: '09:00' },
      { ...emptyRule('same', 'a'), timeStart: '09:00', timeEnd: '09:00' },
      { ...emptyRule('format', 'a'), timeStart: '9:00', timeEnd: '10:00' },
      { ...emptyRule('valid', 'a'), image: 'without' },
    ]
    const errors = validateDraft(draft)

    expect(errors.byRule).toEqual({
      empty: { conditions: 'ruleConditionRequired' },
      order: { maxTokens: 'ruleTokenOrder' },
      number: { member: 'ruleMemberRequired', minTokens: 'ruleTokens', maxTokens: 'ruleTokens' },
      pair: { timeEnd: 'ruleTimePair' },
      same: { timeEnd: 'ruleTimeSame' },
      format: { timeStart: 'ruleTimeFormat' },
    })
    expect(hasDraftErrors(errors)).toBe(true)
    expect(validateDraft({ ...draft, rules: Array.from({ length: 21 }, (_, index) => ({ ...emptyRule(String(index), 'a'), image: 'with' as const })) }).rules).toBe('rulesTooMany')
  })

  it('omits the image condition when any image state is allowed', () => {
    expect(ruleConditions({ ...emptyRule('r', 'a'), maxTokens: '5' })).toEqual({ max_input_tokens: 5 })
  })

  it('validates weights for every weighted strategy', () => {
    for (const strategy of ['weighted', 'fastest', 'smart'] as const) {
      const draft = { ...draftFromGroup(group), strategy }
      draft.members[0] = { ...draft.members[0], weight: '0' }
      expect(validateDraft(draft).byMember.a).toEqual({ weight: 'weightRange' })
    }
  })

  it('builds preview features only from filled inputs', () => {
    expect(previewFeatures({ protocol: '', inputTokens: '', hasImage: false, effort: '', time: '' })).toEqual({})
    expect(previewFeatures({ protocol: 'chat', inputTokens: '12', hasImage: true, effort: 'low', time: '23:00' }))
      .toEqual({ protocol: 'chat', input_tokens: 12, has_image: true, reasoning_effort: 'low', time: '23:00' })
    expect(previewFeatures({ protocol: '', inputTokens: 'many', hasImage: false, effort: '', time: '' })).toBeNull()
  })

  it('numbers rules by their order and lists factors per strategy', () => {
    const factors = { health: 1, speed: 0.5, price: 0.25, quota: 1.5, first_output_ms: null }

    expect(ruleNumber(group.rules!, 'rule-2')).toBe(2)
    expect(ruleNumber(group.rules!, 'gone')).toBeNull()
    expect(seatFactorEntries('fastest', factors, 3).map((entry) => entry.key)).toEqual(['firstOutput', 'speed'])
    expect(seatFactorEntries('smart', factors, 3).map((entry) => entry.value)).toEqual([null, '×1', '×0.5', '×0.25', '×1.5', '3'])
    expect(seatFactorEntries('weighted', factors, 3)).toEqual([])
  })
})
