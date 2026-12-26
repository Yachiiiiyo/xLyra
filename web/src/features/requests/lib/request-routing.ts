import type { RouteSeatFactors } from '@/features/routes/api/route-groups'

function record(value: unknown): Record<string, unknown> | null {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : null
}

function text(value: unknown) {
  return typeof value === 'string' && value ? value : null
}

function seatFactors(value: unknown): RouteSeatFactors | null {
  const factors = record(value)
  if (!factors) return null
  const { health, speed, price, quota, first_output_ms: firstOutput } = factors
  if (typeof health !== 'number' || typeof speed !== 'number' || typeof price !== 'number' || typeof quota !== 'number') return null
  return { health, speed, price, quota, first_output_ms: typeof firstOutput === 'number' ? firstOutput : null }
}

export function requestRouting(metadata: Record<string, unknown> | undefined) {
  const affinity = record(metadata?.route_affinity)
  const group = record(metadata?.route_group)
  const reason = text(affinity?.reason)
  return {
    affinity: reason ? { applied: affinity?.applied === true, reason } : null,
    ruleId: text(group?.rule_id),
    strategy: text(group?.strategy),
    factors: seatFactors(group?.factors),
    effectiveWeight: typeof group?.effective_weight === 'number' ? group.effective_weight : null,
  }
}
