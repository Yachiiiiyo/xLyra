import { lazy, Suspense, type ComponentType, type ReactNode } from 'react'
import { createBrowserRouter, Navigate } from 'react-router-dom'
import { ProtectedLayout } from '@/app/protected-layout'
import { PublicOnlyRoute } from '@/components/auth/auth-guard'
import { LoginPage } from '@/routes/login'
import { RegisterPage } from '@/routes/register'
import { HomeRedirect } from '@/app/home-redirect'
import { prefetchAgentWorkspace } from '@/features/agent/lib/agent-queries'
import { queryClient } from '@/lib/query-client'

function lazyNamed<T extends ComponentType>(
  loader: () => Promise<Record<string, T>>,
  exportName: string,
) {
  return lazy(async () => {
    const mod = await loader()
    return { default: mod[exportName] }
  })
}

const APIKeysPage = lazyNamed(() => import('@/routes/api-keys'), 'APIKeysPage')
const AnalyticsPage = lazyNamed(() => import('@/routes/analytics'), 'AnalyticsPage')
const AgentPage = lazyNamed(() => import('@/routes/agent'), 'AgentPage')
const AuditLogsPage = lazyNamed(() => import('@/routes/audit-logs-page'), 'AuditLogsPage')
const AppearanceSettingsPage = lazyNamed(() => import('@/routes/settings/global/appearance-settings-page'), 'AppearanceSettingsPage')
const BackupSettingsPage = lazyNamed(() => import('@/routes/settings/backup-settings-page'), 'BackupSettingsPage')
const XlyraCloudSettingsPage = lazyNamed(() => import('@/routes/system/xlyra-cloud-settings-page'), 'XlyraCloudSettingsPage')
const PluginsSettingsPage = lazyNamed(() => import('@/routes/system/plugins-settings-page'), 'PluginsSettingsPage')
const dashboardModule = import('@/routes/dashboard')
const DashboardPage = lazyNamed(() => dashboardModule, 'DashboardPage')
const DevicesSettingsPage = lazyNamed(() => import('@/routes/system/paired-devices-page'), 'DevicesSettingsPage')
const GeneralSettingsPage = lazyNamed(() => import('@/routes/settings/global/general-settings-page'), 'GeneralSettingsPage')
const GlobalConfigPage = lazyNamed(() => import('@/routes/settings/global-config-page'), 'GlobalConfigPage')
const ModelsPage = lazyNamed(() => import('@/routes/models'), 'ModelsPage')
const ModelsPriceSettingsPage = lazyNamed(() => import('@/routes/settings/models-price-settings-page'), 'ModelsPriceSettingsPage')
const SystemProxySettingsPage = lazyNamed(() => import('@/routes/settings/global/system-proxy-settings-page'), 'SystemProxySettingsPage')
const NotFoundPage = lazyNamed(() => import('@/routes/not-found'), 'NotFoundPage')
const OAuthPage = lazyNamed(() => import('@/routes/oauth'), 'OAuthPage')
const PortalPage = lazyNamed(() => import('@/routes/portal'), 'PortalPage')
const PortalSettingsPage = lazyNamed(() => import('@/routes/settings/global/portal-settings-page'), 'PortalSettingsPage')
const ProfileSettingsPage = lazyNamed(() => import('@/routes/settings/global/profile-settings-page'), 'ProfileSettingsPage')
const RateLimitSettingsPage = lazyNamed(() => import('@/routes/settings/global/rate-limit-settings-page'), 'RateLimitSettingsPage')
const RequestsPage = lazyNamed(() => import('@/routes/requests'), 'RequestsPage')
const RouteGroupsPage = lazyNamed(() => import('@/routes/route-groups'), 'RouteGroupsPage')
const RoutesPage = lazyNamed(() => import('@/routes/routing'), 'RoutesPage')
const SiteGroupsSettingsPage = lazyNamed(() => import('@/routes/settings/global/site-groups-settings-page'), 'SiteGroupsSettingsPage')
const SitesPage = lazyNamed(() => import('@/routes/sites'), 'SitesPage')
const TrafficFlowPage = lazyNamed(() => import('@/routes/traffic-flow'), 'TrafficFlowPage')

function lazyElement(element: ReactNode) {
  return (
    <Suspense
      fallback={
        <div className="flex h-full min-h-[280px] items-center justify-center text-body text-label-2">
          Loading...
        </div>
      }
    >
      {element}
    </Suspense>
  )
}

function quietElement(element: ReactNode) {
  return <Suspense fallback={null}>{element}</Suspense>
}

export const appRouter = createBrowserRouter([
  {
    path: '/',
    element: <ProtectedLayout />,
    children: [
      { index: true, element: <HomeRedirect /> },
      {
        path: 'agent',
        element: lazyElement(<AgentPage />),
        loader: () => {
          prefetchAgentWorkspace(queryClient)
          return null
        },
      },
      { path: 'dashboard', element: quietElement(<DashboardPage />) },
      { path: 'analytics', element: lazyElement(<AnalyticsPage />) },
      { path: 'sites', element: lazyElement(<SitesPage />) },
      { path: 'models', element: lazyElement(<ModelsPage />) },
      { path: 'oauth', element: lazyElement(<OAuthPage />) },
      { path: 'api-keys', element: lazyElement(<APIKeysPage />) },
      { path: 'route-groups', element: lazyElement(<RouteGroupsPage />) },
      { path: 'routes', element: lazyElement(<RoutesPage />) },
      { path: 'requests', element: lazyElement(<RequestsPage />) },
      { path: 'audit', element: lazyElement(<AuditLogsPage />) },
      {
        path: 'settings',
        children: [
          { index: true, element: <Navigate to="/settings/global" replace /> },
          {
            path: 'global',
            element: lazyElement(<GlobalConfigPage />),
            children: [
              { index: true, element: <Navigate to="/settings/global/general" replace /> },
              { path: 'profile', element: lazyElement(<ProfileSettingsPage />) },
              { path: 'general', element: lazyElement(<GeneralSettingsPage />) },
              { path: 'appearance', element: lazyElement(<AppearanceSettingsPage />) },
              { path: 'system-proxy', element: lazyElement(<SystemProxySettingsPage />) },
              { path: 'rate-limit', element: lazyElement(<RateLimitSettingsPage />) },
              { path: 'site-groups', element: lazyElement(<SiteGroupsSettingsPage />) },
              { path: 'portal', element: lazyElement(<PortalSettingsPage />) },
            ],
          },
          { path: 'agent', element: <Navigate to="/agent" replace /> },
          { path: 'models-price', element: lazyElement(<ModelsPriceSettingsPage />) },
          { path: 'backup', element: lazyElement(<BackupSettingsPage />) },
        ],
      },
      {
        path: 'system',
        children: [
          { index: true, element: <Navigate to="/system/xlyra-cloud" replace /> },
          { path: 'xlyra-cloud', element: lazyElement(<XlyraCloudSettingsPage />) },
          { path: 'devices', element: lazyElement(<DevicesSettingsPage />) },
          { path: 'plugins', element: lazyElement(<PluginsSettingsPage />) },
        ],
      },
    ],
  },
  {
    path: '/traffic-flow',
    element: lazyElement(<TrafficFlowPage />),
  },
  {
    path: '/login',
    element: (
      <PublicOnlyRoute mode="login">
        <LoginPage />
      </PublicOnlyRoute>
    ),
  },
  {
    path: '/register',
    element: (
      <PublicOnlyRoute mode="register">
        <RegisterPage />
      </PublicOnlyRoute>
    ),
  },
  {
    path: '/portal',
    element: lazyElement(<PortalPage />),
  },
  // 404 兜底：顶层路由，不套 ProtectedLayout / AppShell，全屏独立展示
  {
    path: '*',
    element: lazyElement(<NotFoundPage />),
  },
])
