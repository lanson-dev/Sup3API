import { reactive, watchSyncEffect } from 'vue'
import type { AccountPlatform, GroupPlatform } from '@/types'
import { listPlatforms } from './platformCatalog'

// type 别名（而非 interface）以便赋给 Select 组件的 Record<string, unknown>[] 选项类型。
export type PlatformOption<T extends string = string> = {
  value: T
  label: string
}

/**
 * Concrete upstream platforms supported by LLM request routing.
 * Derived from the platform catalog (backend platform list, see platformCatalog.ts),
 * so newly registered providers show up in every selector without frontend
 * changes. Reactive so that tests replacing the catalog see the update.
 */
export const CONCRETE_PLATFORM_OPTIONS: PlatformOption<AccountPlatform>[] = reactive([])

/** Platforms that can own a group. */
export const GROUP_PLATFORM_OPTIONS: PlatformOption<GroupPlatform>[] = reactive([])

/** Asset accounts share account management, not LLM group routing. */
export const ACCOUNT_PLATFORM_OPTIONS: PlatformOption<AccountPlatform>[] = reactive([])

export const isAssetPlatform = (platform?: string): platform is 'tripo' | 'meshy' => platform === 'tripo' || platform === 'meshy'

watchSyncEffect(() => {
  const platforms = listPlatforms()
  const concrete = platforms.filter(spec => spec.gateway !== 'asset').map(spec => ({ value: spec.id, label: spec.display_name }))
  const accounts = platforms.map(spec => ({ value: spec.id, label: spec.display_name }))
  CONCRETE_PLATFORM_OPTIONS.splice(0, CONCRETE_PLATFORM_OPTIONS.length, ...concrete)
  ACCOUNT_PLATFORM_OPTIONS.splice(0, ACCOUNT_PLATFORM_OPTIONS.length, ...accounts)
  GROUP_PLATFORM_OPTIONS.splice(0, GROUP_PLATFORM_OPTIONS.length, ...accounts, {
    value: 'composite',
    label: 'Composite'
  })
})
