import { describe, expect, it } from 'vitest'
import type { RouteGroupRule } from '@/features/routes/api/route-groups'
import { kindConditions, RULE_KINDS, ruleKind, ruleNumber, ruleSummary } from './route-group-rules'
import { seatFactorEntries } from './route-seat-factors'

const rules = [
  { id: 'rule-2', position: 1 },
  { id: 'rule-1', position: 0 },
] as RouteGroupRule[]

describe('route group rules', () => {
  it('recognises only exact conditions as named kinds', () => {
    for (const kind of RULE_KINDS) expect(ruleKind(kindConditions(kind))).toBe(kind)
    expect(ruleKind({ reasoning_efforts: ['max'] })).toBe('effort')
    expect(ruleKind({ min_input_tokens: 0 })).toBe('long')
    for (const conditions of [{}, { has_image: false }, { has_image: true, protocols: ['chat'] }, { reasoning_efforts: ['low', 'high'] }, { reasoning_efforts: [] }, { max_input_tokens: 1 }]) {
      expect(ruleKind(conditions)).toBeNull()
    }
  })

  it('summarizes custom conditions', () => {
    const t = (key: string) => key

    expect(ruleSummary({ protocols: ['chat'], has_image: false }, t)).toBe('groups.rules.protocolNames.chat · groups.rules.image.without')
  })

  it('numbers rules by their order and lists factors per strategy', () => {
    const factors = { health: 1, speed: 0.5, price: 0.25, quota: 1.5, first_output_ms: null }

    expect(ruleNumber(rules, 'rule-2')).toBe(2)
    expect(ruleNumber(rules, 'gone')).toBeNull()
    expect(seatFactorEntries('fastest', factors, 3).map((entry) => entry.key)).toEqual(['firstOutput', 'speed'])
    expect(seatFactorEntries('smart', factors, 3).map((entry) => entry.value)).toEqual([null, '×1', '×0.5', '×0.25', '×1.5', '3'])
    expect(seatFactorEntries('weighted', factors, 3)).toEqual([])
  })
})
