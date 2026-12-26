import type { RouteSeatFactors } from '@/features/routes/api/route-groups'

export type SeatFactorEntry = { key: 'firstOutput' | 'speed' | 'health' | 'price' | 'quota' | 'weight'; value: string | null }

function multiplier(value: number) {
  return `×${Math.round(value * 100) / 100}`
}

export function speedBand(speed: number) {
  if (speed === 1) return 'fast'
  if (speed === 0.5) return 'medium'
  if (speed === 0.25) return 'slow'
  return null
}

export function seatFactorEntries(
  strategy: string | null | undefined,
  factors: RouteSeatFactors | null | undefined,
  effectiveWeight?: number | null,
): SeatFactorEntry[] {
  if (!factors || (strategy !== 'fastest' && strategy !== 'smart')) return []
  const firstOutput: SeatFactorEntry = { key: 'firstOutput', value: factors.first_output_ms == null ? null : `${factors.first_output_ms} ms` }
  if (strategy === 'fastest') return [firstOutput, { key: 'speed', value: multiplier(factors.speed) }]
  const entries: SeatFactorEntry[] = [
    firstOutput,
    { key: 'health', value: multiplier(factors.health) },
    { key: 'speed', value: multiplier(factors.speed) },
    { key: 'price', value: multiplier(factors.price) },
    { key: 'quota', value: multiplier(factors.quota) },
  ]
  if (effectiveWeight != null) entries.push({ key: 'weight', value: String(Math.round(effectiveWeight * 100) / 100) })
  return entries
}
