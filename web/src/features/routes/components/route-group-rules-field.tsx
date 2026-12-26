import { ArrowRight, Plus, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import type { RouteGroupCatalog } from '@/features/routes/lib/route-group-catalog'
import type { RuleDraft } from '@/features/routes/lib/route-group-form'
import { kindConditions, MAX_RULES, RULE_KINDS, ruleKind, ruleSummary, type RuleKind } from '@/features/routes/lib/route-group-rules'
import { modelName, rowLabel, type ModelDraft } from '@/features/routes/lib/route-group-sites'
import { newId } from '@/lib/id'

export function RouteGroupRulesField({
  rules,
  models,
  catalog,
  invalid,
  onChange,
}: {
  rules: RuleDraft[]
  models: ModelDraft[]
  catalog: RouteGroupCatalog | undefined
  invalid: string[]
  onChange: (rules: RuleDraft[]) => void
}) {
  const { t } = useTranslation('routes')
  const used = rules.map((rule) => ruleKind(rule.conditions))
  const free = RULE_KINDS.filter((kind) => !used.includes(kind))
  const patch = (key: string, value: Partial<RuleDraft>) => onChange(rules.map((rule) => (rule.key === key ? { ...rule, ...value } : rule)))
  const conditionsOf = (kind: RuleKind) => {
    const conditions = kindConditions(kind)
    return { conditions, tokens: conditions.min_input_tokens == null ? '' : String(conditions.min_input_tokens) }
  }

  function add() {
    onChange([...rules, { key: newId(), enabled: true, ...conditionsOf(free[0]), scope: 'model', modelKey: models[models.length - 1].key }])
  }

  return (
    <FormField label={t('groups.rules.title')} error={invalid.length ? t('groups.validation.tokens') : undefined}>
      <div className="space-y-2">
        {rules.map((rule) => {
          const kind = ruleKind(rule.conditions)
          const owner = models.find((item) => item.sites.some((site) => site.key === rule.rowKey))
          const row = owner?.sites.find((item) => item.key === rule.rowKey)
          return (
            <div key={rule.key} className="flex flex-wrap items-center gap-2">
              {kind ? (
                <Select value={kind} onValueChange={(value) => patch(rule.key, conditionsOf(value as RuleKind))}>
                  <SelectTrigger className="w-36 shrink-0" aria-label={t('groups.rules.condition')}><SelectValue /></SelectTrigger>
                  <SelectContent searchable={false}>
                    {[kind, ...free].map((item) => <SelectItem key={item} value={item}>{t(`groups.rules.kinds.${item}`)}</SelectItem>)}
                  </SelectContent>
                </Select>
              ) : <span className="min-w-36 text-callout text-label">{ruleSummary(rule.conditions, t)}</span>}
              {kind === 'long' ? (
                <Input
                  className="w-28"
                  inputMode="numeric"
                  value={rule.tokens}
                  aria-label={t('groups.rules.tokens')}
                  aria-invalid={invalid.includes(rule.key)}
                  onChange={(event) => patch(rule.key, { tokens: event.target.value })}
                />
              ) : null}
              <ArrowRight className="size-4 shrink-0 text-label-3" />
              <div className="min-w-40 flex-1">
                <Select
                  value={rule.scope === 'member' && row ? `member:${row.key}` : `model:${rule.modelKey}`}
                  onValueChange={(value) => {
                    if (value.startsWith('model:')) patch(rule.key, { scope: 'model', modelKey: value.slice('model:'.length) })
                    else if (owner) patch(rule.key, { scope: 'member', modelKey: owner.key })
                  }}
                >
                  <SelectTrigger aria-label={t('groups.rules.target')}><SelectValue /></SelectTrigger>
                  <SelectContent searchable={false}>
                    {models.map((item) => <SelectItem key={item.key} value={`model:${item.key}`}>{modelName(item)}</SelectItem>)}
                    {owner && row ? (
                      <SelectItem value={`member:${row.key}`}>{`${modelName(owner)} · ${rowLabel(row, owner.modelKey, catalog, t('groups.allSites'))}`}</SelectItem>
                    ) : null}
                  </SelectContent>
                </Select>
              </div>
              {!rule.enabled ? (
                <>
                  <Badge variant="neutral">{t('groups.site.disabled')}</Badge>
                  <Button type="button" size="sm" variant="ghost" onClick={() => patch(rule.key, { enabled: true })}>{t('groups.site.enable')}</Button>
                </>
              ) : null}
              <Button type="button" variant="ghost" size="icon-sm" aria-label={t('groups.rules.remove')} onClick={() => onChange(rules.filter((item) => item.key !== rule.key))}><X /></Button>
            </div>
          )
        })}
        {free.length && models.length && rules.length < MAX_RULES ? (
          <Button type="button" size="sm" variant="secondary" onClick={add}><Plus />{t('groups.rules.add')}</Button>
        ) : null}
      </div>
    </FormField>
  )
}
