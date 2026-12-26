import { useTranslation } from 'react-i18next'
import { FormField } from '@/components/ui/form-field'
import { MultiSelect } from '@/components/ui/multi-select'
import { automaticRouteGroups, isRouteGroupOnlyScope } from '@/features/api-keys/lib/api-key-route-groups'
import type { APIKeyFormValues } from '@/features/api-keys/lib/types'
import type { RouteGroup } from '@/features/routes/api/route-groups'

export function RouteGroupAccessField({
  groups,
  loading,
  values,
  onChange,
}: {
  groups: RouteGroup[]
  loading: boolean
  values: APIKeyFormValues
  onChange: (routeGroupIds: string[]) => void
}) {
  const { t } = useTranslation('api-keys')
  const automatic = automaticRouteGroups(groups, values)
  const restricted = values.sitePolicy === 'allow_list' || values.modelPolicy === 'allow_list'
  const unknown = values.routeGroupIds === undefined
  const description = unknown
    ? t('form.routeGroups.unavailable')
    : isRouteGroupOnlyScope(values)
      ? t('form.routeGroups.onlyGroups')
      : restricted
        ? t('form.routeGroups.restricted')
        : automatic.length
          ? t('form.routeGroups.automatic', { names: automatic.map((group) => group.name).join(', ') })
          : t('form.routeGroups.unrestricted')

  return (
    <FormField label={t('form.routeGroups.label')} description={description}>
      <MultiSelect
        value={values.routeGroupIds ?? []}
        options={groups.map((group) => ({
          value: group.id,
          label: group.name,
          description: group.enabled ? group.model_name : `${group.model_name} · ${t('form.routeGroups.disabled')}`,
        }))}
        placeholder={t('form.routeGroups.placeholder')}
        searchPlaceholder={t('form.routeGroups.search')}
        emptyText={t('form.routeGroups.empty')}
        disabled={loading || unknown}
        onChange={onChange}
      />
    </FormField>
  )
}
