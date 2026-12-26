import { ArrowDown, ArrowUp, Plus, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button } from '@/components/ui/button'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { MultiSelect } from '@/components/ui/multi-select'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { TimePicker } from '@/components/ui/time-picker'
import { memberLabel, sortByTier, type MemberDraft } from '@/features/routes/lib/route-group-form'
import {
  emptyRule,
  MAX_RULES,
  moveRule,
  RULE_EFFORTS,
  RULE_PROTOCOLS,
  type RuleDraft,
  type RuleDraftErrors,
  type RuleImage,
} from '@/features/routes/lib/route-group-rules'
import { newId } from '@/lib/id'

const IMAGE_OPTIONS: RuleImage[] = ['any', 'with', 'without']

export function RouteGroupRulesEditor({
  rules,
  members,
  errors,
  disabled,
  onChange,
}: {
  rules: RuleDraft[]
  members: MemberDraft[]
  errors: Record<string, RuleDraftErrors>
  disabled?: boolean
  onChange: (rules: RuleDraft[]) => void
}) {
  const { t } = useTranslation('routes')
  const targets = sortByTier(members)

  function update(key: string, patch: Partial<RuleDraft>) {
    onChange(rules.map((rule) => (rule.key === key ? { ...rule, ...patch } : rule)))
  }

  const errorText = (code?: string) => (code ? t(`groups.validation.${code}`) : undefined)
  const options = (group: 'protocolNames' | 'effortNames', known: string[], selected: string[]) => (
    [...known, ...selected.filter((value) => !known.includes(value))]
      .map((value) => ({ value, label: t(`groups.rules.${group}.${value}`, { defaultValue: value }) }))
  )

  return (
    <div className="space-y-3">
      <p className="text-footnote text-label-2">{t('groups.rules.hint')}</p>
      <ol className="space-y-2" aria-label={t('groups.rules.title')}>
        {rules.map((rule, index) => {
          const number = index + 1
          const issue = errors[rule.key] ?? {}
          return (
            <li key={rule.key} className="space-y-3 rounded-inner border border-separator p-3">
              <div className="flex items-center gap-2">
                <div className="min-w-0 flex-1 text-body font-medium text-label">{t('groups.rules.name', { number })}</div>
                <Button type="button" variant="ghost" size="icon" disabled={disabled || index === 0} aria-label={t('groups.rules.up', { number })} onClick={() => onChange(moveRule(rules, index, -1))}>
                  <ArrowUp className="h-4 w-4" />
                </Button>
                <Button type="button" variant="ghost" size="icon" disabled={disabled || index === rules.length - 1} aria-label={t('groups.rules.down', { number })} onClick={() => onChange(moveRule(rules, index, 1))}>
                  <ArrowDown className="h-4 w-4" />
                </Button>
                <Button type="button" variant="ghost" size="icon" className="text-label-2 hover:text-danger" disabled={disabled} aria-label={t('groups.rules.remove', { number })} onClick={() => onChange(rules.filter((item) => item.key !== rule.key))}>
                  <Trash2 className="h-4 w-4" />
                </Button>
                <Switch checked={rule.enabled} disabled={disabled} aria-label={t('groups.rules.enable', { number })} onCheckedChange={(enabled) => update(rule.key, { enabled })} />
              </div>

              <FormField label={t('groups.rules.target')} error={errorText(issue.member)}>
                <Select value={rule.memberKey} disabled={disabled} onValueChange={(memberKey) => update(rule.key, { memberKey })}>
                  <SelectTrigger aria-label={t('groups.rules.targetFor', { number })}>
                    <SelectValue placeholder={t('groups.rules.selectTarget')} />
                  </SelectTrigger>
                  <SelectContent>
                    {targets.map((member) => (
                      <SelectItem key={member.key} value={member.key}>
                        {`${t('groups.tier', { tier: member.tier })} · ${memberLabel(member, t('groups.allSites'))}`}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </FormField>

              {issue.conditions ? <p role="alert" className="text-footnote text-danger">{errorText(issue.conditions)}</p> : null}

              <FormField label={t('groups.rules.protocols')}>
                <MultiSelect
                  value={rule.protocols}
                  options={options('protocolNames', RULE_PROTOCOLS, rule.protocols)}
                  placeholder={t('groups.rules.any')}
                  disabled={disabled}
                  onChange={(protocols) => update(rule.key, { protocols })}
                />
              </FormField>

              <div className="grid gap-3 sm:grid-cols-2">
                <FormField label={t('groups.rules.minTokens')} error={errorText(issue.minTokens)}>
                  <Input type="text" inputMode="numeric" value={rule.minTokens} disabled={disabled} aria-label={t('groups.rules.minTokens')} aria-invalid={Boolean(issue.minTokens)} onChange={(event) => update(rule.key, { minTokens: event.target.value })} />
                </FormField>
                <FormField label={t('groups.rules.maxTokens')} error={errorText(issue.maxTokens)}>
                  <Input type="text" inputMode="numeric" value={rule.maxTokens} disabled={disabled} aria-label={t('groups.rules.maxTokens')} aria-invalid={Boolean(issue.maxTokens)} onChange={(event) => update(rule.key, { maxTokens: event.target.value })} />
                </FormField>
              </div>

              <FormField label={t('groups.rules.imageLabel')}>
                <Select value={rule.image} disabled={disabled} onValueChange={(image) => update(rule.key, { image: image as RuleImage })}>
                  <SelectTrigger aria-label={t('groups.rules.imageLabel')}>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent searchable={false}>
                    {IMAGE_OPTIONS.map((image) => (
                      <SelectItem key={image} value={image}>{t(`groups.rules.image.${image}`)}</SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </FormField>

              <FormField label={t('groups.rules.efforts')}>
                <MultiSelect
                  value={rule.efforts}
                  options={options('effortNames', RULE_EFFORTS, rule.efforts)}
                  placeholder={t('groups.rules.any')}
                  disabled={disabled}
                  onChange={(efforts) => update(rule.key, { efforts })}
                />
              </FormField>

              <div className="space-y-1.5">
                <div className="grid gap-3 sm:grid-cols-2">
                  <FormField label={t('groups.rules.timeStart')} error={errorText(issue.timeStart)}>
                    <TimePicker value={rule.timeStart} minuteStep={1} disabled={disabled} onValueChange={(value) => update(rule.key, { timeStart: value ?? '' })} />
                  </FormField>
                  <FormField label={t('groups.rules.timeEnd')} error={errorText(issue.timeEnd)}>
                    <TimePicker value={rule.timeEnd} minuteStep={1} disabled={disabled} onValueChange={(value) => update(rule.key, { timeEnd: value ?? '' })} />
                  </FormField>
                </div>
                <p className="text-footnote text-label-2">{t('groups.rules.timeHint')}</p>
              </div>
            </li>
          )
        })}
      </ol>
      <Button
        type="button"
        size="sm"
        variant="outline"
        disabled={disabled || !targets.length || rules.length >= MAX_RULES}
        onClick={() => onChange([...rules, emptyRule(newId(), targets[0].key)])}
      >
        <Plus className="mr-1 h-3.5 w-3.5" />{t('groups.rules.add')}
      </Button>
    </div>
  )
}
