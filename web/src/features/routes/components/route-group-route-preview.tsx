import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import type { RouteGroupCatalog } from '@/features/routes/lib/route-group-catalog'
import type { RuleDraft } from '@/features/routes/lib/route-group-form'
import { planRoute, type PlanStep } from '@/features/routes/lib/route-group-plan'
import { ruleKind, ruleSummary } from '@/features/routes/lib/route-group-rules'
import { modelName, type ModelDraft } from '@/features/routes/lib/route-group-sites'
import { cn } from '@/lib/utils'

export function RouteGroupRoutePreview({
  models,
  rules,
  catalog,
  maxAttempts,
}: {
  models: ModelDraft[]
  rules: RuleDraft[]
  catalog: RouteGroupCatalog | undefined
  maxAttempts: number
}) {
  const { t } = useTranslation('routes')
  const [down, setDown] = useState<string[]>([])
  const [selected, setSelected] = useState('none')
  const active = rules.filter((rule) => rule.enabled)
  const rule = active.find((item) => item.key === selected)
  const steps = catalog ? planRoute(models, rule, catalog, maxAttempts) : []
  const hit = steps.find((step) => step.reach && !down.includes(step.siteId))
  const answers = steps.filter((step) => hit && step.reach && step.modelKey === hit.modelKey && step.rank === hit.rank && !down.includes(step.siteId))
  const runs = steps.filter((step) => step.reach).reduce<PlanStep[][]>((result, step) => {
    const run = result[result.length - 1]
    if (run && run[0].modelKey === step.modelKey) run.push(step)
    else result.push([step])
    return result
  }, [])
  const nameOf = (key: string) => {
    const model = models.find((item) => item.key === key)
    return model ? modelName(model) : key
  }

  return (
    <aside className="space-y-3 rounded-inner bg-fill-4 p-3 lg:sticky lg:top-0">
      <div className="flex min-h-7 items-center justify-between gap-2">
        <h3 className="text-body font-semibold text-label">{t('groups.preview.title')}</h3>
        {steps.some((step) => down.includes(step.siteId)) ? <Button type="button" size="sm" variant="ghost" onClick={() => setDown([])}>{t('groups.preview.reset')}</Button> : null}
      </div>
      {active.length ? (
        <Select value={rule?.key ?? 'none'} onValueChange={setSelected}>
          <SelectTrigger aria-label={t('groups.preview.request')}><SelectValue /></SelectTrigger>
          <SelectContent searchable={false}>
            <SelectItem value="none">{t('groups.preview.default')}</SelectItem>
            {active.map((item) => {
              const kind = ruleKind(item.conditions)
              return <SelectItem key={item.key} value={item.key}>{kind ? t(`groups.rules.kinds.${kind}`) : ruleSummary(item.conditions, t)}</SelectItem>
            })}
          </SelectContent>
        </Select>
      ) : null}
      {!catalog ? <Skeleton className="h-24 w-full" /> : null}
      {runs.map((run) => (
        <div key={run[0].key} className="space-y-1">
          <div className="break-all text-footnote font-medium text-label-2">{nameOf(run[0].modelKey)}</div>
          {run.map((step) => {
            const broken = down.includes(step.siteId)
            return (
              <button
                key={step.key}
                type="button"
                aria-pressed={broken}
                title={t(broken ? 'groups.preview.restore' : 'groups.preview.simulate')}
                onClick={() => setDown(broken ? down.filter((id) => id !== step.siteId) : [...down, step.siteId])}
                className={cn('flex min-h-9 w-full items-center gap-2 rounded-control px-2 py-1 text-left text-callout text-label outline-none hover:bg-fill-3 focus-visible:ring-2 focus-visible:ring-tint/55', answers.includes(step) && 'bg-success/16')}
              >
                <span className="w-4 shrink-0 text-center text-footnote text-label-2 tabular-nums">{step.order}</span>
                <span className={cn('min-w-0 flex-1 break-all', broken && 'text-label-3 line-through')}>{step.label}</span>
                {answers.includes(step) ? <Badge variant="success">{t('groups.preview.hit')}</Badge> : broken ? <Badge variant="danger">{t('groups.preview.failed')}</Badge> : null}
              </button>
            )
          })}
        </div>
      ))}
      {steps.some((step) => !step.reach) ? <p className="text-footnote text-label-3">{t('groups.preview.budget', { count: maxAttempts })}</p> : null}
      {catalog && !steps.length ? <p className="py-6 text-center text-callout text-label-3">{t('groups.preview.empty')}</p> : null}
      {steps.length && !hit ? <p className="text-callout text-danger">{t('groups.preview.none')}</p> : null}
    </aside>
  )
}
