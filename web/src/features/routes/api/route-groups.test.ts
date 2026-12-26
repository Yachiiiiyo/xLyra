import { beforeEach, describe, expect, it, vi } from 'vitest'
import { apiFetch, APIError } from '@/lib/http'
import { previewRouteGroup } from './route-groups'

vi.mock('@/lib/http', () => {
  class MockAPIError extends Error {
    code?: string
    constructor(code?: string) {
      super(code)
      this.code = code
    }
  }
  return { apiFetch: vi.fn(), APIError: MockAPIError }
})

const features = { protocol: 'chat', input_tokens: 0, has_image: true, reasoning_effort: 'high', time: '08:30' }
const rule = { id: 'rule-1', position: 0 }

describe('route group preview request', () => {
  beforeEach(() => vi.mocked(apiFetch).mockReset())

  it('sends the request features when selecting and reads the matched rule', async () => {
    vi.mocked(apiFetch).mockResolvedValue({ selected: { rank: 1 }, rule })

    const result = await previewRouteGroup('group-1', '', features)

    expect(vi.mocked(apiFetch).mock.calls[0][1]).toMatchObject({ body: { route_group_id: 'group-1', ...features } })
    expect(result.rule).toEqual(rule)
  })

  it('sends the same features to the candidate fallback', async () => {
    const Failure = APIError as unknown as new (code: string) => Error
    vi.mocked(apiFetch).mockRejectedValueOnce(new Failure('route_select_failed')).mockResolvedValueOnce({ items: [], rule })

    const result = await previewRouteGroup('group-1', 's', features)
    const url = new URL(String(vi.mocked(apiFetch).mock.calls[1][0]), 'http://localhost')

    expect(Object.fromEntries(url.searchParams)).toEqual({
      group_id: 'group-1', session: 's', protocol: 'chat', input_tokens: '0', has_image: 'true', reasoning_effort: 'high', time: '08:30',
    })
    expect(result.rule).toEqual(rule)
  })
})
