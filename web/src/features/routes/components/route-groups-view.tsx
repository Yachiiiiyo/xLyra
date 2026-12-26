import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus, Search, Split } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { ConfirmDialog } from '@/components/common/confirm-dialog'
import { EmptyState } from '@/components/common/empty-state'
import { ErrorState } from '@/components/common/error-state'
import { PageHeader } from '@/components/common/page-header'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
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
import { RouteGroupDetails } from '@/features/routes/components/route-group-details'
import { RouteGroupEditor } from '@/features/routes/components/route-group-editor'
import { RouteGroupsList, type RouteGroupListProps } from '@/features/routes/components/route-groups-list'
import { routeGroupErrorMessage } from '@/features/routes/lib/route-group-errors'
import { filterRows, listRows } from '@/features/routes/lib/route-group-list'
import { useRouteGroupCatalog } from '@/features/routes/lib/use-route-group-catalog'
import { useMobileLayout } from '@/hooks/use-media-query'
import { toast } from '@/lib/toast'

export function RouteGroupsView() {
  const { t } = useTranslation('routes')
  const queryClient = useQueryClient()
  const isMobile = useMobileLayout()
  const [search, setSearch] = useState('')
  const [viewingId, setViewingId] = useState<string | null>(null)
  const [editing, setEditing] = useState<{ group: RouteGroup | null } | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<RouteGroup | null>(null)
  const groupsQuery = useQuery({ queryKey: routeGroupQueryKeys.list(), queryFn: listRouteGroups })
  const { catalog, error: catalogError } = useRouteGroupCatalog()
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

  const rows = listRows(groupsQuery.data?.items ?? [])
  const viewing = rows.find((row) => row.group.id === viewingId)
  const createButton = (
    <Button onClick={() => setEditing({ group: null })}>
      <Plus className="h-4 w-4" />
      {t('groups.actions.create')}
    </Button>
  )
  const listProps: RouteGroupListProps = {
    rows: filterRows(rows, search),
    catalog,
    pendingStatus: statusMutation.isPending ? statusMutation.variables : undefined,
    emptyState: <EmptyState icon={Split} title={t(rows.length ? 'groups.list.noMatch' : 'groups.list.empty')} description="" />,
    onView: (row) => setViewingId(row.group.id),
    onToggleEnabled: (group, enabled) => statusMutation.mutate({ groupId: group.id, enabled }),
    onEdit: (group) => setEditing({ group }),
    onDelete: setDeleteTarget,
  }

  return (
    <div className="space-y-5 max-lg:space-y-4">
      <PageHeader eyebrow={t('groups.page.eyebrow')} title={t('groups.page.title')} description={t('groups.page.description')} />
      <div className="flex items-center justify-between gap-3">
        <div className="relative w-52 min-w-0 max-lg:flex-1">
          <Input value={search} onChange={(event) => setSearch(event.target.value)} placeholder={t('groups.list.search')} aria-label={t('groups.list.search')} className="pl-10" />
          <Search className="pointer-events-none absolute left-3 top-1/2 z-10 size-4 -translate-y-1/2 text-label-3" />
        </div>
        {createButton}
      </div>
      {groupsQuery.isLoading ? (
        <Skeleton className="h-40 w-full" />
      ) : groupsQuery.isError ? (
        <ErrorState title={t('groups.loadFailed')} description={groupsQuery.error.message} />
      ) : isMobile ? (
        <MobileRouteGroupsList {...listProps} />
      ) : (
        <RouteGroupsList {...listProps} />
      )}

      {viewing ? (
        <RouteGroupDetails
          row={viewing}
          catalog={catalog}
          onClose={() => setViewingId(null)}
          onEdit={() => { setEditing({ group: viewing.group }); setViewingId(null) }}
        />
      ) : null}
      {editing ? (
        <RouteGroupEditor group={editing.group} catalog={catalog} catalogError={catalogError} onClose={() => setEditing(null)} />
      ) : null}
      <ConfirmDialog
        open={Boolean(deleteTarget)}
        title={t('groups.delete.title')}
        description={deleteTarget ? t('groups.delete.description', { name: deleteTarget.model_name }) : ''}
        confirmLabel={t('groups.delete.confirm')}
        destructive
        pending={deleteMutation.isPending}
        onCancel={() => setDeleteTarget(null)}
        onConfirm={() => { if (deleteTarget) deleteMutation.mutate(deleteTarget.id) }}
      />
    </div>
  )
}
