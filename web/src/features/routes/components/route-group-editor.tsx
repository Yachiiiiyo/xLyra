import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { LoaderCircle } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { ConfirmDialog } from '@/components/common/confirm-dialog'
import { Button } from '@/components/ui/button'
import { Dialog, DialogBody, DialogContent, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { MultiSelect } from '@/components/ui/multi-select'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { TextArea } from '@/components/ui/textarea'
import { downstreamAPIKeyQueryKeys, listDownstreamAPIKeys } from '@/features/api-keys/api/api-keys'
import { isRestrictedAPIKey } from '@/features/api-keys/lib/api-key-route-groups'
import {
  createRouteGroup,
  routeGroupQueryKeys,
  updateRouteGroup,
  type RouteGroup,
  type RouteGroupAccess,
  type RouteGroupAffinity,
  type RouteGroupInput,
  type RouteGroupStrategy,
} from '@/features/routes/api/route-groups'
import { RouteGroupMembersEditor } from '@/features/routes/components/route-group-members-editor'
import { RouteGroupRulesEditor } from '@/features/routes/components/route-group-rules-editor'
import {
  affectedRestrictedKeys,
  buildRouteGroupInput,
  draftFromGroup,
  hasDraftErrors,
  removeMember,
  validateDraft,
  type RouteGroupDraft,
} from '@/features/routes/lib/route-group-form'
import { routeGroupErrorMessage } from '@/features/routes/lib/route-group-errors'
import type { CanonicalModelItem } from '@/features/sites/api/sites'
import { toast } from '@/lib/toast'

const STRATEGIES: RouteGroupStrategy[] = ['weighted', 'ordered', 'cheapest', 'fastest', 'smart']
const AFFINITY_OPTIONS: RouteGroupAffinity[] = ['auto', 'session', 'off']
const ACCESS_OPTIONS: RouteGroupAccess[] = ['all', 'selected']

export function RouteGroupEditor({
  group,
  canonicalModels,
  onClose,
}: {
  group: RouteGroup | null
  canonicalModels: CanonicalModelItem[]
  onClose: () => void
}) {
  const { t } = useTranslation('routes')
  const queryClient = useQueryClient()
  const [original] = useState(group)
  const [draft, setDraft] = useState<RouteGroupDraft>(() => draftFromGroup(group))
  const [submitted, setSubmitted] = useState(false)
  const [confirming, setConfirming] = useState(false)
  const [removing, setRemoving] = useState<string | null>(null)
  const apiKeysQuery = useQuery({
    queryKey: downstreamAPIKeyQueryKeys.list(),
    queryFn: listDownstreamAPIKeys,
  })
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
  const visibleErrors = submitted ? errors : { byMember: errors.byMember, byRule: {} }
  const affected = affectedRestrictedKeys(original, draft)
  const modelName = draft.modelName.trim().toLowerCase()
  const takesOver = Boolean(modelName) && canonicalModels.some((model) => model.status === 'active' && model.model_key.toLowerCase() === modelName)

  const apiKeys = apiKeysQuery.data?.items ?? []
  const listedKeyIds = new Set(apiKeys.map((apiKey) => apiKey.id))
  const keyOptions = [
    ...apiKeys.map((apiKey) => ({
      value: apiKey.id,
      label: apiKey.name,
      description: t(isRestrictedAPIKey(apiKey) ? 'groups.fields.restrictedKey' : 'groups.fields.unrestrictedKey'),
    })),
    ...(original?.api_keys ?? [])
      .filter((apiKey) => !listedKeyIds.has(apiKey.id))
      .map((apiKey) => ({
        value: apiKey.id,
        label: apiKey.name,
        description: t(apiKey.restricted ? 'groups.fields.restrictedKey' : 'groups.fields.unrestrictedKey'),
      })),
  ]

  function patch(value: Partial<RouteGroupDraft>) {
    setDraft((current) => ({ ...current, ...value }))
  }

  const removingRules = draft.rules.filter((rule) => rule.memberKey === removing).length
  const strategies = STRATEGIES.includes(draft.strategy) ? STRATEGIES : [...STRATEGIES, draft.strategy]
  const affinities = AFFINITY_OPTIONS.includes(draft.affinity) ? AFFINITY_OPTIONS : [...AFFINITY_OPTIONS, draft.affinity]

  function requestRemove(key: string) {
    if (draft.rules.some((rule) => rule.memberKey === key)) setRemoving(key)
    else patch(removeMember(draft, key))
  }

  function save() {
    saveMutation.mutate(buildRouteGroupInput(draft, original))
  }

  function submit() {
    setSubmitted(true)
    if (hasDraftErrors(errors)) return
    if (affected.length) {
      setConfirming(true)
      return
    }
    save()
  }

  const errorText = (code?: string) => (code ? t(`groups.validation.${code}`) : undefined)

  return (
    <Dialog open onOpenChange={(open) => { if (!open && !pending) onClose() }}>
      <DialogContent size="form" swipeDismiss={false} onOpenAutoFocus={(event) => event.preventDefault()}>
        <DialogHeader>
          <DialogTitle>{t(original ? 'groups.editTitle' : 'groups.createTitle')}</DialogTitle>
        </DialogHeader>
        <DialogBody className="space-y-4">
          <div className="grid items-start gap-4 lg:grid-cols-2">
            <FormField label={t('groups.fields.name')} required error={errorText(visibleErrors.name)}>
              <Input value={draft.name} onChange={(event) => patch({ name: event.target.value })} aria-label={t('groups.fields.name')} />
            </FormField>
            <FormField
              label={t('groups.fields.modelName')}
              required
              error={errorText(visibleErrors.modelName)}
              description={t(takesOver ? 'groups.fields.takesOver' : 'groups.fields.modelNameHint')}
            >
              <Input value={draft.modelName} onChange={(event) => patch({ modelName: event.target.value })} aria-label={t('groups.fields.modelName')} spellCheck={false} />
            </FormField>
          </div>
          <FormField label={t('groups.fields.description')}>
            <TextArea value={draft.description} onChange={(event) => patch({ description: event.target.value })} aria-label={t('groups.fields.description')} />
          </FormField>
          <Switch checked={draft.enabled} onCheckedChange={(enabled) => patch({ enabled })} label={t('groups.fields.enabled')} />
          <div className="grid items-start gap-4 lg:grid-cols-2">
            <FormField label={t('groups.fields.strategy')} description={t(`groups.strategies.${draft.strategy}.hint`, { defaultValue: '' })}>
              <Select value={draft.strategy} onValueChange={(value) => patch({ strategy: value as RouteGroupStrategy })}>
                <SelectTrigger aria-label={t('groups.fields.strategy')}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent searchable={false}>
                  {strategies.map((strategy) => (
                    <SelectItem key={strategy} value={strategy}>{t(`groups.strategies.${strategy}.label`, { defaultValue: strategy })}</SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </FormField>
            <FormField label={t('groups.fields.affinity')} description={t(`groups.affinity.${draft.affinity}.hint`, { defaultValue: '' })}>
              <Select value={draft.affinity} onValueChange={(value) => patch({ affinity: value as RouteGroupAffinity })}>
                <SelectTrigger aria-label={t('groups.fields.affinity')}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent searchable={false}>
                  {affinities.map((affinity) => (
                    <SelectItem key={affinity} value={affinity}>{t(`groups.affinity.${affinity}.label`, { defaultValue: affinity })}</SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </FormField>
          </div>
          <FormField label={t('groups.fields.timeout')} description={t('groups.fields.timeoutHint')} error={errorText(errors.timeout)}>
            <Input type="text" inputMode="decimal" value={draft.timeoutSeconds} onChange={(event) => patch({ timeoutSeconds: event.target.value })} aria-label={t('groups.fields.timeout')} />
          </FormField>

          <section className="space-y-3 border-t border-separator pt-4">
            <h3 className="text-body font-semibold text-label">{t('groups.fields.members')}</h3>
            <RouteGroupMembersEditor
              members={draft.members}
              strategy={draft.strategy}
              canonicalModels={canonicalModels}
              errors={visibleErrors.byMember}
              disabled={pending}
              onChange={(members) => patch({ members })}
              onRemove={requestRemove}
            />
            {errorText(visibleErrors.members) ? <p role="alert" className="text-footnote text-danger">{errorText(visibleErrors.members)}</p> : null}
          </section>

          <section className="space-y-3 border-t border-separator pt-4">
            <h3 className="text-body font-semibold text-label">{t('groups.rules.title')}</h3>
            <RouteGroupRulesEditor
              rules={draft.rules}
              members={draft.members}
              errors={visibleErrors.byRule}
              disabled={pending}
              onChange={(rules) => patch({ rules })}
            />
            {errorText(visibleErrors.rules) ? <p role="alert" className="text-footnote text-danger">{errorText(visibleErrors.rules)}</p> : null}
          </section>

          <section className="grid items-start gap-4 border-t border-separator pt-4 lg:grid-cols-2">
            <FormField label={t('groups.fields.access')} description={t(`groups.access.${draft.access}.hint`)}>
              <Select value={draft.access} onValueChange={(value) => patch({ access: value as RouteGroupAccess })}>
                <SelectTrigger aria-label={t('groups.fields.access')}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent searchable={false}>
                  {ACCESS_OPTIONS.map((access) => (
                    <SelectItem key={access} value={access}>{t(`groups.access.${access}.label`)}</SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </FormField>
            <FormField label={t('groups.fields.keys')}>
              <MultiSelect
                value={draft.apiKeyIds}
                options={keyOptions}
                placeholder={t('groups.fields.keysPlaceholder')}
                searchPlaceholder={t('groups.fields.keysSearch')}
                emptyText={t('groups.fields.noKeys')}
                onChange={(apiKeyIds) => patch({ apiKeyIds })}
              />
            </FormField>
          </section>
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
        <ConfirmDialog
          open={removing != null}
          title={t('groups.rules.removeMemberTitle')}
          description={t('groups.rules.removeMemberDescription', { count: removingRules })}
          confirmLabel={t('groups.rules.removeMemberConfirm')}
          destructive
          onCancel={() => setRemoving(null)}
          onConfirm={() => {
            if (removing != null) patch(removeMember(draft, removing))
            setRemoving(null)
          }}
        />
      </DialogContent>
    </Dialog>
  )
}
