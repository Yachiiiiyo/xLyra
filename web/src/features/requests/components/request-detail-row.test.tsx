import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createInstance } from 'i18next'
import { renderToStaticMarkup } from 'react-dom/server'
import { I18nextProvider } from 'react-i18next'
import { beforeAll, describe, expect, it } from 'vitest'
import { requestQueryKeys, type RequestLogItem } from '@/features/requests/api/requests'
import { routeGroupQueryKeys } from '@/features/routes/api/route-groups'
import translations from '@/locales/zh/requests.json'
import { RequestDetailContent } from './request-detail-row'

const i18n = createInstance()
beforeAll(async () => {
  await i18n.init({ lng: 'zh', resources: { zh: { requests: translations } }, interpolation: { escapeValue: false } })
})

describe('request detail response model', () => {
  it.each([
    ['glm-5.3-flash', 'bg-fill-3'],
    ['z-ai/glm-5.3-flash', 'bg-warning/16'],
    ['different-model', 'bg-danger/16'],
  ])('shows the observed response model with the correct color: %s', (responseModel, color) => {
    const item: RequestLogItem = {
      id: 'log-1', request_id: 'req-1', success: true, created_at: '',
      api_key: {}, site: {}, usage: {}, model: {}, requested_model: 'glm-5.3-flash',
      upstream_response_model: responseModel,
    }
    const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } })
    client.setQueryData(requestQueryKeys.detail(item.id), { request: item })
    const markup = renderToStaticMarkup(
      <QueryClientProvider client={client}>
        <I18nextProvider i18n={i18n}>
          <RequestDetailContent item={item} />
        </I18nextProvider>
      </QueryClientProvider>,
    )
    expect(markup).toContain('>响应模型</span>')
    expect(markup).toContain(`>${responseModel}</span>`)
    const responseBadge = markup.match(/<(?:span|div) class="([^"]*)" title="[^"]*" aria-label="[^"]*"><span class="truncate">[^<]*<\/span><\/(?:span|div)>/)?.[1]
    expect(responseBadge).toContain(color)
    client.clear()
  })
})

describe('request detail failure rendering', () => {
  it('renders overload reason, upstream error code, error type, and pretty-printed stream error detail fallback', () => {
    const streamDetail = '{"type":"response.failed","response":{"status":"failed","error":{"type":"service_unavailable_error","code":"server_is_overloaded","message":"The server is currently overloaded."}}}'
    const item: RequestLogItem = {
      id: 'log-stream-overload',
      request_id: 'req-stream-overload',
      success: false,
      status_code: 200,
      upstream_status_code: 200,
      error_type: 'upstream_stream_error',
      upstream_error_code: 'server_is_overloaded',
      stream_error_detail: streamDetail,
      created_at: '',
      api_key: {},
      site: { name: 'Primary', site_type: 'openai' },
      usage: {},
      model: {},
      requested_model: 'gpt-5',
    }
    const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } })
    client.setQueryData(requestQueryKeys.detail(item.id), { request: item })
    const markup = renderToStaticMarkup(
      <QueryClientProvider client={client}>
        <I18nextProvider i18n={i18n}>
          <RequestDetailContent item={item} />
        </I18nextProvider>
      </QueryClientProvider>,
    )

    expect(markup).toContain('>失败原因</span>')
    expect(markup).toContain('>上游服务繁忙</span>')
    expect(markup).toContain('>上游错误码</span>')
    expect(markup).toContain('>server_is_overloaded</code>')
    expect(markup).toContain('>错误类型</span>')
    expect(markup).toContain('>upstream_stream_error</code>')
    expect(markup).toContain('service_unavailable_error')
    expect(markup).toContain('The server is currently overloaded.')
    expect(markup).not.toContain('>上游响应中断</span>')
    client.clear()
  })

  it('hides upstream failure reason badge for gateway-local failures while keeping error type and payload', () => {
    const item: RequestLogItem = {
      id: 'log-gateway-rate-limit',
      request_id: 'req-gateway-rate-limit',
      stage: 'rate_limit',
      attempt: 0,
      success: false,
      status_code: 429,
      upstream_status_code: 0,
      error_type: 'rate_limit_exceeded',
      failure_response: { error: { code: 'rate_limit_exceeded', message: 'too many requests' } },
      created_at: '',
      api_key: {},
      site: {},
      usage: {},
      model: {},
      requested_model: 'gpt-5',
    }
    const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } })
    client.setQueryData(requestQueryKeys.detail(item.id), { request: item })
    const markup = renderToStaticMarkup(
      <QueryClientProvider client={client}>
        <I18nextProvider i18n={i18n}>
          <RequestDetailContent item={item} />
        </I18nextProvider>
      </QueryClientProvider>,
    )

    expect(markup).not.toContain('>失败原因</span>')
    expect(markup).not.toContain('>触发上游限流</span>')
    expect(markup).toContain('>错误类型</span>')
    expect(markup).toContain('>rate_limit_exceeded</code>')
    expect(markup).toContain('too many requests')
    client.clear()
  })

  it('falls back to status_code when upstream_status_code is zero on upstream failure', () => {
    const item: RequestLogItem = {
      id: 'log-upstream-zero-status',
      request_id: 'req-upstream-zero-status',
      attempt: 1,
      success: false,
      status_code: 502,
      upstream_status_code: 0,
      error_type: 'upstream_failed',
      created_at: '',
      api_key: {},
      site: { name: 'Primary', site_type: 'openai' },
      usage: {},
      model: {},
      requested_model: 'gpt-5',
    }
    const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } })
    client.setQueryData(requestQueryKeys.detail(item.id), { request: item })
    const markup = renderToStaticMarkup(
      <QueryClientProvider client={client}>
        <I18nextProvider i18n={i18n}>
          <RequestDetailContent item={item} />
        </I18nextProvider>
      </QueryClientProvider>,
    )

    expect(markup).toContain('>失败原因</span>')
    expect(markup).toContain('>上游服务异常</span>')
    client.clear()
  })
})

describe('request detail routing', () => {
  function renderRouting(metadata: Record<string, unknown>) {
    const item: RequestLogItem = { id: 'log-route', request_id: 'req-route', success: true, created_at: '', api_key: {}, site: {}, usage: {}, model: {} }
    const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } })
    client.setQueryData(requestQueryKeys.detail(item.id), { request: { ...item, metadata } })
    client.setQueryData(routeGroupQueryKeys.list(), { items: [{ rules: [{ id: 'rule-1', position: 0 }] }] })
    const markup = renderToStaticMarkup(
      <QueryClientProvider client={client}>
        <I18nextProvider i18n={i18n}>
          <RequestDetailContent item={item} />
        </I18nextProvider>
      </QueryClientProvider>,
    )
    client.clear()
    return markup
  }

  it('explains stickiness, the matched rule and the seat factors', () => {
    const html = renderRouting({
      route_affinity: { applied: false, reason: 'rule' },
      route_group: { rule_id: 'rule-1', strategy: 'fastest', factors: { health: 1, speed: 1, price: 1, quota: 1, first_output_ms: 300 } },
    })

    for (const text of ['未沿用原渠道', '条件规则优先', '命中规则', '规则 1', '300 ms']) expect(html).toContain(text)
    expect(html).not.toContain('剩余额度')
  })

  it('shows unknown reasons and unknown rules as received', () => {
    const html = renderRouting({ route_affinity: { applied: true, reason: 'brand_new' }, route_group: { rule_id: 'rule-gone' } })

    expect(html).toContain('brand_new')
    expect(html).toContain('rule-gone')
  })

  it('stays hidden without routing details', () => {
    expect(renderRouting({})).not.toContain('>路由</div>')
  })
})
