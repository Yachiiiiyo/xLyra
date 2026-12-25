import { useTranslation } from 'react-i18next'
import { Badge } from '@/components/ui/badge'
import type { RouteExcludedCandidate } from '@/features/routes/api/route-groups'

const EXCLUDED_REASONS = new Set([
  'site_disabled',
  'site_type',
  'model_inactive',
  'endpoint',
  'image_tool_disabled',
  'no_key',
  'not_allowed',
  'excluded',
  'cooling_hard',
])

export function RouteExcludedList({ items }: { items: RouteExcludedCandidate[] }) {
  const { t } = useTranslation('routes')
  if (!items.length) return null

  return (
    <div className="space-y-2">
      <div className="text-footnote font-medium text-label-2">{t('excluded.title')}</div>
      <ul className="divide-y divide-separator">
        {items.map((item, index) => (
          <li key={`${item.site_model_id}-${index}`} className="flex flex-wrap items-center justify-between gap-2 py-2">
            <span className="min-w-0 break-all text-body text-label-2">{`${item.site_name} → ${item.upstream_model_name}`}</span>
            <Badge variant="neutral">{t(`excluded.reasons.${EXCLUDED_REASONS.has(item.reason) ? item.reason : 'other'}`)}</Badge>
          </li>
        ))}
      </ul>
    </div>
  )
}
