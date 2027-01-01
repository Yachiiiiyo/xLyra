import type { GeminiPlatform } from '@/features/sites/api/sites'

export const GEMINI_PLATFORMS: GeminiPlatform[] = [
  'ai_studio',
  'vertex_express',
  'vertex_ai',
]

export const GEMINI_AI_STUDIO_DEFAULT_BASE_URL = 'https://generativelanguage.googleapis.com'
export const GEMINI_VERTEX_GLOBAL_DEFAULT_BASE_URL = 'https://aiplatform.googleapis.com'
export const GEMINI_AI_STUDIO_DEFAULT_API_VERSION = 'v1beta'
export const GEMINI_VERTEX_DEFAULT_API_VERSION = 'v1'
export const GEMINI_VERTEX_DEFAULT_LOCATION = 'global'

const LOCATION_PATTERN = /^[a-z0-9][a-z0-9-]{0,63}$/

export function normalizeGeminiPlatform(value?: string): GeminiPlatform {
  const normalized = (value ?? '').trim().toLowerCase()
  if (normalized === 'vertex_express' || normalized === 'vertex_ai') {
    return normalized
  }
  return 'ai_studio'
}

export function geminiDefaultAPIVersion(platform: GeminiPlatform): string {
  return platform === 'ai_studio'
    ? GEMINI_AI_STUDIO_DEFAULT_API_VERSION
    : GEMINI_VERTEX_DEFAULT_API_VERSION
}

export function geminiAPIVersionOptions(platform: GeminiPlatform): string[] {
  return platform === 'ai_studio'
    ? ['v1beta', 'v1']
    : ['v1', 'v1beta1']
}

export function geminiDefaultBaseURL(platform: GeminiPlatform, location?: string): string {
  if (platform === 'vertex_express') {
    return GEMINI_VERTEX_GLOBAL_DEFAULT_BASE_URL
  }
  if (platform === 'vertex_ai') {
    const normalizedLocation = (location ?? '').trim().toLowerCase()
    if (!normalizedLocation || normalizedLocation === GEMINI_VERTEX_DEFAULT_LOCATION) {
      return GEMINI_VERTEX_GLOBAL_DEFAULT_BASE_URL
    }
    if (LOCATION_PATTERN.test(normalizedLocation)) {
      return `https://${normalizedLocation}-aiplatform.googleapis.com`
    }
    return GEMINI_VERTEX_GLOBAL_DEFAULT_BASE_URL
  }
  return GEMINI_AI_STUDIO_DEFAULT_BASE_URL
}

export function isGeminiDefaultOfficialBaseURL(
  baseUrl: string,
  platform: GeminiPlatform,
  location?: string,
): boolean {
  const normalized = baseUrl.trim().replace(/\/+$/, '')
  if (!normalized) return true
  const expected = geminiDefaultBaseURL(platform, location).replace(/\/+$/, '')
  return normalized === expected
}

function baseURLPathSegments(raw: string): string[] {
  const trimmed = raw.trim().replace(/\/+$/, '')
  if (!trimmed) return []
  try {
    const parsed = new URL(trimmed)
    return parsed.pathname
      .split('/')
      .map((part) => part.trim())
      .filter(Boolean)
  } catch {
    return []
  }
}

function hasPathSuffix(segments: string[], suffix: string[]): boolean {
  if (segments.length < suffix.length) return false
  const offset = segments.length - suffix.length
  return suffix.every((want, index) => segments[offset + index].toLowerCase() === want.toLowerCase())
}

function isAPIVersionSuffix(segments: string[], versions: string[]): boolean {
  if (!segments.length) return false
  const last = segments[segments.length - 1].toLowerCase()
  return versions.some((version) => Boolean(version) && last === version.toLowerCase())
}

export function geminiBaseURLHasProjectPath(baseUrl: string): boolean {
  const segments = baseURLPathSegments(baseUrl)
  if (segments.length < 2) return false
  let hasProjects = false
  let hasLocationsOrPublishers = false
  for (const segment of segments) {
    if (segment === 'projects') {
      hasProjects = true
    } else if ((segment === 'locations' || segment === 'publishers') && hasProjects) {
      hasLocationsOrPublishers = true
    }
  }
  return hasProjects && hasLocationsOrPublishers
}

export function geminiCredentialsHaveProjectId(apiKeys: { apiKey: string }[]): boolean {
  for (const item of apiKeys) {
    const trimmed = item.apiKey.trim()
    if (!trimmed.startsWith('{')) continue
    try {
      const parsed = JSON.parse(trimmed) as { type?: unknown; project_id?: unknown }
      if (parsed.type && parsed.type !== 'service_account') continue
      if (typeof parsed.project_id === 'string' && parsed.project_id.trim().length > 0) {
        return true
      }
    } catch {
      continue
    }
  }
  return false
}

export function isGoogleVertexCandidateModel(modelKey: string, category?: string): boolean {
  const key = modelKey.trim().toLowerCase()
  const cat = (category ?? '').trim().toLowerCase()
  if (!key.startsWith('gemini-')) return false
  if (cat && cat !== 'chat' && cat !== 'image') return false
  for (const prefix of ['gemini-1.', 'gemini-2.0', 'gemini-2-']) {
    if (key.startsWith(prefix)) return false
  }
  for (const part of ['live', 'tts', 'translate', 'embedding', 'computer-use', 'transcribe']) {
    if (key.includes(part)) return false
  }
  for (const suffix of ['-latest', '-experimental', '-exp', '-official', '-nothinking', '-thinking']) {
    if (key.endsWith(suffix)) return false
  }
  return true
}

export function geminiGenerateEndpointPreview(opts: {
  platform: GeminiPlatform
  apiVersion?: string
  projectId?: string
  location?: string
  baseUrl?: string
  model?: string
}): string {
  const platform = normalizeGeminiPlatform(opts.platform)
  const apiVersion = (opts.apiVersion ?? '').trim().replace(/^\/+|\/+$/g, '') || geminiDefaultAPIVersion(platform)
  const location = (opts.location ?? '').trim().toLowerCase() || GEMINI_VERTEX_DEFAULT_LOCATION
  const projectId = (opts.projectId ?? '').trim() || '{project}'
  const model = (opts.model ?? '').trim().replace(/^models\//, '') || '{model}'
  const base = (opts.baseUrl ?? '').trim().replace(/\/+$/, '') || geminiDefaultBaseURL(platform, location)
  const segments = baseURLPathSegments(base)

  let suffix: string
  if (platform === 'vertex_express') {
    if (hasPathSuffix(segments, ['models'])) {
      suffix = `/${model}:generateContent`
    } else if (hasPathSuffix(segments, ['publishers', 'google'])) {
      suffix = `/models/${model}:generateContent`
    } else if (isAPIVersionSuffix(segments, [apiVersion, 'v1', 'v1beta1'])) {
      suffix = `/publishers/google/models/${model}:generateContent`
    } else {
      suffix = `/${apiVersion}/publishers/google/models/${model}:generateContent`
    }
  } else if (platform === 'vertex_ai') {
    if (hasPathSuffix(segments, ['models'])) {
      suffix = `/${model}:generateContent`
    } else if (hasPathSuffix(segments, ['publishers', 'google'])) {
      suffix = `/models/${model}:generateContent`
    } else if (hasPathSuffix(segments, ['locations', location])) {
      suffix = `/publishers/google/models/${model}:generateContent`
    } else if (isAPIVersionSuffix(segments, [apiVersion, 'v1', 'v1beta1'])) {
      suffix = `/projects/${projectId}/locations/${location}/publishers/google/models/${model}:generateContent`
    } else {
      suffix = `/${apiVersion}/projects/${projectId}/locations/${location}/publishers/google/models/${model}:generateContent`
    }
  } else {
    if (hasPathSuffix(segments, ['models'])) {
      suffix = `/${model}:generateContent`
    } else if (isAPIVersionSuffix(segments, [apiVersion, 'v1', 'v1beta', 'v1alpha'])) {
      suffix = `/models/${model}:generateContent`
    } else {
      suffix = `/${apiVersion}/models/${model}:generateContent`
    }
  }

  return `${base}${suffix}`
}
