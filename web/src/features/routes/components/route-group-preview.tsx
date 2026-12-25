import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import {
  getRouteGroupUsage,
  previewRouteGroup,
  routeGroupQueryKeys,
  type RouteGroup,
  type RouteGroupCandidate,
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

export function RouteGroupPreview({ group }: { group: RouteGroup }) {
  const { t } = useTranslation('routes')
  const [sessionInput, setSessionInput] = useState('')
  const [session, setSession] = useState('')
  const previewQuery = useQuery({
    queryKey: routeGroupQueryKeys.preview(group.id, session),
    queryFn: () => previewRouteGroup(group.id, session),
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
          className="flex items-center gap-2"
          onSubmit={(event) => {
            event.preventDefault()
            setSession(sessionInput.trim())
          }}
        >
          <Input
            value={sessionInput}
            onChange={(event) => setSessionInput(event.target.value)}
            placeholder={t('groups.preview.sessionPlaceholder')}
            aria-label={t('groups.preview.sessionPlaceholder')}
          />
          <Button type="submit" variant="secondary" disabled={previewQuery.isFetching}>
            {t('groups.preview.run')}
          </Button>
        </form>
        {previewQuery.isLoading ? (
          <Skeleton className="h-20 w-full" />
        ) : previewQuery.isError ? (
          <p className="text-body text-danger">{t('groups.preview.loadFailed')}</p>
        ) : previewQuery.data ? (
          <>
            <RouteGroupCandidateList items={previewQuery.data.items} />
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

export function RouteGroupCandidateList({ items }: { items: RouteGroupCandidate[] }) {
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
