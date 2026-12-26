import { useState, type FormEvent } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { Switch } from '@/components/ui/switch'
import { TimePicker } from '@/components/ui/time-picker'
import {
  getRouteGroupUsage,
  previewRouteGroup,
  routeGroupQueryKeys,
  type RouteGroup,
  type RouteGroupCandidate,
  type RouteGroupPreviewResult,
  type RouteRequestFeatures,
  type RouteGroupUsage,
} from '@/features/routes/api/route-groups'
import { RouteExcludedList } from '@/features/routes/components/route-excluded-list'
import {
  configuredShares,
  formatShare,
  groupByTier,
  memberLabel,
  usageShares,
} from '@/features/routes/lib/route-group-form'
import {
  EMPTY_PREVIEW_FEATURES,
  previewFeatures,
  RULE_EFFORTS,
  RULE_PROTOCOLS,
  ruleNumber,
  ruleSummary,
  type PreviewFeatureDraft,
} from '@/features/routes/lib/route-group-rules'
import { seatFactorEntries, speedBand } from '@/features/routes/lib/route-seat-factors'

export function RouteGroupPreview({ group }: { group: RouteGroup }) {
  const { t } = useTranslation('routes')
  const [sessionInput, setSessionInput] = useState('')
  const [session, setSession] = useState('')
  const [featureDraft, setFeatureDraft] = useState<PreviewFeatureDraft>(EMPTY_PREVIEW_FEATURES)
  const [submittedFeatures, setSubmittedFeatures] = useState<RouteRequestFeatures>({})
  const hasRules = Boolean(group.rules?.length)
  const features = hasRules ? submittedFeatures : {}
  const invalidFeatures = hasRules && previewFeatures(featureDraft) === null
  const previewQuery = useQuery({
    queryKey: routeGroupQueryKeys.preview(group.id, session, features),
    queryFn: () => previewRouteGroup(group.id, session, features),
  })
  const usageQuery = useQuery({
    queryKey: routeGroupQueryKeys.usage(group.id),
    queryFn: () => getRouteGroupUsage(group.id),
  })

  return (
    <div className="space-y-5">
      <div className="space-y-3">
        <div className="text-footnote font-medium text-label-2">{t('groups.preview.title')}</div>
        <form
          className="space-y-3"
          onSubmit={(event: FormEvent) => {
            event.preventDefault()
            const next = hasRules ? previewFeatures(featureDraft) : {}
            if (!next) return
            setSession(sessionInput.trim())
            setSubmittedFeatures(next)
          }}
        >
          {hasRules ? (
            <RouteGroupFeatureFields
              draft={featureDraft}
              invalidTokens={invalidFeatures}
              onChange={setFeatureDraft}
            />
          ) : null}
          <div className="flex items-center gap-2">
            <Input
              value={sessionInput}
              onChange={(event) => setSessionInput(event.target.value)}
              placeholder={t('groups.preview.sessionPlaceholder')}
              aria-label={t('groups.preview.sessionPlaceholder')}
            />
            <Button type="submit" variant="secondary" disabled={previewQuery.isFetching}>
              {t('groups.preview.run')}
            </Button>
          </div>
        </form>
        {previewQuery.isLoading ? (
          <Skeleton className="h-20 w-full" />
        ) : previewQuery.isError ? (
          <p className="text-body text-danger">{t('groups.preview.loadFailed')}</p>
        ) : previewQuery.data ? (
          <>
            {hasRules ? <RouteGroupMatchedRule group={group} rule={previewQuery.data.rule} /> : null}
            <RouteGroupCandidateList items={previewQuery.data.items} strategy={group.strategy} />
            <RouteExcludedList items={previewQuery.data.excluded} />
          </>
        ) : null}
      </div>

      <div className="space-y-2">
        <div className="text-footnote font-medium text-label-2">{t('groups.usage.title')}</div>
        <p className="text-footnote text-label-3">{t('groups.usage.hint')}</p>
        {usageQuery.isLoading ? (
          <Skeleton className="h-20 w-full" />
        ) : usageQuery.isError || !usageQuery.data ? (
          <p className="text-body text-danger">{t('groups.usage.loadFailed')}</p>
        ) : (
          <RouteGroupUsageList group={group} usage={usageQuery.data} />
        )}
      </div>
    </div>
  )
}

function RouteGroupFeatureFields({
  draft,
  invalidTokens,
  onChange,
}: {
  draft: PreviewFeatureDraft
  invalidTokens: boolean
  onChange: (draft: PreviewFeatureDraft) => void
}) {
  const { t } = useTranslation('routes')
  const patch = (value: Partial<PreviewFeatureDraft>) => onChange({ ...draft, ...value })
  const choices = [
    { field: 'protocol', label: t('groups.rules.protocols'), group: 'protocolNames', values: RULE_PROTOCOLS },
    { field: 'effort', label: t('groups.rules.efforts'), group: 'effortNames', values: RULE_EFFORTS },
  ] as const

  return (
    <div className="space-y-3 rounded-inner bg-fill-4 p-3">
      <p className="text-footnote text-label-2">{t('groups.preview.featuresHint')}</p>
      <div className="grid gap-3 sm:grid-cols-2">
        {choices.map((choice) => (
          <FormField key={choice.field} label={choice.label}>
            <Select value={draft[choice.field] || 'unset'} onValueChange={(value) => patch({ [choice.field]: value === 'unset' ? '' : value })}>
              <SelectTrigger aria-label={choice.label}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent searchable={false}>
                <SelectItem value="unset">{t('groups.preview.unset')}</SelectItem>
                {choice.values.map((value) => (
                  <SelectItem key={value} value={value}>{t(`groups.rules.${choice.group}.${value}`)}</SelectItem>
                ))}
              </SelectContent>
            </Select>
          </FormField>
        ))}
        <FormField label={t('groups.preview.inputTokens')} error={invalidTokens ? t('groups.validation.ruleTokens') : undefined}>
          <Input type="text" inputMode="numeric" value={draft.inputTokens} aria-label={t('groups.preview.inputTokens')} onChange={(event) => patch({ inputTokens: event.target.value })} />
        </FormField>
        <FormField label={t('groups.preview.time')} description={t('groups.rules.timeHint')}>
          <TimePicker value={draft.time} minuteStep={1} onValueChange={(value) => patch({ time: value ?? '' })} />
        </FormField>
      </div>
      <Switch checked={draft.hasImage} onCheckedChange={(hasImage) => patch({ hasImage })} label={t('groups.rules.image.with')} />
    </div>
  )
}

export function RouteGroupMatchedRule({ group, rule }: { group: RouteGroup; rule: RouteGroupPreviewResult['rule'] }) {
  const { t } = useTranslation('routes')
  if (!rule) return <p className="text-footnote text-label-2">{t('groups.preview.noRule')}</p>
  const matched = group.rules?.find((item) => item.id === rule.id)
  const number = ruleNumber(group.rules ?? [], rule.id) ?? rule.position + 1

  return (
    <div className="flex flex-wrap items-center gap-1.5">
      <Badge variant="info">{t('groups.preview.matchedRule', { number })}</Badge>
      {matched ? <span className="min-w-0 break-all text-footnote text-label-2">{ruleSummary(matched.conditions, t)}</span> : null}
    </div>
  )
}

export function RouteGroupCandidateList({ items, strategy }: { items: RouteGroupCandidate[]; strategy?: string }) {
  const { t } = useTranslation('routes')
  if (!items.length) {
    return <p className="text-body text-label-2">{t('groups.preview.empty')}</p>
  }

  return (
    <ol className="divide-y divide-separator">
      {items.map((item, index) => (
        <li key={`${item.member?.id ?? ''}-${item.model.site_model_id}-${item.credential.id ?? ''}-${index}`} className="space-y-1.5 py-2.5">
          <div className="break-all text-body font-medium text-label">{`${index + 1}. ${item.site.name} → ${item.model.upstream_model_name}`}</div>
          <div className="flex flex-wrap items-center gap-1.5">
            {item.member ? <Badge variant="neutral">{t('groups.tier', { tier: item.member.tier })}</Badge> : null}
            {item.credential_pinned && item.credential.name ? <Badge variant="neutral">{item.credential.name}</Badge> : null}
            {item.expected_share != null ? (
              <Badge variant="info">{t('groups.preview.expectedShare', { share: formatShare(item.expected_share) })}</Badge>
            ) : null}
            {item.cooling ? <Badge variant="warning">{t('channels.cooling')}</Badge> : null}
            {seatFactorEntries(strategy, item.factors, item.effective_weight).map((entry) => {
              const band = entry.key === 'speed' && strategy === 'fastest' && item.factors ? speedBand(item.factors.speed) : null
              return (
                <Badge key={entry.key} variant="neutral">
                  {`${t(`groups.preview.factors.${entry.key}`)} ${band ? t(`groups.preview.bands.${band}`) : entry.value ?? t('groups.preview.noData')}`}
                </Badge>
              )
            })}
          </div>
        </li>
      ))}
    </ol>
  )
}

export function RouteGroupUsageList({ group, usage }: { group: RouteGroup; usage: RouteGroupUsage }) {
  const { t } = useTranslation('routes')
  const keyed = group.members.map((member) => ({ ...member, key: member.id }))
  const configured = configuredShares(keyed)
  const actual = usageShares(group.members, usage)

  return (
    <div className="space-y-3">
      <div className="text-footnote text-label-2">{t('groups.usage.total', { count: usage.total })}</div>
      {groupByTier(group.members).map(({ tier, members }) => (
        <div key={tier}>
          <div className="text-caption-1 text-label-3">{t('groups.tier', { tier })}</div>
          <ul className="divide-y divide-separator">
            {members.map((member) => {
              const share = configured.get(member.id)
              const stats = actual.get(member.id)
              return (
                <li key={member.id} className="flex flex-wrap items-center justify-between gap-2 py-2">
                  <span className="min-w-0 break-all text-body text-label">{memberLabel(member, t('groups.allSites'))}</span>
                  <span className="text-footnote text-label-2 tabular-nums">
                    {group.strategy === 'weighted'
                      ? `${t('groups.usage.configured', { share: share == null ? '-' : formatShare(share) })} · `
                      : ''}
                    {t('groups.usage.actual', {
                      share: stats?.share == null ? '-' : formatShare(stats.share),
                      count: stats?.requests ?? 0,
                    })}
                  </span>
                </li>
              )
            })}
          </ul>
        </div>
      ))}
    </div>
  )
}
