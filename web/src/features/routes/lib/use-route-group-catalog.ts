import { useMemo } from 'react'
import { useQuery } from '@tanstack/react-query'
import { buildCatalog } from '@/features/routes/lib/route-group-catalog'
import { listSiteGroups, siteGroupQueryKeys } from '@/features/settings/api/site-groups'
import { listAllSiteModels, listCanonicalModels, listSitesWithOAuth, sitesQueryKeys } from '@/features/sites/api/sites'

export function useRouteGroupCatalog() {
  const models = useQuery({ queryKey: [...sitesQueryKeys.all, 'canonical-models'], queryFn: listCanonicalModels })
  const sites = useQuery({ queryKey: sitesQueryKeys.listWithOAuth(), queryFn: listSitesWithOAuth })
  const siteModels = useQuery({ queryKey: sitesQueryKeys.allModels(), queryFn: listAllSiteModels, staleTime: 0 })
  const siteGroups = useQuery({ queryKey: siteGroupQueryKeys.list(), queryFn: listSiteGroups })
  const catalog = useMemo(() => (
    models.data && sites.data && siteModels.data && siteGroups.data
      ? buildCatalog(models.data.items, sites.data.items, siteModels.data, siteGroups.data.items)
      : undefined
  ), [models.data, sites.data, siteModels.data, siteGroups.data])
  const error = catalog ? null : models.error ?? sites.error ?? siteModels.error ?? siteGroups.error
  return { catalog, error }
}
