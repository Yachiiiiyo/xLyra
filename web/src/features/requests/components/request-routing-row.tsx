import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { Badge } from '@/components/ui/badge'
import { requestRouting } from '@/features/requests/lib/request-routing'
import { listRouteGroups, routeGroupQueryKeys } from '@/features/routes/api/route-groups'
import { ruleNumber } from '@/features/routes/lib/route-group-rules'
import { seatFactorEntries, speedBand } from '@/features/routes/lib/route-seat-factors'

export function RequestRoutingRow({ metadata }: { metadata?: Record<string, unknown> }) {
  const { t } = useTranslation('requests')
  const routing = requestRouting(metadata)
  const groupsQuery = useQuery({
    queryKey: routeGroupQueryKeys.list(),
    queryFn: listRouteGroups,
    enabled: Boolean(routing.ruleId),
  })
  const factors = seatFactorEntries(routing.strategy, routing.factors, routing.effectiveWeight)
  if (!routing.affinity && !routing.ruleId && !factors.length) return null

  const number = routing.ruleId
    ? (groupsQuery.data?.items ?? []).map((group) => ruleNumber(group.rules ?? [], routing.ruleId as string)).find((value) => value != null)
    : null

  return (
    <div className="min-w-0 space-y-2 border-t border-separator py-3">
      <div className="text-caption-1 font-medium text-label-3">{t('detail.routing.title')}</div>
      <div className="flex min-w-0 flex-wrap items-center gap-x-6 gap-y-2">
        {routing.affinity ? (
          <Item label={t(routing.affinity.applied ? 'detail.routing.affinityApplied' : 'detail.routing.affinitySkipped')}>
            {t(`detail.routing.reasons.${routing.affinity.reason}`, { defaultValue: routing.affinity.reason })}
          </Item>
        ) : null}
        {routing.ruleId ? (
          <Item label={t('detail.routing.rule')}>
            {number != null ? t('detail.routing.ruleNumber', { number }) : routing.ruleId}
          </Item>
        ) : null}
        {factors.map((entry) => {
          const band = entry.key === 'speed' && routing.strategy === 'fastest' && routing.factors ? speedBand(routing.factors.speed) : null
          return (
            <Item key={entry.key} label={t(`detail.routing.factors.${entry.key}`)}>
              {band ? t(`detail.routing.bands.${band}`) : entry.value ?? t('detail.routing.noData')}
            </Item>
          )
        })}
      </div>
    </div>
  )
}

function Item({ label, children }: { label: string; children: string }) {
  return (
    <span className="inline-flex min-w-0 items-center gap-1.5">
      <span className="shrink-0 text-footnote leading-5 text-label-3">{label}</span>
      <Badge variant="neutral" className="max-w-full rounded-inner px-2 py-0.5 text-footnote">
        <span className="truncate">{children}</span>
      </Badge>
    </span>
  )
}
