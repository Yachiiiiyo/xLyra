import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { ArrowDown, ArrowUp, GripVertical, Plus, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button } from '@/components/ui/button'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import {
  listRouteGroupMemberOptions,
  routeGroupQueryKeys,
  type RouteGroupMemberKind,
  type RouteGroupMemberOption,
  type RouteGroupStrategy,
} from '@/features/routes/api/route-groups'
import {
  configuredShares,
  formatShare,
  groupByTier,
  MAX_MEMBERS,
  MAX_TIER,
  memberLabel,
  memberTarget,
  moveMember,
  setMemberTier,
  usesWeight,
  type MemberDraft,
  type RouteGroupDraftErrors,
} from '@/features/routes/lib/route-group-form'
import type { CanonicalModelItem } from '@/features/sites/api/sites'
import { newId } from '@/lib/id'

const MEMBER_KINDS: RouteGroupMemberKind[] = ['model', 'site_model', 'credential']
const EMPTY_OPTIONS: RouteGroupMemberOption[] = []

export function RouteGroupMembersEditor({
  members,
  strategy,
  canonicalModels,
  errors,
  disabled,
  onChange,
  onRemove,
}: {
  members: MemberDraft[]
  strategy: RouteGroupStrategy
  canonicalModels: CanonicalModelItem[]
  errors: RouteGroupDraftErrors['byMember']
  disabled?: boolean
  onChange: (members: MemberDraft[]) => void
  onRemove: (key: string) => void
}) {
  const { t } = useTranslation('routes')
  const [draggedKey, setDraggedKey] = useState<string | null>(null)
  const shares = configuredShares(members)
  const maxTier = members.reduce((max, member) => Math.max(max, member.tier), 0)
  const tierOptions = [...new Set([
    ...members.map((member) => member.tier),
    ...Array.from({ length: Math.min(MAX_TIER, maxTier + 1) }, (_, index) => index + 1),
  ])].sort((a, b) => a - b)

  function update(key: string, patch: Partial<MemberDraft>) {
    onChange(members.map((member) => (member.key === key ? { ...member, ...patch } : member)))
  }

  return (
    <div className="space-y-4">
      <p className="text-footnote text-label-2">{t('groups.members.hint')}</p>
      {groupByTier(members).map(({ tier, members: tierMembers }) => (
        <div key={tier} className="space-y-2">
          <div className="text-footnote font-medium text-label-2">{t('groups.tier', { tier })}</div>
          <ol className="space-y-2" aria-label={t('groups.tier', { tier })}>
            {tierMembers.map((member, index) => {
              const name = memberLabel(member, t('groups.allSites'))
              const share = shares.get(member.key)
              const issue = errors[member.key]
              return (
                <li
                  key={member.key}
                  className="space-y-2 rounded-inner border border-separator p-2"
                  onDragOver={(event) => { if (draggedKey && !disabled) event.preventDefault() }}
                  onDrop={(event) => {
                    event.preventDefault()
                    if (draggedKey && !disabled) onChange(moveMember(members, draggedKey, member.key))
                    setDraggedKey(null)
                  }}
                >
                  <div className="flex items-center gap-2">
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      draggable={!disabled}
                      disabled={disabled}
                      aria-label={t('groups.members.drag', { name })}
                      onDragStart={(event) => {
                        event.dataTransfer.setData('text/plain', member.key)
                        event.dataTransfer.effectAllowed = 'move'
                        setDraggedKey(member.key)
                      }}
                      onDragEnd={() => setDraggedKey(null)}
                      onKeyDown={(event) => {
                        const target = event.key === 'ArrowUp' ? tierMembers[index - 1] : event.key === 'ArrowDown' ? tierMembers[index + 1] : undefined
                        if (target) {
                          event.preventDefault()
                          onChange(moveMember(members, member.key, target.key))
                        }
                      }}
                    >
                      <GripVertical className="h-4 w-4" />
                    </Button>
                    <div className="min-w-0 flex-1 break-all text-body font-medium text-label">{name}</div>
                    <Button type="button" variant="ghost" size="icon" disabled={disabled || index === 0} aria-label={t('groups.members.up', { name })} onClick={() => onChange(moveMember(members, member.key, tierMembers[index - 1].key))}>
                      <ArrowUp className="h-4 w-4" />
                    </Button>
                    <Button type="button" variant="ghost" size="icon" disabled={disabled || index === tierMembers.length - 1} aria-label={t('groups.members.down', { name })} onClick={() => onChange(moveMember(members, member.key, tierMembers[index + 1].key))}>
                      <ArrowDown className="h-4 w-4" />
                    </Button>
                    <Button type="button" variant="ghost" size="icon" className="text-label-2 hover:text-danger" disabled={disabled} aria-label={t('groups.members.remove', { name })} onClick={() => onRemove(member.key)}>
                      <Trash2 className="h-4 w-4" />
                    </Button>
                  </div>
                  <div className="flex flex-wrap items-center gap-3 pl-1">
                    <label className="flex items-center gap-1.5 text-footnote text-label-2">
                      {t('groups.members.tier')}
                      <Select value={String(member.tier)} disabled={disabled} onValueChange={(value) => onChange(setMemberTier(members, member.key, Number(value)))}>
                        <SelectTrigger className="w-20" aria-label={t('groups.members.tierFor', { name })}>
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent searchable={false}>
                          {tierOptions.map((option) => (
                            <SelectItem key={option} value={String(option)}>{option}</SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                    </label>
                    {usesWeight(strategy) ? (
                      <>
                        <label className="flex items-center gap-1.5 text-footnote text-label-2">
                          {t('groups.members.weight')}
                          <Input
                            type="text"
                            inputMode="numeric"
                            className="w-20"
                            value={member.weight}
                            disabled={disabled}
                            aria-label={t('groups.members.weightFor', { name })}
                            aria-invalid={Boolean(issue?.weight)}
                            onChange={(event) => update(member.key, { weight: event.target.value })}
                          />
                        </label>
                        {strategy === 'weighted' && share != null ? <span className="text-footnote text-label-2 tabular-nums">{t('groups.members.share', { share: formatShare(share) })}</span> : null}
                      </>
                    ) : null}
                    <span className="ml-auto">
                      <Switch
                        checked={member.enabled}
                        disabled={disabled}
                        aria-label={t('groups.members.enableFor', { name })}
                        onCheckedChange={(enabled) => update(member.key, { enabled })}
                      />
                    </span>
                  </div>
                  {[issue?.target, issue?.tier, issue?.weight].map((code) => (code ? (
                    <p key={code} role="alert" className="text-footnote text-danger">{t(`groups.validation.${code}`)}</p>
                  ) : null))}
                </li>
              )
            })}
          </ol>
        </div>
      ))}

      <AddMember
        canonicalModels={canonicalModels}
        members={members}
        disabled={disabled || members.length >= MAX_MEMBERS}
        onAdd={(member) => onChange([...members, { ...member, tier: maxTier || 1 }])}
      />
    </div>
  )
}

function AddMember({
  canonicalModels,
  members,
  disabled,
  onAdd,
}: {
  canonicalModels: CanonicalModelItem[]
  members: MemberDraft[]
  disabled: boolean
  onAdd: (member: MemberDraft) => void
}) {
  const { t } = useTranslation('routes')
  const [kind, setKind] = useState<RouteGroupMemberKind>('model')
  const [modelId, setModelId] = useState('')
  const [siteModelId, setSiteModelId] = useState('')
  const [credentialId, setCredentialId] = useState('')
  const optionsQuery = useQuery({
    queryKey: routeGroupQueryKeys.memberOptions(modelId),
    queryFn: () => listRouteGroupMemberOptions(modelId),
    enabled: kind !== 'model' && Boolean(modelId),
  })
  const options = optionsQuery.data?.items ?? EMPTY_OPTIONS
  const availableModels = canonicalModels.filter((item) => item.status === 'active' && (item.active_site_model_count ?? 0) > 0)
  const model = availableModels.find((item) => item.id === modelId)
  const option = options.find((item) => item.site_model_id === siteModelId)
  const credential = option?.credentials.find((item) => item.id === credentialId)
  const complete = Boolean(model)
    && (kind === 'model' || Boolean(option))
    && (kind !== 'credential' || Boolean(credential))
  const duplicate = complete && members.some((member) => memberTarget(member) === memberTarget({
    canonical_model_id: kind === 'model' ? modelId : null,
    site_model_id: kind === 'model' ? null : siteModelId,
    site_credential_id: kind === 'credential' ? credentialId : null,
  }))

  function add() {
    if (!model || !complete || duplicate) return
    const key = newId()
    onAdd({
      key,
      kind,
      tier: 1,
      weight: '1',
      enabled: true,
      canonical_model_id: kind === 'model' ? model.id : null,
      site_model_id: option && kind !== 'model' ? option.site_model_id : null,
      site_credential_id: kind === 'credential' ? credentialId : null,
      model_key: model.model_key,
      model_display_name: model.display_name,
      site_id: option?.site_id ?? null,
      site_name: option?.site_name ?? null,
      upstream_name: option?.upstream_name ?? null,
      credential_name: credential?.name ?? null,
    })
    setSiteModelId('')
    setCredentialId('')
  }

  return (
    <div className="space-y-3 rounded-inner bg-fill-4 p-3">
      <FormField label={t('groups.add.kind')}>
        <Select
          value={kind}
          disabled={disabled}
          onValueChange={(value) => {
            setKind(value as RouteGroupMemberKind)
            setSiteModelId('')
            setCredentialId('')
          }}
        >
          <SelectTrigger aria-label={t('groups.add.kind')}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent searchable={false}>
            {MEMBER_KINDS.map((item) => (
              <SelectItem key={item} value={item}>{t(`groups.add.kinds.${item}`)}</SelectItem>
            ))}
          </SelectContent>
        </Select>
      </FormField>
      <FormField label={t('groups.add.model')}>
        <Select
          value={modelId}
          disabled={disabled}
          onValueChange={(value) => {
            setModelId(value)
            setSiteModelId('')
            setCredentialId('')
          }}
        >
          <SelectTrigger aria-label={t('groups.add.model')}>
            <SelectValue placeholder={t('groups.add.selectModel')} />
          </SelectTrigger>
          <SelectContent>
            {availableModels.map((item) => (
              <SelectItem key={item.id} value={item.id}>{item.model_key}</SelectItem>
            ))}
          </SelectContent>
        </Select>
      </FormField>
      {kind !== 'model' && modelId ? (
        <FormField
          label={t('groups.add.siteModel')}
          error={optionsQuery.isError ? t('groups.add.loadFailed') : undefined}
          description={!optionsQuery.isLoading && !options.length ? t('groups.add.noSiteModels') : undefined}
        >
          <Select
            value={siteModelId}
            disabled={disabled || optionsQuery.isLoading}
            onValueChange={(value) => {
              setSiteModelId(value)
              setCredentialId('')
            }}
          >
            <SelectTrigger aria-label={t('groups.add.siteModel')}>
              <SelectValue placeholder={t('groups.add.selectSiteModel')} />
            </SelectTrigger>
            <SelectContent>
              {options.map((item) => (
                <SelectItem key={item.site_model_id} value={item.site_model_id}>{`${item.site_name} → ${item.upstream_name}`}</SelectItem>
              ))}
            </SelectContent>
          </Select>
        </FormField>
      ) : null}
      {kind === 'credential' && option ? (
        <FormField label={t('groups.add.credential')} description={!option.credentials.length ? t('groups.add.noCredentials') : undefined}>
          <Select value={credentialId} disabled={disabled} onValueChange={setCredentialId}>
            <SelectTrigger aria-label={t('groups.add.credential')}>
              <SelectValue placeholder={t('groups.add.selectCredential')} />
            </SelectTrigger>
            <SelectContent>
              {option.credentials.map((item) => (
                <SelectItem key={item.id} value={item.id}>{item.name}</SelectItem>
              ))}
            </SelectContent>
          </Select>
        </FormField>
      ) : null}
      {duplicate ? <p className="text-footnote text-danger">{t('groups.validation.duplicateMember')}</p> : null}
      <Button type="button" size="sm" variant="outline" disabled={disabled || !complete || duplicate} onClick={add}>
        <Plus className="mr-1 h-3.5 w-3.5" />{t('groups.add.action')}
      </Button>
    </div>
  )
}
