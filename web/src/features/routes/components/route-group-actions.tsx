import type { ReactNode } from 'react'
import { ChevronDown, Pencil, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button } from '@/components/ui/button'
import type { RouteGroup } from '@/features/routes/api/route-groups'

export type RouteGroupListProps = {
  groups: RouteGroup[]
  expandedId: string | null
  pendingStatus?: { groupId: string; enabled: boolean }
  onToggleExpanded: (groupId: string) => void
  onToggleEnabled: (group: RouteGroup, enabled: boolean) => void
  onEdit: (group: RouteGroup) => void
  onDelete: (group: RouteGroup) => void
  renderDetails: (group: RouteGroup) => ReactNode
}

export function RouteGroupActions({
  group,
  pendingStatus,
  expandedId,
  onToggleExpanded,
  onEdit,
  onDelete,
}: Omit<RouteGroupListProps, 'groups' | 'renderDetails' | 'onToggleEnabled'> & { group: RouteGroup }) {
  const { t } = useTranslation('routes')
  return (
    <div className="flex shrink-0 items-center gap-1">
      <Button
        variant="ghost"
        size="icon"
        aria-expanded={expandedId === group.id}
        aria-label={t('groups.actions.details', { name: group.name })}
        onClick={() => onToggleExpanded(group.id)}
      >
        <ChevronDown className={`h-4 w-4 transition-transform ${expandedId === group.id ? 'rotate-180' : ''}`} />
      </Button>
      <Button variant="ghost" size="icon" aria-label={t('groups.actions.edit', { name: group.name })} onClick={() => onEdit(group)}>
        <Pencil className="h-4 w-4" />
      </Button>
      <Button
        variant="ghost"
        size="icon"
        className="text-label-2 hover:text-danger"
        disabled={pendingStatus?.groupId === group.id}
        aria-label={t('groups.actions.delete', { name: group.name })}
        onClick={() => onDelete(group)}
      >
        <Trash2 className="h-4 w-4" />
      </Button>
    </div>
  )
}
