import { describe, expect, it } from 'vitest'
import type { RouteGroup, RouteGroupMember, RouteGroupRule } from '@/features/routes/api/route-groups'
import {
  affectedRestrictedKeys,
  buildRouteGroupInput,
  draftFromGroup,
  formatShare,
  hasDraftErrors,
  isPreserved,
  MAX_MEMBERS,
  validateDraft,
  withAPIKeys,
  withModels,
  type RouteGroupDraft,
} from './route-group-form'
import { move, moveSite, optionRow, type ModelDraft } from './route-group-sites'

function member(id: string, model: string, patch: Partial<RouteGroupMember> = {}): RouteGroupMember {
  return { id, tier: 1, weight: 1, enabled: true, kind: 'site_model', site_model_id: `sm-${id}`, site_id: `site-${id}`, site_name: id, model_key: model, ...patch }
}

function whole(id: string, model: string, patch: Partial<RouteGroupMember> = {}): RouteGroupMember {
  return { id, tier: 1, weight: 1, enabled: true, kind: 'model', canonical_model_id: `canonical-${model}`, model_key: model, ...patch }
}

function group(patch: Partial<RouteGroup> = {}): RouteGroup {
  return { id: 'group-1', name: 'Old Name', description: 'kept', enabled: false, model_name: 'alias', strategy: 'smart', access: 'all', members: [member('a', 'Alpha')], ...patch }
}

function rule(id: string, memberId: string, position: number, patch: Partial<RouteGroupRule> = {}): RouteGroupRule {
  return { id, member_id: memberId, member_index: 0, position, enabled: true, conditions: { has_image: true }, ...patch }
}

const tiers = (input: ReturnType<typeof buildRouteGroupInput>) => input.members.map((item) => [item.id, item.tier])
const roundTrip = (value: RouteGroup) => buildRouteGroupInput(draftFromGroup(value), value)

describe('route group draft conversion', () => {
  it('flattens levels in model order into increasing tiers and keeps ids, weights and state', () => {
    const value = group({
      members: [
        member('c', 'Beta', { tier: 7 }),
        member('a', 'Alpha', { tier: 2, weight: 3 }),
        member('b', 'Alpha', { tier: 2, enabled: false }),
      ],
    })
    const draft = draftFromGroup(value)

    expect(draft.preserved).toBeUndefined()
    expect(draft.models.map((model) => [model.key, model.sites.map((row) => row.same)])).toEqual([['Alpha', [false, true]], ['Beta', [false]]])
    const input = buildRouteGroupInput(draft, value)
    expect(tiers(input)).toEqual([['a', 1], ['b', 1], ['c', 2]])
    expect(input.members[0]).toMatchObject({ weight: 3, site_model_id: 'sm-a', canonical_model_id: undefined })
    expect(input.members[1].enabled).toBe(false)
  })

  it('keeps name, description and enabled state while the public name drives the name', () => {
    expect(roundTrip(group())).toMatchObject({ name: 'alias', model_name: 'alias', description: 'kept', enabled: false, api_key_ids: undefined })
  })

  it('keeps whole models and pinned keys as they are', () => {
    const input = roundTrip(group({
      members: [
        whole('a', 'Alpha'),
        member('b', 'Alpha', { kind: 'credential', site_credential_id: 'credential-1', credential_name: 'main', tier: 2 }),
      ],
    }))

    expect(input.members[0]).toMatchObject({ canonical_model_id: 'canonical-Alpha', site_model_id: undefined })
    expect(input.members[1]).toMatchObject({ site_model_id: 'sm-b', site_credential_id: 'credential-1', canonical_model_id: undefined })
  })

  it('round-trips members without a model', () => {
    const value = group({ members: [member('a', '', { model_key: null }), member('b', '', { model_key: null, tier: 2 })] })

    expect(draftFromGroup(value).models.map((model) => model.key)).toEqual(['member:a', 'member:b'])
    expect(tiers(roundTrip(value))).toEqual([['a', 1], ['b', 2]])
  })

  it('turns ordered members into one level each', () => {
    const value = group({ strategy: 'ordered', members: [member('a', 'Alpha'), member('b', 'Alpha'), member('c', 'Beta', { tier: 2 })] })
    const input = roundTrip(value)

    expect(input.strategy).toBe('smart')
    expect(tiers(input)).toEqual([['a', 1], ['b', 2], ['c', 3]])
  })

  it.each([
    ['a level holds two models', group({ strategy: 'weighted', members: [member('a', 'Alpha', { weight: 4 }), member('b', 'Beta'), member('c', 'Alpha', { tier: 3 })] })],
    ['the levels of one model are split', group({ strategy: 'ordered', members: [member('a', 'Alpha'), member('b', 'Beta'), member('c', 'Alpha', { tier: 5 })] })],
  ])('sends the original layout while untouched when %s', (_, value) => {
    const draft = draftFromGroup(value)

    expect(isPreserved(draft)).toBe(true)
    const input = buildRouteGroupInput({ ...draft, modelName: 'renamed', affinity: 'off' }, value)
    expect(input.strategy).toBe(value.strategy)
    expect(input.members.map((item) => [item.id, item.tier, item.weight])).toEqual(value.members.map((item) => [item.id, item.tier, item.weight]))
  })

  it('rebuilds a cross-model layout once models, sites or the strategy change', () => {
    const value = group({ strategy: 'weighted', members: [member('a', 'Alpha'), member('b', 'Beta'), member('c', 'Alpha', { tier: 2 })] })
    const draft = draftFromGroup(value)
    const reordered = withModels(draft, move(draft.models, 0, 1))
    const restrategized = { ...draft, strategy: 'cheapest' as const }

    expect(isPreserved(reordered)).toBe(false)
    expect(tiers(buildRouteGroupInput(reordered, value))).toEqual([['b', 1], ['a', 2], ['c', 3]])
    expect(tiers(buildRouteGroupInput(restrategized, value))).toEqual([['a', 1], ['c', 2], ['b', 3]])
  })

  it('keeps level flags in place when sites move', () => {
    const [model] = draftFromGroup(group({ members: [member('a', 'Alpha'), member('b', 'Alpha'), member('c', 'Alpha', { tier: 2 })] })).models

    expect(moveSite(model.sites, 2, 0).map((row) => [row.key, row.same])).toEqual([['c', false], ['a', true], ['b', false]])
  })

  it('gives new rows weight 1 and new groups the smart strategy', () => {
    const draft = draftFromGroup(null)
    const row = optionRow({ siteModelId: 'sm', siteId: 's', siteName: 'Alpha', upstreamName: 'x', priority: 9 })

    expect(draft).toMatchObject({ strategy: 'smart', affinity: 'auto', access: 'all', enabled: true })
    expect(row).toMatchObject({ weight: 1, same: false, enabled: true, kind: 'site_model' })
    expect(formatShare(0.005)).toBe('<1%')
  })
})

describe('route group rules mapping', () => {
  const value = group({
    members: [member('a', 'Alpha'), member('b', 'Alpha', { tier: 2 }), member('c', 'Beta', { tier: 3 })],
    rules: [
      rule('r2', 'c', 1, { scope: 'model', enabled: false, conditions: { protocols: ['messages'], max_input_tokens: 9 } }),
      rule('r1', 'b', 0, { conditions: { min_input_tokens: 0 } }),
    ],
  })
  const targets = (draft: RouteGroupDraft) => buildRouteGroupInput(draft, value).rules.map((item) => [item.id, item.scope, item.member_index])

  it('round-trips rules with their order, scope, state and exact conditions', () => {
    expect(roundTrip(value).rules).toEqual([
      { id: 'r1', member_index: 1, scope: 'member', enabled: true, conditions: { min_input_tokens: 0 } },
      { id: 'r2', member_index: 2, scope: 'model', enabled: false, conditions: { protocols: ['messages'], max_input_tokens: 9 } },
    ])
  })

  it('follows targets when models move', () => {
    const draft = draftFromGroup(value)

    expect(targets(withModels(draft, move(draft.models, 0, 1)))).toEqual([['r1', 'member', 2], ['r2', 'model', 0]])
  })

  it('turns a removed member into its model and drops rules of removed models', () => {
    const draft = draftFromGroup(value)
    const [alpha, beta] = draft.models

    expect(targets(withModels(draft, [{ ...alpha, sites: alpha.sites.slice(0, 1) }, beta]))).toEqual([['r1', 'model', 0], ['r2', 'model', 1]])
    expect(targets(withModels(draft, [alpha]))).toEqual([['r1', 'member', 1]])
  })

  it('points rules at the preserved member list while untouched', () => {
    const mixed = group({
      members: [member('a', 'Alpha'), member('b', 'Beta'), member('c', 'Alpha', { tier: 2 })],
      rules: [rule('r1', 'c', 0, { scope: 'model' }), rule('r2', 'b', 1)],
    })

    expect(roundTrip(mixed).rules.map((item) => [item.scope, item.member_index])).toEqual([['model', 0], ['member', 1]])
  })

  it('writes the edited token count and reports an invalid one', () => {
    const draft = draftFromGroup(value)
    const edit = (tokens: string) => ({ ...draft, rules: draft.rules.map((item) => (item.id === 'r1' ? { ...item, tokens } : item)) })

    expect(buildRouteGroupInput(edit('2000'), value).rules[0].conditions).toEqual({ min_input_tokens: 2000 })
    for (const tokens of ['', '-1', '1.5', 'many']) expect(validateDraft(edit(tokens)).tokens).toEqual(['r1'])
  })
})

describe('route group keys and validation', () => {
  const restricted = group({
    api_keys: [{ id: 'key-1', name: 'Restricted', restricted: true }, { id: 'key-2', name: 'Open', restricted: false }],
  })

  it('moves access with the key selection', () => {
    const none = draftFromGroup(null)
    const some = withAPIKeys(none, ['key-1'])

    expect(some.access).toBe('selected')
    expect(withAPIKeys({ ...some, access: 'all' }, ['key-1', 'key-2']).access).toBe('all')
    expect(withAPIKeys(some, []).access).toBe('all')
    expect(withAPIKeys({ ...none, access: 'selected' }, []).access).toBe('selected')
    expect(draftFromGroup(restricted).access).toBe('all')
  })

  it('sends keys only when they change or the group is new', () => {
    expect(buildRouteGroupInput({ ...draftFromGroup(restricted), apiKeyIds: ['key-2'] }, restricted).api_key_ids).toEqual(['key-2'])
    expect(buildRouteGroupInput(draftFromGroup(null), null).api_key_ids).toEqual([])
  })

  it('lists restricted keys whose reachable members change', () => {
    const draft = draftFromGroup(restricted)
    const disabled = draft.models.map((model) => ({ ...model, sites: model.sites.map((row) => ({ ...row, enabled: false })) }))

    expect(affectedRestrictedKeys(restricted, draft)).toEqual([])
    expect(affectedRestrictedKeys(restricted, withModels(draft, disabled)).map((key) => key.id)).toEqual(['key-1'])
  })

  it('round trips the attempt limit and checks its range', () => {
    expect(draftFromGroup(null).maxAttempts).toBe('6')
    expect(roundTrip(group()).max_attempts).toBe(6)
    for (const value of [1, 3, 10]) expect(roundTrip(group({ max_attempts: value })).max_attempts).toBe(value)

    const draft = draftFromGroup(group())
    for (const value of ['1', ' 20 ']) expect(validateDraft({ ...draft, maxAttempts: value }).attempts).toBeUndefined()
    for (const value of ['', '0', '21', '1.5', '-1', 'x', '1e1']) expect(validateDraft({ ...draft, maxAttempts: value }).attempts).toBe('attemptsRange')
  })

  it('requires a name, models and sites and checks limits', () => {
    expect(validateDraft(draftFromGroup(null))).toEqual({ modelName: 'modelNameRequired', models: 'modelsRequired' })

    const draft = draftFromGroup(group())
    const empty: ModelDraft = { key: 'Beta', modelKey: 'Beta', sites: [] }
    expect(validateDraft({ ...draft, models: [...draft.models, empty], timeoutSeconds: '0.5' })).toEqual({ sites: ['Beta'], timeout: 'timeoutRange' })
    expect(validateDraft({ ...draft, timeoutSeconds: '601' }).timeout).toBe('timeoutRange')

    const many = Array.from({ length: MAX_MEMBERS + 1 }, (_, index) => ({ ...draft.models[0].sites[0], key: String(index) }))
    expect(validateDraft({ ...draft, models: [{ ...draft.models[0], sites: many }] }).members).toBe('membersTooMany')
    expect(hasDraftErrors(validateDraft(draft))).toBe(false)
  })
})
