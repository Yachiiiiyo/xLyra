import {
  Activity,
  BadgeDollarSign,
  Cable,
  ChartColumn,
  Cloud,
  Smartphone,
  ChartNoAxesCombined,
  DatabaseBackup,
  DatabaseZap,
  KeyRound,
  Route,
  Settings,
  ShieldCheck,
  ShieldEllipsis,
  Sparkles,
  Split,
  Puzzle,
  Waypoints,
  type LucideIcon,
} from 'lucide-react'

export type AppNavItem = {
  to: string
  label: string
  icon: LucideIcon
  description: string
  desktopOnly?: boolean
  children?: AppNavItem[]
}

export type AppNavSection = {
  key: string
  label: string
  items: AppNavItem[]
}

type TFunction = (key: string) => string

/** Feature gates for nav entries; the /agent entry hides only when the built-in agent is absent. */
export type NavFeatures = {
  agent?: boolean
}

/** 设置页及其子页不可隐藏，防止把用户自己锁在外面 */
const unhideableNavPrefix = '/settings'

export function isNavItemHideable(to: string): boolean {
  return !to.startsWith(unhideableNavPrefix)
}

/** 按隐藏列表过滤导航分组：某分组过滤后无 item 则整组去掉 */
export function filterHiddenNavSections(sections: AppNavSection[], hidden: readonly string[]): AppNavSection[] {
  if (!hidden.length) return sections
  const hiddenSet = new Set(hidden)
  const filterItem = (item: AppNavItem): AppNavItem | null => {
    if (hiddenSet.has(item.to)) return null
    if (item.children?.length) {
      return { ...item, children: item.children.filter((child) => !hiddenSet.has(child.to)) }
    }
    return item
  }
  return sections
    .map((section) => ({ ...section, items: section.items.map(filterItem).filter((item): item is AppNavItem => item !== null) }))
    .filter((section) => section.items.length > 0)
}

export function getAppNavSections(t: TFunction, features: NavFeatures = {}): AppNavSection[] {
  const showAgent = features.agent ?? true
  return [
    {
      key: 'workspace',
      label: t('nav.workspace'),
      items: [
        ...(showAgent ? [{
          to: '/agent',
          label: t('nav.agent'),
          icon: Sparkles,
          description: 'Run an agent session with tools, approvals and live events.',
        }] : []),
      ],
    },
    {
      key: 'overview',
      label: t('nav.overview'),
      items: [
        {
          to: '/dashboard',
          label: t('nav.dashboard'),
          icon: ChartNoAxesCombined,
          description: 'Global health, alerts, throughput and spend at a glance.',
        },
        {
          to: '/analytics',
          label: t('nav.analytics'),
          icon: ChartColumn,
          description: 'Analyze usage, cost and performance trends with filters.',
        },
        {
          to: '/traffic-flow',
          label: t('nav.trafficFlow'),
          icon: Waypoints,
          description: 'Monitor live request movement across gateway routes.',
          desktopOnly: true,
        },
      ],
    },
    {
      key: 'resources',
      label: t('nav.resources'),
      items: [
        {
          to: '/sites',
          label: t('nav.sites'),
          icon: Cable,
          description: 'Manage upstream stations, credentials and probe results.',
        },
        {
          to: '/oauth',
          label: t('nav.oauth'),
          icon: ShieldCheck,
          description: 'Connect official Codex accounts and inspect synced identity data.',
        },
        {
          to: '/models',
          label: t('nav.models'),
          icon: DatabaseZap,
          description: 'Normalize aliases and inspect canonical model coverage.',
        },
        {
          to: '/route-groups',
          label: t('nav.routeGroups'),
          icon: Split,
          description: 'Combine models and sites behind one model name.',
        },
        {
          to: '/api-keys',
          label: t('nav.apiKeys'),
          icon: KeyRound,
          description: 'Manage downstream gateway keys and model access.',
        }
      ],
    },
    {
      key: 'operations',
      label: t('nav.operations'),
      items: [
        {
          to: '/routes',
          label: t('nav.routes'),
          icon: Route,
          description: 'Define scoring, failover and routing policy behavior.',
        },
        {
          to: '/requests',
          label: t('nav.requests'),
          icon: Activity,
          description: 'Trace request execution, retries and route explanations.',
        },
        {
          to: '/audit',
          label: t('nav.audit'),
          icon: ShieldEllipsis,
          description: 'Admin operation audit logs.',
        },
        {
          to: '/settings',
          label: t('nav.settings'),
          icon: Settings,
          description: 'Runtime defaults, environment details and admin controls.',
          children: [
            {
              to: '/settings/global',
              label: t('nav.globalSettings'),
              icon: Settings,
              description: 'Global gateway configuration and defaults.',
            },
            {
              to: '/settings/models-price',
              label: t('nav.modelsPrice'),
              icon: BadgeDollarSign,
              description: 'Review and maintain upstream model prices.',
            },
            {
              to: '/settings/backup',
              label: t('nav.backup'),
              icon: DatabaseBackup,
              description: 'Export and restore encrypted system backups.',
            },
          ],
        },
      ],
    },
    {
      key: 'system',
      label: t('nav.system'),
      items: [
        {
          to: '/system/xlyra-cloud',
          label: t('nav.xlyraCloud'),
          icon: Cloud,
          description: 'Connect this instance to an xLyra Cloud account.',
        },
        {
          to: '/system/devices',
          label: t('nav.devices'),
          icon: Smartphone,
          description: 'Pair phones with the xLyra app and revoke paired devices.',
        },
        {
          to: '/system/plugins',
          label: t('nav.developer'),
          icon: Puzzle,
          description: 'Sandboxed gateway extensions: built-in hooks plus uploaded .xlp packages.',
        },
      ],
    },
  ]
}

type RedirectTarget = {
  pathname: string
  search?: string
  hash?: string
}

export function buildRedirectSearch(target: RedirectTarget) {
  const redirect = `${target.pathname}${target.search ?? ''}${target.hash ?? ''}`
  return new URLSearchParams({ redirect }).toString()
}

export function resolveAuthRedirectTarget(search: string, fallback = '/dashboard') {
  const redirect = new URLSearchParams(search).get('redirect')

  if (!redirect || !redirect.startsWith('/') || redirect.startsWith('//')) {
    return fallback
  }

  if (redirect === '/login' || redirect === '/register') {
    return fallback
  }

  return redirect
}
