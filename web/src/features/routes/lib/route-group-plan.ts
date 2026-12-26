import { modelOptions, optionLabel, type RouteGroupCatalog } from '@/features/routes/lib/route-group-catalog'
import type { RuleDraft } from '@/features/routes/lib/route-group-form'
import { isAvailable, levels, rowLabel, type ModelDraft, type SiteRow } from '@/features/routes/lib/route-group-sites'

export const ATTEMPT_BUDGET = 6
export const ATTEMPTS_PER_WHOLE_MODEL = 3
const RESERVED_MODELS = 2

export type PlanStep = {
  key: string
  modelKey: string
  siteId: string
  label: string
  rank: number
  order: number
  reach: boolean
}

type Seat = Omit<PlanStep, 'rank' | 'order' | 'reach' | 'modelKey'> & { rowKey: string; whole: boolean }
type Run = { modelKey: string; levels: Seat[][] }

function modelLevels(model: ModelDraft, catalog: RouteGroupCatalog | undefined) {
  const options = modelOptions(catalog, model.modelKey)
  const listed = new Set<string>()
  const usable = (row: SiteRow) => row.enabled && isAvailable(row, model.modelKey, catalog)
  return levels(model.sites).map((level) => level.filter(usable).flatMap((row): Seat[] => {
    if (row.kind !== 'model') {
      const siteModelId = row.siteModelId ?? row.key
      listed.add(siteModelId)
      return [{ key: row.key, rowKey: row.key, siteId: row.siteId ?? siteModelId, label: rowLabel(row, model.modelKey, catalog, ''), whole: false }]
    }
    return options.filter((option) => !listed.has(option.siteModelId)).map((option) => {
      listed.add(option.siteModelId)
      return { key: `${row.key}:${option.siteModelId}`, rowKey: row.key, siteId: option.siteId, label: optionLabel(option, options), whole: true }
    })
  })).filter((level) => level.length)
}

export function planRoute(models: ModelDraft[], rule: RuleDraft | undefined, catalog: RouteGroupCatalog | undefined, budget = ATTEMPT_BUDGET): PlanStep[] {
  let runs: Run[] = models.map((model) => ({ modelKey: model.key, levels: modelLevels(model, catalog) }))
  if (rule?.scope === 'model') {
    runs = [...runs.filter((run) => run.modelKey === rule.modelKey), ...runs.filter((run) => run.modelKey !== rule.modelKey)]
  } else if (rule) {
    const lead = runs.flatMap((run) => {
      const seats = run.levels.flat().filter((seat) => seat.rowKey === rule.rowKey)
      return seats.length ? [{ modelKey: run.modelKey, levels: [seats] }] : []
    })
    runs = [...lead, ...runs.map((run) => ({
      modelKey: run.modelKey,
      levels: run.levels.map((level) => level.filter((seat) => seat.rowKey !== rule.rowKey)).filter((level) => level.length),
    }))]
  }
  const merged = runs.filter((run) => run.levels.length).reduce<Run[]>((result, run) => {
    const previous = result[result.length - 1]
    if (previous?.modelKey === run.modelKey) previous.levels.push(...run.levels)
    else result.push({ modelKey: run.modelKey, levels: [...run.levels] })
    return result
  }, [])
  const interleaved = new Set(merged.map((run) => run.modelKey)).size < merged.length
  const total = merged.reduce((sum, run) => sum + run.levels.flat().length, 0)
  const rowSeats = new Map<string, number>()
  for (const seat of merged.flatMap((run) => run.levels.flat())) rowSeats.set(seat.rowKey, (rowSeats.get(seat.rowKey) ?? 0) + 1)

  let left = budget
  let order = 0
  return merged.flatMap((run, index) => {
    const taken = new Map<string, number>()
    const seats = run.levels.flatMap((level, rank) => level.map((seat) => {
      const count = taken.get(seat.rowKey) ?? 0
      taken.set(seat.rowKey, count + 1)
      const capped = seat.whole && total > (rowSeats.get(seat.rowKey) ?? 0) && count >= ATTEMPTS_PER_WHOLE_MODEL
      return { seat, rank, capped }
    }))
    const eligible = seats.filter((item) => !item.capped).length
    const reserved = interleaved ? 0 : Math.min(RESERVED_MODELS, merged.length - index - 1)
    const quota = Math.min(eligible, Math.max(left ? 1 : 0, left - reserved))
    left -= quota
    let used = 0
    return seats.map(({ seat, rank, capped }) => {
      const reach = !capped && used < quota
      if (reach) used += 1
      return { key: seat.key, modelKey: run.modelKey, siteId: seat.siteId, label: seat.label, rank, order: reach ? ++order : 0, reach }
    })
  })
}
