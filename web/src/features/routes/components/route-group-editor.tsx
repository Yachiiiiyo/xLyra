import { useState, type ReactNode } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronDown, LoaderCircle } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { ConfirmDialog } from '@/components/common/confirm-dialog'
import { ErrorState } from '@/components/common/error-state'
import { Button } from '@/components/ui/button'
import { Dialog, DialogBody, DialogContent, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { MultiSelect } from '@/components/ui/multi-select'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { downstreamAPIKeyQueryKeys, listDownstreamAPIKeys } from '@/features/api-keys/api/api-keys'
import {
  createRouteGroup,
  routeGroupQueryKeys,
  updateRouteGroup,
  type RouteGroup,
  type RouteGroupAffinity,
  type RouteGroupInput,
  type RouteGroupStrategy,
} from '@/features/routes/api/route-groups'
import { RouteGroupModelCard } from '@/features/routes/components/route-group-model-card'
import { RouteGroupRoutePreview } from '@/features/routes/components/route-group-route-preview'
import { RouteGroupRulesField } from '@/features/routes/components/route-group-rules-field'
import { selectableModels, takesOverModel, type RouteGroupCatalog } from '@/features/routes/lib/route-group-catalog'
import { routeGroupErrorMessage } from '@/features/routes/lib/route-group-errors'
import {
  affectedRestrictedKeys,
  buildRouteGroupInput,
  draftFromGroup,
  hasDraftErrors,
  isPreserved,
  parseMaxAttempts,
  validateDraft,
  withAPIKeys,
  withModels,
  type RouteGroupDraft,
} from '@/features/routes/lib/route-group-form'
import { ATTEMPT_BUDGET } from '@/features/routes/lib/route-group-plan'
import { followSites, modelName, move, type ModelDraft } from '@/features/routes/lib/route-group-sites'
import { useReorder } from '@/features/routes/lib/use-reorder'
import { getProviderCatalogEntry } from '@/lib/brands'
import { toast } from '@/lib/toast'
import { cn } from '@/lib/utils'

const STRATEGIES: RouteGroupStrategy[] = ['smart', 'weighted', 'cheapest', 'fastest']
const AFFINITY_OPTIONS: RouteGroupAffinity[] = ['auto', 'session', 'off']

export function RouteGroupEditor({
  group,
  catalog,
  catalogError,
  onClose,
}: {
  group: RouteGroup | null
  catalog: RouteGroupCatalog | undefined
  catalogError: Error | null
  onClose: () => void
}) {
  const { t } = useTranslation('routes')
  const queryClient = useQueryClient()
  const [original] = useState(group)
  const [draft, setDraft] = useState<RouteGroupDraft>(() => draftFromGroup(group))
  const [open, setOpen] = useState<string[]>(() => (draft.models.length === 1 ? [draft.models[0].key] : []))
  const [advanced, setAdvanced] = useState(false)
  const [submitted, setSubmitted] = useState(false)
  const [confirming, setConfirming] = useState(false)
  const apiKeysQuery = useQuery({ queryKey: downstreamAPIKeyQueryKeys.list(), queryFn: listDownstreamAPIKeys })
  const saveMutation = useMutation({
    mutationFn: (input: RouteGroupInput) => (original ? updateRouteGroup(original.id, input) : createRouteGroup(input)),
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: routeGroupQueryKeys.all }),
        queryClient.invalidateQueries({ queryKey: downstreamAPIKeyQueryKeys.all }),
      ])
      toast.success(t(original ? 'groups.toast.updated' : 'groups.toast.created'))
      onClose()
    },
    onError: (error) => {
      setConfirming(false)
      toast.error(t('groups.toast.saveFailed'), { description: routeGroupErrorMessage(error, t) })
    },
  })
  const pending = saveMutation.isPending
  const errors = validateDraft(draft)
  const visible = submitted ? errors : {}
  const affected = affectedRestrictedKeys(original, draft)
  const preserved = isPreserved(draft)

  const apiKeys = apiKeysQuery.data?.items ?? []
  const listedKeyIds = new Set(apiKeys.map((apiKey) => apiKey.id))
  const keyOptions = [...apiKeys, ...(original?.api_keys ?? []).filter((apiKey) => !listedKeyIds.has(apiKey.id))]
    .map((apiKey) => ({ value: apiKey.id, label: apiKey.name }))

  const selectable = selectableModels(catalog)
  const modelChoices = [
    ...selectable.map((model) => ({
      value: model.key,
      label: model.key,
      icon: getProviderCatalogEntry(model.provider)?.iconPath,
      badge: <span className="text-footnote text-label-3 tabular-nums">{t('groups.models.siteCount', { count: new Set(model.options.map((option) => option.siteId)).size })}</span>,
    })),
    ...draft.models
      .filter((model) => !selectable.some((item) => item.key === model.key))
      .map((model) => ({ value: model.key, label: modelName(model) })),
  ]

  function patch(value: Partial<RouteGroupDraft>) {
    setDraft((current) => ({ ...current, ...value }))
  }

  function setModels(models: ModelDraft[]) {
    setDraft((current) => withModels(current, models))
  }

  const reorder = useReorder('model', (from, to) => setModels(move(draft.models, from, to)), (name) => t('groups.models.drag', { name }))

  function chooseModels(keys: string[]) {
    const kept = draft.models.filter((model) => keys.includes(model.key))
    const source = draft.models.find((model) => model.sites.length)
    const added = keys.filter((key) => !draft.models.some((model) => model.key === key)).map((key) => {
      const model: ModelDraft = { key, modelKey: key, sites: [] }
      return { ...model, sites: followSites(model, source, catalog) }
    })
    const models = [...kept, ...added]
    setModels(models)
    if (added.length) setOpen([(models.find((model) => !model.sites.length) ?? added[0]).key])
  }

  function save() {
    saveMutation.mutate(buildRouteGroupInput(draft, original))
  }

  function submit() {
    setSubmitted(true)
    if (errors.sites) setOpen([errors.sites[0]])
    if (errors.timeout || errors.attempts || errors.tokens) setAdvanced(true)
    if (hasDraftErrors(errors)) return
    if (affected.length) setConfirming(true)
    else save()
  }

  const showRules = draft.models.length > 1 || draft.rules.length > 0

  return (
    <Dialog open onOpenChange={(next) => { if (!next && !pending) onClose() }}>
      <DialogContent size="form" swipeDismiss={false} aria-describedby={undefined} onOpenAutoFocus={(event) => event.preventDefault()}>
        <DialogHeader><DialogTitle>{t(original ? 'groups.editTitle' : 'groups.createTitle')}</DialogTitle></DialogHeader>
        <DialogBody>
          <div className={cn('grid items-start gap-5', !preserved && 'lg:grid-cols-[minmax(0,1fr)_15.5rem]')}>
            <div className="min-w-0">
              <FormSection title={t('groups.sections.basics')}>
                <FormField
                  label={t('groups.fields.modelName')}
                  required
                  error={visible.modelName ? t(`groups.validation.${visible.modelName}`) : undefined}
                  description={takesOverModel(catalog, draft.modelName) ? t('groups.fields.takesOver') : undefined}
                >
                  <Input value={draft.modelName} placeholder={t('groups.fields.modelNamePlaceholder')} spellCheck={false} aria-label={t('groups.fields.modelName')} onChange={(event) => patch({ modelName: event.target.value })} />
                </FormField>
                <FormField label={t('groups.fields.keys')} description={draft.access === 'all' && !draft.apiKeyIds.length ? t('groups.fields.keysHint') : undefined}>
                  <MultiSelect
                    value={draft.apiKeyIds}
                    options={keyOptions}
                    placeholder={t('groups.fields.keysPlaceholder')}
                    searchPlaceholder={t('groups.fields.keysSearch')}
                    emptyText={t('groups.fields.noKeys')}
                    onChange={(apiKeyIds) => setDraft((current) => withAPIKeys(current, apiKeyIds))}
                  />
                </FormField>
                {draft.apiKeyIds.length || draft.access === 'selected' ? (
                  <Switch label={t('groups.fields.onlyKeys')} checked={draft.access === 'selected'} onCheckedChange={(checked) => patch({ access: checked ? 'selected' : 'all' })} />
                ) : null}
              </FormSection>

              <FormSection
                title={t('groups.sections.models')}
                divided
                action={catalog ? (
                  <MultiSelect
                    className="w-auto"
                    triggerVariant="filter"
                    triggerLabel={t('groups.models.select')}
                    value={draft.models.map((model) => model.key)}
                    options={modelChoices}
                    searchPlaceholder={t('groups.models.search')}
                    onChange={chooseModels}
                  />
                ) : null}
              >
                {preserved ? <p className="text-footnote text-label-2">{t('groups.sections.legacy')}</p> : null}
                {catalogError ? <ErrorState title={t('groups.catalogFailed')} description={catalogError.message} /> : null}
                {draft.models.length ? (
                  <ol className="space-y-2" aria-label={t('groups.models.list')}>
                    {draft.models.map((model, index) => (
                      <RouteGroupModelCard
                        key={model.key}
                        model={model}
                        catalog={catalog}
                        index={index}
                        total={draft.models.length}
                        open={open.includes(model.key)}
                        invalid={Boolean(visible.sites?.includes(model.key))}
                        drag={reorder}
                        onToggle={() => setOpen(open.includes(model.key) ? [] : [model.key])}
                        onChange={(next) => setModels(draft.models.map((item) => (item.key === model.key ? next : item)))}
                        onMove={(to) => setModels(move(draft.models, index, to))}
                        onRemove={() => setModels(draft.models.filter((item) => item.key !== model.key))}
                        onApply={() => setModels(draft.models.map((item) => (item.key === model.key ? item : { ...item, sites: followSites(item, model, catalog) })))}
                      />
                    ))}
                  </ol>
                ) : (
                  <div className="rounded-inner border border-separator px-4 py-8 text-center text-callout text-label-3">{t('groups.models.empty')}</div>
                )}
                {visible.models ? <p role="alert" className="text-footnote text-danger">{t(`groups.validation.${visible.models}`)}</p> : null}
                {visible.sites ? <p role="alert" className="text-footnote text-danger">{t('groups.validation.sitesRequired')}</p> : null}
                {visible.members ? <p role="alert" className="text-footnote text-danger">{t(`groups.validation.${visible.members}`)}</p> : null}
              </FormSection>

              <FormSection
                divided
                title={(
                  <button type="button" className="flex w-full items-center gap-1.5 text-left text-body font-semibold text-label" aria-expanded={advanced} onClick={() => setAdvanced(!advanced)}>
                    <ChevronDown className={cn('size-4 transition-transform', !advanced && '-rotate-90')} />{t('groups.sections.advanced')}
                  </button>
                )}
              >
                {advanced ? (
                  <div className="space-y-4">
                    <div className="grid items-start gap-4 lg:grid-cols-2">
                      <FormField label={t('groups.fields.strategy')}>
                        <Select value={draft.strategy} onValueChange={(value) => patch({ strategy: value as RouteGroupStrategy })}>
                          <SelectTrigger aria-label={t('groups.fields.strategy')}><SelectValue /></SelectTrigger>
                          <SelectContent searchable={false}>
                            {STRATEGIES.map((strategy) => <SelectItem key={strategy} value={strategy}>{t(`groups.strategies.${strategy}`)}</SelectItem>)}
                          </SelectContent>
                        </Select>
                      </FormField>
                      <FormField label={t('groups.fields.affinity')}>
                        <Select value={draft.affinity} onValueChange={(value) => patch({ affinity: value as RouteGroupAffinity })}>
                          <SelectTrigger aria-label={t('groups.fields.affinity')}><SelectValue /></SelectTrigger>
                          <SelectContent searchable={false}>
                            {AFFINITY_OPTIONS.map((affinity) => <SelectItem key={affinity} value={affinity}>{t(`groups.affinity.${affinity}`)}</SelectItem>)}
                          </SelectContent>
                        </Select>
                      </FormField>
                      <FormField label={t('groups.fields.timeout')} error={errors.timeout ? t(`groups.validation.${errors.timeout}`) : undefined}>
                        <Input inputMode="decimal" value={draft.timeoutSeconds} placeholder={t('groups.fields.timeoutPlaceholder')} aria-label={t('groups.fields.timeout')} onChange={(event) => patch({ timeoutSeconds: event.target.value })} />
                      </FormField>
                      <FormField label={t('groups.fields.maxAttempts')} error={errors.attempts ? t(`groups.validation.${errors.attempts}`) : undefined}>
                        <Input inputMode="numeric" value={draft.maxAttempts} aria-label={t('groups.fields.maxAttempts')} onChange={(event) => patch({ maxAttempts: event.target.value })} />
                      </FormField>
                    </div>
                    {showRules ? (
                      <RouteGroupRulesField rules={draft.rules} models={draft.models} catalog={catalog} invalid={visible.tokens ?? []} onChange={(rules) => patch({ rules })} />
                    ) : null}
                  </div>
                ) : null}
              </FormSection>
            </div>
            {preserved ? null : <RouteGroupRoutePreview models={draft.models} rules={draft.rules} catalog={catalog} maxAttempts={parseMaxAttempts(draft.maxAttempts) ?? ATTEMPT_BUDGET} />}
          </div>
        </DialogBody>
        <DialogFooter
          confirm={(
            <Button onClick={submit} disabled={pending}>
              {pending ? <LoaderCircle className="h-4 w-4 animate-spin" /> : null}
              {t('groups.actions.save')}
            </Button>
          )}
          cancel={<Button variant="secondary" onClick={onClose} disabled={pending}>{t('groups.actions.cancel')}</Button>}
        />
        <ConfirmDialog
          open={confirming}
          title={t('groups.affected.title')}
          description={t('groups.affected.description', { names: affected.map((apiKey) => apiKey.name).join(', ') })}
          confirmLabel={t('groups.actions.save')}
          pending={pending}
          onCancel={() => setConfirming(false)}
          onConfirm={save}
        />
      </DialogContent>
    </Dialog>
  )
}

function FormSection({ title, action, divided, children }: { title: ReactNode; action?: ReactNode; divided?: boolean; children?: ReactNode }) {
  return (
    <section className={cn('space-y-4 py-5', divided ? 'border-t border-separator' : 'pt-0')}>
      <div className="flex items-center justify-between gap-3">
        {typeof title === 'string' ? <h3 className="text-body font-semibold text-label">{title}</h3> : title}
        {action}
      </div>
      {children}
    </section>
  )
}
