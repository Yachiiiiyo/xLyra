import { BrandMark } from '@/components/common/brand-mark'
import type { RouteGroupCatalog } from '@/features/routes/lib/route-group-catalog'
import { modelName, type ModelDraft } from '@/features/routes/lib/route-group-sites'
import { getProviderCatalogEntry } from '@/lib/brands'

export function RouteGroupModelMark({ model, catalog }: { model: ModelDraft; catalog: RouteGroupCatalog | undefined }) {
  const name = modelName(model)
  const provider = catalog?.models.get(model.modelKey)?.provider ?? ''
  return <BrandMark iconPath={getProviderCatalogEntry(provider)?.iconPath} label={name} fallback={name} size="sm" />
}
