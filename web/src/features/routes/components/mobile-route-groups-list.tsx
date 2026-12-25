import { useTranslation } from 'react-i18next'
import { Switch } from '@/components/ui/switch'
import { RouteGroupSummary } from '@/features/routes/components/route-group-summary'
import { RouteGroupActions, type RouteGroupListProps } from '@/features/routes/components/route-group-actions'

export function MobileRouteGroupsList(props: RouteGroupListProps) {
  const { t } = useTranslation('routes')
  return (
    <div className="space-y-3">
      {props.groups.map((group) => (
        <div key={group.id} className="overflow-hidden rounded-card mat-regular">
          <div className="space-y-2 p-3">
            <div className="flex items-start justify-between gap-3">
              <RouteGroupSummary group={group} />
              <Switch
                checked={props.pendingStatus?.groupId === group.id ? props.pendingStatus.enabled : group.enabled}
                disabled={Boolean(props.pendingStatus)}
                aria-label={t('groups.actions.enable', { name: group.name })}
                onCheckedChange={(enabled) => props.onToggleEnabled(group, enabled)}
              />
            </div>
            <div className="flex justify-end">
              <RouteGroupActions {...props} group={group} />
            </div>
          </div>
          {props.expandedId === group.id ? (
            <div className="border-t border-separator px-3 py-3">{props.renderDetails(group)}</div>
          ) : null}
        </div>
      ))}
    </div>
  )
}
