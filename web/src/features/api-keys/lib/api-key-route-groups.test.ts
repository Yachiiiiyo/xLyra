import { afterEach, describe, expect, it, vi } from 'vitest'
import { createDownstreamAPIKey, type DownstreamAPIKey } from '@/features/api-keys/api/api-keys'
import { formValuesFromAPIKey, toUpdateInput } from '@/features/api-keys/lib/api-key-utils'
import type { RouteGroup } from '@/features/routes/api/route-groups'
import { automaticRouteGroups, isRouteGroupOnlyScope, mappingTargetGroupNames } from './api-key-route-groups'

const groups = [
  { id: 'open', model_name: 'open-group', enabled: true, access: 'all' },
  { id: 'chosen', model_name: 'chosen-group', enabled: true, access: 'selected' },
  { id: 'off', model_name: 'off-group', enabled: false, access: 'all' },
] as RouteGroup[]

const unrestricted = { sitePolicy: 'allow_all', modelPolicy: 'allow_all', siteModelIds: [], routeGroupIds: [] } as const
const groupOnly = { sitePolicy: 'allow_all', modelPolicy: 'allow_list', siteModelIds: [], routeGroupIds: ['chosen'] } as const

const apiKey = {
  id: 'key-1', name: 'Key', status: 'active', model_policy: 'allow_list', site_policy: 'allow_all', sites: [],
} as unknown as DownstreamAPIKey

afterEach(() => vi.unstubAllGlobals())

describe('API key route groups', () => {
  it('includes open groups automatically only for unrestricted keys', () => {
    expect(automaticRouteGroups(groups, { ...unrestricted, siteModelIds: [], routeGroupIds: [] }).map((group) => group.id)).toEqual(['open'])
    expect(automaticRouteGroups(groups, { ...groupOnly, siteModelIds: [], routeGroupIds: ['chosen'] })).toEqual([])
    expect(mappingTargetGroupNames(groups, { ...groupOnly, siteModelIds: [], routeGroupIds: ['chosen'] })).toEqual(['chosen-group'])
  })

  it('recognizes a key that can only use route groups', () => {
    expect(isRouteGroupOnlyScope({ ...groupOnly, siteModelIds: [], routeGroupIds: ['chosen'] })).toBe(true)
    expect(isRouteGroupOnlyScope({ ...groupOnly, siteModelIds: [], routeGroupIds: [] })).toBe(false)
  })

  it('keeps unknown route groups unknown so saving leaves them unchanged', () => {
    expect(formValuesFromAPIKey(null).routeGroupIds).toEqual([])
    expect(formValuesFromAPIKey({ ...apiKey, route_group_ids: [] }).routeGroupIds).toEqual([])
    expect(formValuesFromAPIKey(apiKey).routeGroupIds).toBeUndefined()
    expect(formValuesFromAPIKey({ ...apiKey, route_group_ids: null }).routeGroupIds).toBeUndefined()
    expect(isRouteGroupOnlyScope({ ...groupOnly, siteModelIds: [], routeGroupIds: undefined })).toBe(false)
    expect(toUpdateInput({ ...apiKey, route_group_ids: ['chosen'] }, {}).routeGroupIds).toBeUndefined()
  })

  it('sends the selection with an empty model list', async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response('{}', { headers: { 'content-type': 'application/json' } }))
    vi.stubGlobal('fetch', fetchMock)

    await createDownstreamAPIKey({
      name: 'Key', modelPolicy: 'allow_list', siteModelIds: [], sitePolicy: 'allow_all', siteIds: [], siteGroupIds: [],
      quotaUnlimited: true, quotaDailyUnlimited: true, quotaWeeklyUnlimited: true, routeGroupIds: ['chosen'],
    })

    expect(JSON.parse(fetchMock.mock.calls[0][1].body)).toMatchObject({
      model_policy: 'allow_list', site_model_ids: [], route_group_ids: ['chosen'],
    })
  })
})
