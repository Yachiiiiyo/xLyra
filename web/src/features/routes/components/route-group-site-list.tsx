import { ArrowDown, ArrowUp, GripVertical, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import type { RouteGroupCatalog } from '@/features/routes/lib/route-group-catalog'
import { filterRows, isAvailable, modelName, moveSite, normalize, rowLabel, type ModelDraft, type SiteRow } from '@/features/routes/lib/route-group-sites'
import { useReorder } from '@/features/routes/lib/use-reorder'

export function RouteGroupSiteList({
  model,
  catalog,
  onChange,
}: {
  model: ModelDraft
  catalog: RouteGroupCatalog | undefined
  onChange: (model: ModelDraft) => void
}) {
  const { t } = useTranslation('routes')
  const setSites = (sites: SiteRow[]) => onChange({ ...model, sites: normalize(sites) })
  const patch = (key: string, value: Partial<SiteRow>) => setSites(model.sites.map((row) => (row.key === key ? { ...row, ...value } : row)))
  const reorder = useReorder(
    `site-${model.key}`,
    (from, to) => setSites(moveSite(model.sites, from, to)),
    (name) => t('groups.models.drag', { name }),
  )
  const ranks = model.sites.reduce<number[]>((result, row) => {
    const previous = result[result.length - 1] ?? 0
    return [...result, row.same && previous ? previous : previous + 1]
  }, [])

  return (
    <ol className="max-h-80 space-y-1 overflow-y-auto overscroll-contain" aria-label={t('groups.models.sitesOf', { name: modelName(model) })}>
      {model.sites.map((row, index) => {
        const name = rowLabel(row, model.modelKey, catalog, t('groups.allSites'))
        return (
          <li key={row.key} className="flex flex-wrap items-center gap-2 rounded-control bg-fill-4 py-1 pl-1 pr-2 data-dragging:opacity-50 data-target:ring-2 data-target:ring-tint/55" {...reorder.row(index)}>
            <Button type="button" variant="ghost" size="icon-sm" className="cursor-grab touch-none text-label-3" {...reorder.handle(index, name)}><GripVertical /></Button>
            <span className="w-4 text-center text-callout text-label-2 tabular-nums">{ranks[index]}</span>
            <span className="flex min-w-24 flex-1 flex-wrap items-center gap-1.5">
              <span className="break-all text-body text-label">{name}</span>
              {row.weight !== 1 ? <Badge variant="neutral">{t('groups.site.weight', { value: row.weight })}</Badge> : null}
              {!isAvailable(row, model.modelKey, catalog) ? <Badge variant="warning">{t('groups.site.unavailable')}</Badge> : null}
              {!row.enabled ? (
                <>
                  <Badge variant="neutral">{t('groups.site.disabled')}</Badge>
                  <Button type="button" size="sm" variant="ghost" onClick={() => patch(row.key, { enabled: true })}>{t('groups.site.enable')}</Button>
                </>
              ) : null}
            </span>
            {index > 0 ? (
              <Select value={row.same ? 'same' : 'next'} onValueChange={(value) => patch(row.key, { same: value === 'same' })}>
                <SelectTrigger className="h-[var(--control-h-sm)] w-32 text-callout" aria-label={t('groups.site.switchFor', { name })}><SelectValue /></SelectTrigger>
                <SelectContent searchable={false}>
                  <SelectItem value="next">{t('groups.site.failover')}</SelectItem>
                  <SelectItem value="same">{t('groups.site.balance')}</SelectItem>
                </SelectContent>
              </Select>
            ) : <span className="w-32 px-3.5 text-callout text-label-2">{t('groups.site.first')}</span>}
            <span className="flex">
              <Button type="button" variant="ghost" size="icon-sm" disabled={index === 0} aria-label={t('groups.models.up', { name })} onClick={() => setSites(moveSite(model.sites, index, index - 1))}><ArrowUp /></Button>
              <Button type="button" variant="ghost" size="icon-sm" disabled={index === model.sites.length - 1} aria-label={t('groups.models.down', { name })} onClick={() => setSites(moveSite(model.sites, index, index + 1))}><ArrowDown /></Button>
              <Button type="button" variant="ghost" size="icon-sm" className="text-label-2 hover:text-danger" aria-label={t('groups.models.remove', { name })} onClick={() => setSites(filterRows(model.sites, (item) => item.key !== row.key))}><X /></Button>
            </span>
          </li>
        )
      })}
    </ol>
  )
}
