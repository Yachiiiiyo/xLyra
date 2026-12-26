import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus, Split } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { ConfirmDialog } from '@/components/common/confirm-dialog'
import { EmptyState } from '@/components/common/empty-state'
import { ErrorState } from '@/components/common/error-state'
import { PageHeader } from '@/components/common/page-header'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { downstreamAPIKeyQueryKeys } from '@/features/api-keys/api/api-keys'
import {
  deleteRouteGroup,
  listRouteGroups,
  routeGroupQueryKeys,
  updateRouteGroupStatus,
  type RouteGroup,
} from '@/features/routes/api/route-groups'
import { MobileRouteGroupsList } from '@/features/routes/components/mobile-route-groups-list'
import type { RouteGroupListProps } from '@/features/routes/components/route-group-actions'
import { RouteGroupEditor } from '@/features/routes/components/route-group-editor'
import { RouteGroupPreview } from '@/features/routes/components/route-group-preview'
import { RouteGroupsList } from '@/features/routes/components/route-groups-list'
import { routeGroupErrorMessage } from '@/features/routes/lib/route-group-errors'
import { listCanonicalModels, sitesQueryKeys, type CanonicalModelItem } from '@/features/sites/api/sites'
import { useMobileLayout } from '@/hooks/use-media-query'
import { toast } from '@/lib/toast'

const EMPTY_CANONICAL_MODELS: CanonicalModelItem[] = []

export function RouteGroupsView() {
  const { t } = useTranslation('routes')
  const queryClient = useQueryClient()
  const isMobile = useMobileLayout()
  const [expandedId, setExpandedId] = useState<string | null>(null)
  const [editing, setEditing] = useState<{ group: RouteGroup | null } | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<RouteGroup | null>(null)
  const groupsQuery = useQuery({
    queryKey: routeGroupQueryKeys.list(),
    queryFn: listRouteGroups,
  })
  const canonicalModelsQuery = useQuery({
    queryKey: [...sitesQueryKeys.all, 'canonical-models'],
    queryFn: listCanonicalModels,
  })
  const canonicalModels = canonicalModelsQuery.data?.items ?? EMPTY_CANONICAL_MODELS
  const statusMutation = useMutation({
    mutationFn: ({ groupId, enabled }: { groupId: string; enabled: boolean }) => updateRouteGroupStatus(groupId, enabled),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: routeGroupQueryKeys.all }),
    onError: (error) => toast.error(t('groups.toast.statusFailed'), { description: routeGroupErrorMessage(error, t) }),
  })
  const deleteMutation = useMutation({
    mutationFn: deleteRouteGroup,
    onSuccess: async () => {
      setDeleteTarget(null)
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: routeGroupQueryKeys.all }),
        queryClient.invalidateQueries({ queryKey: downstreamAPIKeyQueryKeys.all }),
      ])
      toast.success(t('groups.toast.deleted'))
    },
    onError: (error) => toast.error(t('groups.toast.deleteFailed'), { description: routeGroupErrorMessage(error, t) }),
  })

  const groups = groupsQuery.data?.items ?? []
  const createButton = (
    <Button onClick={() => setEditing({ group: null })}>
      <Plus className="h-4 w-4" />
      {t('groups.actions.create')}
    </Button>
  )
  const listProps: RouteGroupListProps = {
    groups,
    expandedId,
    pendingStatus: statusMutation.isPending ? statusMutation.variables : undefined,
    onToggleExpanded: (groupId) => setExpandedId((current) => (current === groupId ? null : groupId)),
    onToggleEnabled: (group, enabled) => statusMutation.mutate({ groupId: group.id, enabled }),
    onEdit: (group) => setEditing({ group }),
    onDelete: setDeleteTarget,
    renderDetails: (group) => <RouteGroupPreview group={group} />,
  }

  return (
    <div className="space-y-6 max-lg:space-y-4">
      <PageHeader
        eyebrow={t('groups.page.eyebrow')}
        title={t('groups.page.title')}
        description={t('groups.page.description')}
        actions={groups.length ? createButton : undefined}
      />
      {groupsQuery.isLoading ? (
        <Skeleton className="h-40 w-full" />
      ) : groupsQuery.isError ? (
        <ErrorState title={t('groups.loadFailed')} description={groupsQuery.error.message} />
      ) : groups.length ? (
        isMobile ? <MobileRouteGroupsList {...listProps} /> : <RouteGroupsList {...listProps} />
      ) : (
        <EmptyState icon={Split} title={t('groups.empty.title')} description={t('groups.empty.description')} action={createButton} />
      )}

      {editing ? (
        <RouteGroupEditor group={editing.group} canonicalModels={canonicalModels} onClose={() => setEditing(null)} />
      ) : null}
      <ConfirmDialog
        open={Boolean(deleteTarget)}
        title={t('groups.delete.title')}
        description={deleteTarget ? t('groups.delete.description', { name: deleteTarget.name }) : ''}
        confirmLabel={t('groups.delete.confirm')}
        destructive
        pending={deleteMutation.isPending}
        onCancel={() => setDeleteTarget(null)}
        onConfirm={() => { if (deleteTarget) deleteMutation.mutate(deleteTarget.id) }}
      />
    </div>
  )
}
