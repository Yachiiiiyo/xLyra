import { useTranslation } from 'react-i18next'
import { Badge } from '@/components/ui/badge'
import type { RouteGroup } from '@/features/routes/api/route-groups'
import { memberLabel, sortByTier } from '@/features/routes/lib/route-group-form'

const SUMMARY_LIMIT = 3

export function RouteGroupSummary({ group }: { group: RouteGroup }) {
  const { t } = useTranslation('routes')
  const members = sortByTier(group.members)
  const rest = members.length - SUMMARY_LIMIT

  return (
    <div className="min-w-0 space-y-1.5">
      <div className="truncate text-headline text-label">{group.name}</div>
      <div className="break-all font-mono text-footnote text-label-2">{group.model_name}</div>
      <div className="flex flex-wrap items-center gap-1.5">
        <Badge variant="neutral">{t(`groups.strategies.${group.strategy}.label`, { defaultValue: group.strategy })}</Badge>
        <Badge variant="neutral">{t(`groups.access.${group.access}.label`)}</Badge>
        {group.overrides_model ? <Badge variant="warning">{t('groups.overridesModel')}</Badge> : null}
      </div>
      <div className="break-all text-footnote text-label-3">
        {members.slice(0, SUMMARY_LIMIT).map((member) => memberLabel(member, t('groups.allSites'))).join(', ')}
        {rest > 0 ? ` ${t('groups.more', { count: rest })}` : ''}
      </div>
    </div>
  )
}
