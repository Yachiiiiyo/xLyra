import { ArrowDown, ArrowUp, ChevronDown, ChevronRight, GripVertical, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { MultiSelect } from '@/components/ui/multi-select'
import { RouteGroupModelMark } from '@/features/routes/components/route-group-model-mark'
import { RouteGroupSiteList } from '@/features/routes/components/route-group-site-list'
import { modelOptions, optionLabel, type RouteGroupCatalog } from '@/features/routes/lib/route-group-catalog'
import { chosenSiteModels, levels, modelName, pickSites, rowLabel, siteIds, type ModelDraft } from '@/features/routes/lib/route-group-sites'
import type { useReorder } from '@/features/routes/lib/use-reorder'
import { cn } from '@/lib/utils'

export function RouteGroupModelCard({
  model,
  catalog,
  index,
  total,
  open,
  invalid,
  drag,
  onToggle,
  onChange,
  onMove,
  onRemove,
  onApply,
}: {
  model: ModelDraft
  catalog: RouteGroupCatalog | undefined
  index: number
  total: number
  open: boolean
  invalid: boolean
  drag: ReturnType<typeof useReorder>
  onToggle: () => void
  onChange: (model: ModelDraft) => void
  onMove: (to: number) => void
  onRemove: () => void
  onApply: () => void
}) {
  const { t } = useTranslation('routes')
  const name = modelName(model)
  const options = modelOptions(catalog, model.modelKey)
  const chosen = chosenSiteModels(model.sites)
  const missing = options.filter((option) => !chosen.includes(option.siteModelId))
  const shortcuts = (catalog?.siteGroups ?? []).flatMap((group) => {
    const offered = options.filter((option) => group.siteIds.includes(option.siteId))
    return new Set(offered.map((option) => option.siteId)).size > 1 && offered.some((option) => !chosen.includes(option.siteModelId))
      ? [{ id: group.id, name: group.name, siteModelIds: offered.map((option) => option.siteModelId) }]
      : []
  })
  const summary = levels(model.sites)
    .map((level) => level.map((row) => rowLabel(row, model.modelKey, catalog, t('groups.allSites'))).join(' / '))
    .join(' → ')
  const count = siteIds(model.sites, model.modelKey, catalog).size
  const pick = (siteModelIds: string[]) => onChange({ ...model, sites: pickSites(model.sites, siteModelIds, options) })

  return (
    <li className={cn('rounded-inner border border-separator data-dragging:opacity-50 data-target:ring-2 data-target:ring-tint/55', invalid && 'border-danger/60')} {...drag.row(index)}>
      <div className="flex items-center gap-1 p-2">
        <Button type="button" variant="ghost" size="icon" className="cursor-grab touch-none" {...drag.handle(index, name)}><GripVertical /></Button>
        <button type="button" className="flex min-h-10 min-w-0 flex-1 items-center gap-3 rounded-control text-left outline-none focus-visible:ring-2 focus-visible:ring-tint/55" aria-expanded={open} onClick={onToggle}>
          <span className="w-4 shrink-0 text-center text-callout text-label-2 tabular-nums">{index + 1}</span>
          <RouteGroupModelMark model={model} catalog={catalog} />
          <span className="min-w-0 flex-1">
            <span className="block break-all text-body font-medium text-label">{name}</span>
            {!open && model.sites.length ? <span className="block truncate text-footnote text-label-2" title={summary}>{summary}</span> : null}
          </span>
          {!model.sites.length ? (
            <Badge variant="warning">{t('groups.models.noSite')}</Badge>
          ) : count ? (
            <Badge className="max-lg:hidden" variant="neutral">{t('groups.models.siteCount', { count })}</Badge>
          ) : null}
          {open ? <ChevronDown className="size-4 shrink-0 text-label-3" /> : <ChevronRight className="size-4 shrink-0 text-label-3" />}
        </button>
        <span className="flex max-lg:hidden">
          <Button type="button" variant="ghost" size="icon" disabled={index === 0} aria-label={t('groups.models.up', { name })} onClick={() => onMove(index - 1)}><ArrowUp /></Button>
          <Button type="button" variant="ghost" size="icon" disabled={index === total - 1} aria-label={t('groups.models.down', { name })} onClick={() => onMove(index + 1)}><ArrowDown /></Button>
        </span>
        <Button type="button" variant="ghost" size="icon" className="text-label-2 hover:text-danger" aria-label={t('groups.models.remove', { name })} onClick={onRemove}><Trash2 /></Button>
      </div>
      {open ? (
        <div className="space-y-3 border-t border-separator p-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-subhead text-label">{t('groups.models.sites')}</span>
            <MultiSelect
              className="w-auto"
              triggerVariant="filter"
              triggerLabel={t('groups.models.selectSites')}
              value={chosen}
              options={options.map((option) => ({
                value: option.siteModelId,
                label: optionLabel(option, options),
                badge: <span className="text-footnote text-label-3 tabular-nums">{t('groups.site.weight', { value: option.priority })}</span>,
              }))}
              searchPlaceholder={t('groups.models.searchSites')}
              onChange={pick}
            />
          </div>
          {shortcuts.length || missing.length ? (
            <div className="flex flex-wrap items-center gap-1.5">
              {shortcuts.length ? <span className="text-footnote text-label-2">{t('groups.models.siteGroups')}</span> : null}
              {shortcuts.map((group) => (
                <Button key={group.id} type="button" size="sm" variant="secondary" onClick={() => pick([...new Set([...chosen, ...group.siteModelIds])])}>{group.name}</Button>
              ))}
              {missing.length ? (
                <Button type="button" size="sm" variant="secondary" onClick={() => pick([...chosen, ...missing.map((option) => option.siteModelId)])}>{t('groups.allSites')}</Button>
              ) : null}
            </div>
          ) : null}
          {model.sites.length ? <RouteGroupSiteList model={model} catalog={catalog} onChange={onChange} /> : null}
          {model.sites.length && total > 1 ? <Button type="button" size="sm" variant="ghost" onClick={onApply}>{t('groups.models.apply')}</Button> : null}
        </div>
      ) : null}
    </li>
  )
}
