import { PencilLine, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { CardAction, CardFooter, CardHeading, CardMetric, CardMetrics, ItemCard } from '@/components/ui/card'
import { Switch } from '@/components/ui/switch'
import { RouteGroupModelMark } from '@/features/routes/components/route-group-model-mark'
import type { RouteGroupListProps } from '@/features/routes/components/route-groups-list'
import { keysText, siteCountText } from '@/features/routes/lib/route-group-list'
import { modelName } from '@/features/routes/lib/route-group-sites'

export function MobileRouteGroupsList(props: RouteGroupListProps) {
  const { t } = useTranslation('routes')
  if (!props.rows.length) return <>{props.emptyState}</>
  return (
    <div className="space-y-3">
      {props.rows.map((row) => {
        const { group, models } = row
        const view = () => props.onView(row)
        return (
          <ItemCard key={group.id} onClick={view}>
            <CardHeading
              leading={models[0] ? <RouteGroupModelMark model={models[0]} catalog={props.catalog} /> : null}
              title={group.model_name}
              trailing={(
                <span onClick={(event) => event.stopPropagation()}>
                  <Switch
                    checked={props.pendingStatus?.groupId === group.id ? props.pendingStatus.enabled : group.enabled}
                    disabled={Boolean(props.pendingStatus)}
                    aria-label={t('groups.actions.enable', { name: group.model_name })}
                    onCheckedChange={(enabled) => props.onToggleEnabled(group, enabled)}
                  />
                </span>
              )}
            />
            <CardMetrics>
              <CardMetric label={t('groups.list.primary')} value={models[0] ? modelName(models[0]) : '-'} interactive />
              <CardMetric label={t('groups.list.backups')} value={models.length > 1 ? t('groups.list.modelCount', { count: models.length - 1 }) : '-'} interactive />
              <CardMetric label={t('groups.models.sites')} value={siteCountText(row, props.catalog, t)} interactive />
              <CardMetric label={t('groups.fields.keys')} value={keysText(group, t)} />
            </CardMetrics>
            <CardFooter onClick={(event) => event.stopPropagation()}>
              <CardAction label={t('groups.actions.edit')} onClick={() => props.onEdit(group)}><PencilLine /></CardAction>
              <CardAction label={t('groups.actions.delete')} className="text-danger hover:text-danger" disabled={props.pendingStatus?.groupId === group.id} onClick={() => props.onDelete(group)}><Trash2 /></CardAction>
            </CardFooter>
          </ItemCard>
        )
      })}
    </div>
  )
}
