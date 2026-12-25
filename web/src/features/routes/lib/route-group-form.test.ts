import { describe, expect, it } from 'vitest'
import type { RouteGroup, RouteGroupMember } from '@/features/routes/api/route-groups'
import {
  affectedRestrictedKeys,
  buildRouteGroupInput,
  configuredShares,
  draftFromGroup,
  formatShare,
  hasDraftErrors,
  moveMember,
  setMemberTier,
  usageShares,
  validateDraft,
} from './route-group-form'

function member(id: string, patch: Partial<RouteGroupMember> = {}): RouteGroupMember {
  return { id, tier: 1, weight: 1, enabled: true, kind: 'model', canonical_model_id: `canonical-${id}`, ...patch }
}

const group: RouteGroup = {
  id: 'group-1',
  name: 'Coding',
  enabled: true,
  model_name: 'coding-main',
  strategy: 'weighted',
  access: 'all',
  first_output_timeout_ms: 15000,
  members: [
    member('b', { tier: 2 }),
    member('a', { weight: 3 }),
    member('c', { kind: 'credential', canonical_model_id: null, site_model_id: 'site-model-1', site_credential_id: 'credential-1' }),
  ],
  api_keys: [
    { id: 'key-restricted', name: 'Restricted', restricted: true },
    { id: 'key-open', name: 'Open', restricted: false },
  ],
}

describe('route group payload', () => {
  it('keeps member ids, orders by tier and sends one target per member', () => {
    const input = buildRouteGroupInput(draftFromGroup(group), group)

    expect(input.members.map((item) => item.id)).toEqual(['a', 'c', 'b'])
    expect(input.members[0]).toMatchObject({ canonical_model_id: 'canonical-a', weight: 3 })
    expect(input.members[1]).toMatchObject({ site_model_id: 'site-model-1', site_credential_id: 'credential-1' })
    expect(input.members[1].canonical_model_id).toBeUndefined()
    expect(input.first_output_timeout_ms).toBe(15000)
    expect(input.api_key_ids).toBeUndefined()
  })

  it('sends the key selection when it changes or the group is new', () => {
    const draft = { ...draftFromGroup(group), apiKeyIds: ['key-open'], timeoutSeconds: '' }

    expect(buildRouteGroupInput(draft, group)).toMatchObject({ api_key_ids: ['key-open'], first_output_timeout_ms: null })
    expect(buildRouteGroupInput(draftFromGroup(null), null).api_key_ids).toEqual([])
  })

  it('defaults new groups to weighted and all keys', () => {
    expect(draftFromGroup(null)).toMatchObject({ strategy: 'weighted', access: 'all', enabled: true })
  })
})

describe('route group validation', () => {
  it('requires names and members', () => {
    expect(validateDraft(draftFromGroup(null))).toMatchObject({
      name: 'nameRequired',
      modelName: 'modelNameRequired',
      members: 'membersRequired',
    })
    expect(hasDraftErrors(validateDraft(draftFromGroup(group)))).toBe(false)
  })

  it('checks timeout, weight and duplicate targets', () => {
    const draft = draftFromGroup(group)
    draft.timeoutSeconds = '0.5'
    draft.members[0] = { ...draft.members[0], weight: '101' }
    draft.members.push({ ...draft.members[1], key: 'copy', id: undefined })
    const errors = validateDraft(draft)

    expect(errors.timeout).toBe('timeoutRange')
    expect(errors.byMember.a).toEqual({ weight: 'weightRange' })
    expect(errors.byMember.copy).toEqual({ target: 'duplicateMember' })
    expect(validateDraft({ ...draft, strategy: 'ordered' }).byMember.a).toBeUndefined()
  })
})

describe('member ordering and shares', () => {
  it('reorders members and moves them between tiers', () => {
    const { members } = draftFromGroup(group)

    expect(moveMember(members, 'c', 'a').map((item) => item.key)).toEqual(['c', 'a', 'b'])
    expect(moveMember(members, 'a', 'b').find((item) => item.key === 'a')?.tier).toBe(2)
    expect(setMemberTier(members, 'a', 2).map((item) => item.key)).toEqual(['c', 'b', 'a'])
  })

  it('computes configured shares within a tier and ignores disabled members', () => {
    const shares = configuredShares([
      { key: 'a', tier: 1, weight: '3', enabled: true },
      { key: 'b', tier: 1, weight: '1', enabled: true },
      { key: 'c', tier: 1, weight: '9', enabled: false },
      { key: 'd', tier: 2, weight: '1', enabled: true },
    ])

    expect([...shares]).toEqual([['a', 0.75], ['b', 0.25], ['d', 1]])
    expect(formatShare(0.004)).toBe('<1%')
  })

  it('computes actual shares within a tier', () => {
    const shares = usageShares(group.members, {
      window_hours: 24,
      total: 10,
      members: [{ member_id: 'a', requests: 6, share: 0.6 }, { member_id: 'c', requests: 2, share: 0.2 }],
    })

    expect(shares.get('a')).toEqual({ requests: 6, share: 0.75 })
    expect(shares.get('b')).toEqual({ requests: 0, share: null })
  })
})

describe('affected restricted keys', () => {
  it('lists restricted keys when the reachable members change', () => {
    const draft = draftFromGroup(group)
    draft.members = draft.members.slice(1)

    expect(affectedRestrictedKeys(group, draft).map((key) => key.name)).toEqual(['Restricted'])
  })

  it('ignores order, tier and weight changes, removed keys and new groups', () => {
    const draft = draftFromGroup(group)
    draft.members = setMemberTier(draft.members, 'a', 3).map((item) => ({ ...item, weight: '7' }))

    expect(affectedRestrictedKeys(group, draft)).toEqual([])
    expect(affectedRestrictedKeys(group, { ...draft, members: [], apiKeyIds: ['key-open'] })).toEqual([])
    expect(affectedRestrictedKeys(null, draft)).toEqual([])
  })
})
