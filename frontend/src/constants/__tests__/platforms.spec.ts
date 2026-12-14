import { afterEach, describe, expect, it } from 'vitest'
import { computed } from 'vue'
import { CONCRETE_PLATFORM_OPTIONS, GROUP_PLATFORM_OPTIONS, ACCOUNT_PLATFORM_OPTIONS, isAssetPlatform } from '@/constants/platforms'
import {
  BUILTIN_PLATFORM_CATALOG,
  compositePrecedencePlatformIds,
  listPlatformIds,
  platformDisplayName,
  resetPlatformCatalog,
  setPlatformCatalog
} from '@/constants/platformCatalog'
import { platformLabel } from '@/utils/platformColors'
import { normalizePlatformQuotasMap, sanitizePlatformQuotasMap } from '@/api/admin/settings'
import { platformQuotaPlatforms } from '@/api/admin/users'

// 改为读取平台清单之前的平台字面量，加上之后内置登记的 Command Code。
const concretePlatforms = [
  'anthropic',
  'openai',
  'gemini',
  'antigravity',
  'grok',
  'kimi',
  'zhipu',
  'deepseek',
  'minimax',
  'opencode_go',
  'typesafe',
  'command_code',
  'cline',
  'ollama_cloud'
]
const assetPlatforms = ['tripo', 'meshy']
const accountPlatforms = [...concretePlatforms, ...assetPlatforms]

describe('platform option catalogs', () => {
  it('lists asset providers as accounts and groups without exposing them to LLM routing', () => {
    expect(ACCOUNT_PLATFORM_OPTIONS.map(option => option.value)).toEqual(accountPlatforms)
    expect(GROUP_PLATFORM_OPTIONS.filter(option => isAssetPlatform(option.value)).map(option => option.value)).toEqual(assetPlatforms)
    expect(CONCRETE_PLATFORM_OPTIONS.some(option => isAssetPlatform(option.value))).toBe(false)
    expect(platformQuotaPlatforms().some(platform => isAssetPlatform(platform))).toBe(false)
  })
  it('exposes every concrete account platform', () => {
    expect(CONCRETE_PLATFORM_OPTIONS.map((option) => option.value)).toEqual(concretePlatforms)
  })

  it('adds composite for group-backed filters', () => {
    expect(GROUP_PLATFORM_OPTIONS.map((option) => option.value)).toEqual([
      ...concretePlatforms,
      ...assetPlatforms,
      'composite'
    ])
  })
})

describe('platform catalog with a newly registered platform', () => {
  const withNewProvider = {
    platforms: [
      ...BUILTIN_PLATFORM_CATALOG.platforms,
      { id: 'acme_router', display_name: 'Acme Router', gateway: 'openai', cn_provider: false }
    ],
    composite_precedence: [...BUILTIN_PLATFORM_CATALOG.composite_precedence, 'acme_router']
  }

  afterEach(() => {
    resetPlatformCatalog()
  })

  it('keeps the built-in catalog equal to the legacy literals', () => {
    expect(listPlatformIds()).toEqual(accountPlatforms)
    expect(compositePrecedencePlatformIds()).toEqual([
      'anthropic', 'gemini', 'openai', 'antigravity', 'grok',
      'kimi', 'zhipu', 'deepseek', 'minimax', 'opencode_go', 'typesafe', 'command_code', 'cline', 'ollama_cloud'
    ])
    expect(CONCRETE_PLATFORM_OPTIONS.map((option) => option.label)).toEqual([
      'Anthropic', 'OpenAI', 'Gemini', 'Antigravity', 'Grok',
      'Kimi', 'Zhipu GLM', 'DeepSeek', 'MiniMax', 'OpenCode', 'TypeSafe / Jev', 'Command Code', 'Cline', 'Ollama Cloud'
    ])
    expect(platformLabel('zhipu')).toBe('Zhipu GLM')
    expect(platformLabel('composite')).toBe('Composite')
    expect(platformLabel('tripo')).toBe('Tripo')
    expect(platformLabel('meshy')).toBe('Meshy')
    expect(platformLabel('')).toBe('API')
  })

  it('adds newly registered platforms to options, labels and quota lists reactively', () => {
    const optionValues = computed(() => CONCRETE_PLATFORM_OPTIONS.map((option) => option.value))
    expect(optionValues.value).not.toContain('acme_router')

    setPlatformCatalog(withNewProvider)

    expect(optionValues.value).toEqual([...concretePlatforms, 'acme_router'])
    expect(GROUP_PLATFORM_OPTIONS.map((option) => option.value)).toEqual([
      ...accountPlatforms,
      'acme_router',
      'composite'
    ])
    expect(ACCOUNT_PLATFORM_OPTIONS.map((option) => option.value)).toEqual([...accountPlatforms, 'acme_router'])
    expect(platformLabel('acme_router')).toBe('Acme Router')
    expect(platformDisplayName('acme_router')).toBe('Acme Router')
    expect(platformLabel('unregistered')).toBe('unregistered')
    expect(platformQuotaPlatforms()).toContain('acme_router')
    expect(Object.keys(normalizePlatformQuotasMap())).toEqual([...concretePlatforms, 'acme_router'])
    expect(sanitizePlatformQuotasMap({ acme_router: { daily: 5, weekly: -1, monthly: null } }).acme_router).toEqual({
      daily: 5,
      weekly: null,
      monthly: null
    })
  })

  it('restores the built-in catalog on reset', () => {
    setPlatformCatalog(withNewProvider)
    resetPlatformCatalog()
    expect(CONCRETE_PLATFORM_OPTIONS.map((option) => option.value)).toEqual(concretePlatforms)
    expect(ACCOUNT_PLATFORM_OPTIONS.map((option) => option.value)).toEqual(accountPlatforms)
  })

  it('does not submit asset wallet providers as LLM quota platforms', () => {
    const input = {
      tripo: { daily: 5, weekly: null, monthly: null },
      meshy: { daily: 5, weekly: null, monthly: null },
      legacy_router: { daily: 2, weekly: null, monthly: null }
    }
    for (const quotas of [normalizePlatformQuotasMap(input), sanitizePlatformQuotasMap(input)]) {
      expect(quotas).not.toHaveProperty('tripo')
      expect(quotas).not.toHaveProperty('meshy')
      expect(quotas.legacy_router?.daily).toBe(2)
    }
  })
})
