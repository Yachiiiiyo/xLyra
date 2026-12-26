import { Fragment, useState } from 'react'
import { ChevronRight, PencilLine, Search } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Sheet, SheetBody, SheetContent, SheetFooter, SheetHeader, SheetTitle } from '@/components/ui/sheet'
import { RouteGroupModelMark } from '@/features/routes/components/route-group-model-mark'
import type { RouteGroupCatalog } from '@/features/routes/lib/route-group-catalog'
import type { RouteGroupListRow } from '@/features/routes/lib/route-group-list'
import { isAvailable, levels, modelName, rowLabel } from '@/features/routes/lib/route-group-sites'
import { cn } from '@/lib/utils'

export function RouteGroupDetails({
  row,
  catalog,
  onClose,
  onEdit,
}: {
  row: RouteGroupListRow
  catalog: RouteGroupCatalog | undefined
  onClose: () => void
  onEdit: () => void
}) {
  const { t } = useTranslation('routes')
  const [search, setSearch] = useState('')
  const keyword = search.trim().toLowerCase()
  const models = row.models
    .map((model, index) => ({
      model,
      index,
      levels: levels(model.sites).map((level) => level.map((site) => ({
        key: site.key,
        label: rowLabel(site, model.modelKey, catalog, t('groups.allSites')),
        note: [
          site.enabled ? '' : t('groups.site.disabled'),
          isAvailable(site, model.modelKey, catalog) ? '' : t('groups.site.unavailable'),
        ].filter(Boolean).join(', '),
      }))),
    }))
    .filter((item) => [modelName(item.model), ...item.levels.flat().map((site) => site.label)].join(' ').toLowerCase().includes(keyword))

  return (
    <Sheet open onOpenChange={(open) => { if (!open) onClose() }}>
      <SheetContent aria-describedby={undefined} onOpenAutoFocus={(event) => event.preventDefault()}>
        <SheetHeader><SheetTitle className="break-all">{row.group.model_name}</SheetTitle></SheetHeader>
        <SheetBody className="flex flex-col gap-3 overflow-hidden">
          <div className="relative shrink-0">
            <Search className="pointer-events-none absolute left-3 top-1/2 z-10 size-4 -translate-y-1/2 text-label-3" />
            <Input value={search} onChange={(event) => setSearch(event.target.value)} placeholder={t('groups.details.search')} className="pl-9" />
          </div>
          <ol className="min-h-0 flex-1 overflow-y-auto">
            {models.map(({ model, index, levels: items }) => (
              <li key={model.key} className="flex gap-2.5 border-t border-separator px-1 py-3 first:border-t-0">
                <span className="w-5 shrink-0 text-center text-callout leading-6 text-label-3 tabular-nums">{index + 1}</span>
                <RouteGroupModelMark model={model} catalog={catalog} />
                <div className="min-w-0 flex-1 space-y-2">
                  <div className="break-all text-body font-medium leading-6 text-label">{modelName(model)}</div>
                  <div className="flex flex-wrap items-center gap-1">
                    {items.map((level, at) => (
                      <Fragment key={level[0].key}>
                        {at ? <ChevronRight className="size-3 shrink-0 text-label-3" /> : null}
                        <span className="rounded-full bg-fill-3 px-2 py-0.5 text-caption-1 text-label-2">
                          {level.map((site, position) => (
                            <Fragment key={site.key}>
                              {position ? ' / ' : null}
                              <span className={cn(site.note && 'text-label-3')}>{site.note ? `${site.label} (${site.note})` : site.label}</span>
                            </Fragment>
                          ))}
                        </span>
                      </Fragment>
                    ))}
                  </div>
                </div>
              </li>
            ))}
            {!models.length ? <li className="py-10 text-center text-body text-label-2">{t('groups.details.empty')}</li> : null}
          </ol>
        </SheetBody>
        <SheetFooter
          confirm={<Button onClick={onEdit}><PencilLine />{t('groups.actions.edit')}</Button>}
          cancel={<Button variant="secondary" onClick={onClose}>{t('groups.actions.close')}</Button>}
        />
      </SheetContent>
    </Sheet>
  )
}
