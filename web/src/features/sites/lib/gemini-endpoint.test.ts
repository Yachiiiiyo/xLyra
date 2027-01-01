import { describe, expect, it } from 'vitest'
import {
  geminiBaseURLHasProjectPath,
  geminiCredentialsHaveProjectId,
  geminiDefaultAPIVersion,
  geminiDefaultBaseURL,
  geminiGenerateEndpointPreview,
  isGeminiDefaultOfficialBaseURL,
  isGoogleVertexCandidateModel,
  normalizeGeminiPlatform,
} from '@/features/sites/lib/gemini-endpoint'

describe('gemini endpoint helpers', () => {
  it('normalizes platforms and defaults', () => {
    expect(normalizeGeminiPlatform(undefined)).toBe('ai_studio')
    expect(normalizeGeminiPlatform('VERTEX_EXPRESS')).toBe('vertex_express')
    expect(normalizeGeminiPlatform('vertex_ai')).toBe('vertex_ai')
    expect(geminiDefaultAPIVersion('ai_studio')).toBe('v1beta')
    expect(geminiDefaultAPIVersion('vertex_express')).toBe('v1')
    expect(geminiDefaultAPIVersion('vertex_ai')).toBe('v1')
    expect(geminiDefaultBaseURL('ai_studio')).toBe('https://generativelanguage.googleapis.com')
    expect(geminiDefaultBaseURL('vertex_express')).toBe('https://aiplatform.googleapis.com')
    expect(geminiDefaultBaseURL('vertex_ai', 'global')).toBe('https://aiplatform.googleapis.com')
    expect(geminiDefaultBaseURL('vertex_ai', 'us-central1')).toBe('https://us-central1-aiplatform.googleapis.com')
  })

  it('detects official default urls and project paths', () => {
    expect(isGeminiDefaultOfficialBaseURL('', 'ai_studio')).toBe(true)
    expect(isGeminiDefaultOfficialBaseURL('https://generativelanguage.googleapis.com/', 'ai_studio')).toBe(true)
    expect(isGeminiDefaultOfficialBaseURL('https://aiplatform.googleapis.com', 'vertex_express')).toBe(true)
    expect(isGeminiDefaultOfficialBaseURL('https://us-central1-aiplatform.googleapis.com', 'vertex_ai', 'us-central1')).toBe(true)
    expect(isGeminiDefaultOfficialBaseURL('https://proxy.example.com', 'vertex_express')).toBe(false)
    expect(geminiBaseURLHasProjectPath('https://proxy.example.com/v1/projects/test-project/locations/global')).toBe(true)
    expect(geminiBaseURLHasProjectPath('https://aiplatform.googleapis.com/v1/publishers/google')).toBe(false)
  })

  it('detects service account project_id in credentials', () => {
    expect(geminiCredentialsHaveProjectId([{ apiKey: 'sk-test-key' }])).toBe(false)
    expect(geminiCredentialsHaveProjectId([{ apiKey: JSON.stringify({ type: 'service_account', project_id: 'test-project' }) }])).toBe(true)
    expect(geminiCredentialsHaveProjectId([{ apiKey: JSON.stringify({ type: 'authorized_user', project_id: 'test-project' }) }])).toBe(false)
  })

  it('builds generate endpoint previews for all platforms and custom prefixes', () => {
    expect(geminiGenerateEndpointPreview({ platform: 'ai_studio' })).toBe(
      'https://generativelanguage.googleapis.com/v1beta/models/{model}:generateContent',
    )
    expect(geminiGenerateEndpointPreview({ platform: 'vertex_express' })).toBe(
      'https://aiplatform.googleapis.com/v1/publishers/google/models/{model}:generateContent',
    )
    expect(geminiGenerateEndpointPreview({
      platform: 'vertex_express',
      baseUrl: 'https://proxy.example.com/v1/publishers/google/',
    })).toBe(
      'https://proxy.example.com/v1/publishers/google/models/{model}:generateContent',
    )
    expect(geminiGenerateEndpointPreview({
      platform: 'vertex_ai',
      projectId: 'test-project',
      location: 'europe-west4',
    })).toBe(
      'https://europe-west4-aiplatform.googleapis.com/v1/projects/test-project/locations/europe-west4/publishers/google/models/{model}:generateContent',
    )
    expect(geminiGenerateEndpointPreview({
      platform: 'vertex_ai',
      baseUrl: 'https://proxy.example.com/v1/projects/test-project/locations/global/publishers/google',
    })).toBe(
      'https://proxy.example.com/v1/projects/test-project/locations/global/publishers/google/models/{model}:generateContent',
    )
  })

  it('filters vertex candidate models consistently', () => {
    expect(isGoogleVertexCandidateModel('gemini-4-hydrogen', 'chat')).toBe(true)
    expect(isGoogleVertexCandidateModel('gemini-3-pro-image', 'image')).toBe(true)
    expect(isGoogleVertexCandidateModel('gemini-2.5-flash', '')).toBe(true)
    expect(isGoogleVertexCandidateModel('gemini-3.1-flash-live-preview', 'chat')).toBe(false)
    expect(isGoogleVertexCandidateModel('gemini-2.5-flash-tts', 'audio')).toBe(false)
    expect(isGoogleVertexCandidateModel('gemini-flash-latest', 'chat')).toBe(false)
    expect(isGoogleVertexCandidateModel('gemini-2.0-flash', 'chat')).toBe(false)
    expect(isGoogleVertexCandidateModel('gemma-3-27b-it', 'chat')).toBe(false)
  })
})
