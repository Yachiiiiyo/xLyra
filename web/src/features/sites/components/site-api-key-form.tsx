import { Input } from '@/components/ui/input'
import { TextArea } from '@/components/ui/textarea'
import type { APIKeyFormDraft } from '@/features/sites/components/site-api-key-form-data'

export function SiteAPIKeyFormFields({
  draft,
  onChange,
  showAPIKey,
  apiKeyOptional = false,
  apiKeyLabel,
  apiKeyPlaceholder,
  apiKeyHint,
  apiKeyMultiline = false,
  showCostMultiplier,
  t,
}: {
  draft: APIKeyFormDraft
  onChange: (value: APIKeyFormDraft) => void
  showAPIKey: boolean
  apiKeyOptional?: boolean
  apiKeyLabel?: string
  apiKeyPlaceholder?: string
  apiKeyHint?: string
  apiKeyMultiline?: boolean
  showCostMultiplier: boolean
  t: (key: string) => string
}) {
  return (
    <div className="space-y-4">
      <label className="block space-y-2">
        <span className="block text-body font-medium">{t('apiKeys.name')}</span>
        <Input
          value={draft.name}
          maxLength={100}
          onChange={(event) => onChange({ ...draft, name: event.target.value })}
        />
      </label>
      <div
        className={showCostMultiplier ? 'grid grid-cols-2 gap-3' : undefined}
      >
        <label className="block space-y-2">
          <span className="block text-body font-medium">
            {t('apiKeys.routingPriority')}
          </span>
          <Input
            type="number"
            min="1"
            max="5"
            step="0.1"
            value={draft.routingPriority}
            onChange={(event) =>
              onChange({ ...draft, routingPriority: event.target.value })
            }
          />
        </label>
        {showCostMultiplier ? (
          <label className="block space-y-2">
            <span className="block text-body font-medium">
              {t('apiKeys.costMultiplier')}
            </span>
            <Input
              type="number"
              min="0.01"
              max="100"
              step="0.0001"
              value={draft.upstreamCostMultiplier}
              onChange={(event) =>
                onChange({
                  ...draft,
                  upstreamCostMultiplier: event.target.value,
                })
              }
            />
          </label>
        ) : null}
      </div>
      {showAPIKey ? (
        <label className="block space-y-2">
          <span className="block text-body font-medium">{apiKeyLabel ?? 'ApiKey'}</span>
          {apiKeyMultiline ? (
            <TextArea
              rows={5}
              className="font-mono text-xs"
              value={draft.apiKey}
              autoComplete="off"
              placeholder={
                apiKeyPlaceholder ?? (apiKeyOptional ? t('apiKeys.optionalPlaceholder') : undefined)
              }
              onChange={(event) =>
                onChange({ ...draft, apiKey: event.target.value })
              }
            />
          ) : (
            <Input
              value={draft.apiKey}
              autoComplete="off"
              placeholder={
                apiKeyPlaceholder ?? (apiKeyOptional ? t('apiKeys.optionalPlaceholder') : undefined)
              }
              onChange={(event) =>
                onChange({ ...draft, apiKey: event.target.value })
              }
            />
          )}
          {apiKeyHint ? (
            <span className="block text-footnote text-label-2">{apiKeyHint}</span>
          ) : null}
        </label>
      ) : null}
    </div>
  )
}
