import { useTranslation } from 'react-i18next'
import { Switch } from '@/components/ui/switch'
import { RouteGroupSummary } from '@/features/routes/components/route-group-summary'
import { RouteGroupActions, type RouteGroupListProps } from '@/features/routes/components/route-group-actions'

export function RouteGroupsList(props: RouteGroupListProps) {
  const { t } = useTranslation('routes')
  return (
    <div className="space-y-3">
      {props.groups.map((group) => (
        <div key={group.id} className="overflow-hidden rounded-card mat-regular">
          <div className="flex items-center gap-4 px-4 py-3">
            <div className="min-w-0 flex-1">
              <RouteGroupSummary group={group} />
            </div>
            <Switch
              checked={props.pendingStatus?.groupId === group.id ? props.pendingStatus.enabled : group.enabled}
              disabled={Boolean(props.pendingStatus)}
              aria-label={t('groups.actions.enable', { name: group.name })}
              onCheckedChange={(enabled) => props.onToggleEnabled(group, enabled)}
            />
            <RouteGroupActions {...props} group={group} />
          </div>
          {props.expandedId === group.id ? (
            <div className="border-t border-separator px-4 py-4">{props.renderDetails(group)}</div>
          ) : null}
        </div>
      ))}
    </div>
  )
}
