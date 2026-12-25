import { APIError } from '@/lib/http'

const ROUTE_GROUP_ERROR_CODES = new Set(['route_group_invalid', 'route_group_name_taken', 'route_group_alias_conflict'])

export function routeGroupErrorMessage(error: Error, t: (key: string) => string) {
  if (error instanceof APIError && error.code && ROUTE_GROUP_ERROR_CODES.has(error.code)) {
    return t(`groups.errors.${error.code}`)
  }
  return error.message
}
