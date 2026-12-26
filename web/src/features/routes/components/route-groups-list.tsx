import type { ReactNode } from 'react'
import type { ColumnDef } from '@tanstack/react-table'
import { useTranslation } from 'react-i18next'
import { DataTable } from '@/components/common/data-table'
import { Card } from '@/components/ui/card'
import { Switch } from '@/components/ui/switch'
import type { RouteGroup } from '@/features/routes/api/route-groups'
import { RouteGroupActionsMenu } from '@/features/routes/components/route-group-actions-menu'
import { RouteGroupModelMark } from '@/features/routes/components/route-group-model-mark'
import type { RouteGroupCatalog } from '@/features/routes/lib/route-group-catalog'
import { keysText, keysTitle, primarySites, siteCountText, type RouteGroupListRow } from '@/features/routes/lib/route-group-list'
import { modelName } from '@/features/routes/lib/route-group-sites'

export type RouteGroupListProps = {
  rows: RouteGroupListRow[]
  catalog: RouteGroupCatalog | undefined
  pendingStatus?: { groupId: string; enabled: boolean }
  emptyState: ReactNode
  onView: (row: RouteGroupListRow) => void
  onToggleEnabled: (group: RouteGroup, enabled: boolean) => void
  onEdit: (group: RouteGroup) => void
  onDelete: (group: RouteGroup) => void
}

const SIZING = { storageKey: 'xlyra:route-groups-columns', defaultWidths: [19, 27, 20, 11, 12, 6, 5], minimumWidths: [8, 12, 10, 6, 6, 5, 4] }

export function RouteGroupsList(props: RouteGroupListProps) {
  const { t } = useTranslation('routes')
  const { catalog } = props

  function primary({ models }: RouteGroupListRow) {
    const model = models[0]
    if (!model) return <span className="text-label-3">-</span>
    const sites = primarySites(model, catalog, t('groups.allSites'))
    return (
      <div className="flex min-w-0 items-center gap-2.5">
        <RouteGroupModelMark model={model} catalog={catalog} />
        <div className="min-w-0">
          <div className="truncate text-body text-label" title={modelName(model)}>{modelName(model)}</div>
          <div className="truncate text-footnote text-label-2" title={sites}>{sites}</div>
        </div>
      </div>
    )
  }

  function backups({ models }: RouteGroupListRow) {
    const rest = models.slice(1)
    if (!rest.length) return <span className="text-label-3">-</span>
    const providerOf = (key: string) => catalog?.models.get(key)?.provider ?? key
    const marks = rest.filter((model, index) => rest.findIndex((item) => providerOf(item.modelKey) === providerOf(model.modelKey)) === index).slice(0, 4)
    return (
      <span className="flex min-w-0 items-center gap-2" title={rest.map(modelName).join(', ')}>
        <span className="flex shrink-0 -space-x-1.5">
          {marks.map((model) => <span key={model.key} className="rounded-control bg-elevated-2 ring-2 ring-elevated-1"><RouteGroupModelMark model={model} catalog={catalog} /></span>)}
        </span>
        <span className="truncate text-body tabular-nums text-label-2">{t('groups.list.modelCount', { count: rest.length })}</span>
      </span>
    )
  }

  const columns: ColumnDef<RouteGroupListRow>[] = [
    { id: 'name', header: t('groups.fields.modelName'), cell: ({ row }) => <button type="button" className="block max-w-full truncate font-medium text-label" title={row.original.group.model_name}>{row.original.group.model_name}</button> },
    { id: 'primary', header: t('groups.list.primary'), cell: ({ row }) => primary(row.original) },
    { id: 'backups', header: t('groups.list.backups'), cell: ({ row }) => backups(row.original) },
    { id: 'sites', header: t('groups.models.sites'), cell: ({ row }) => <span className="text-body tabular-nums text-label-2">{siteCountText(row.original, catalog, t)}</span> },
    { id: 'keys', header: t('groups.fields.keys'), cell: ({ row }) => <span className="block truncate text-body text-label-2" title={keysTitle(row.original.group)}>{keysText(row.original.group, t)}</span> },
    {
      id: 'enabled',
      header: t('groups.list.status'),
      cell: ({ row }) => {
        const { group } = row.original
        return (
          <span onClick={(event) => event.stopPropagation()}>
            <Switch
              checked={props.pendingStatus?.groupId === group.id ? props.pendingStatus.enabled : group.enabled}
              disabled={Boolean(props.pendingStatus)}
              aria-label={t('groups.actions.enable', { name: group.model_name })}
              onCheckedChange={(enabled) => props.onToggleEnabled(group, enabled)}
            />
          </span>
        )
      },
      meta: { align: 'center' },
    },
    {
      id: 'actions',
      header: '',
      cell: ({ row }) => (
        <span onClick={(event) => event.stopPropagation()}>
          <RouteGroupActionsMenu
            deleteDisabled={props.pendingStatus?.groupId === row.original.group.id}
            onEdit={() => props.onEdit(row.original.group)}
            onDelete={() => props.onDelete(row.original.group)}
          />
        </span>
      ),
      meta: { className: 'table-sticky-end', cellClassName: 'px-2', headerClassName: 'px-2' },
    },
  ]

  return (
    <Card material="thick" className="overflow-hidden p-0">
      <DataTable columns={columns} data={props.rows} columnSizing={SIZING} getRowId={(row) => row.group.id} onRowClick={props.onView} emptyState={props.emptyState} hideHeaderWhenEmpty />
    </Card>
  )
}
