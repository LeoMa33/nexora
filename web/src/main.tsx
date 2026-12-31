import '@fontsource/barlow/latin-400.css'
import type { Service } from './api/client'
import { isTool } from './lib/infra'
import '@fontsource/barlow/latin-500.css'
import '@fontsource/barlow/latin-600.css'
import '@fontsource/barlow-semi-condensed/latin-500.css'
import '@fontsource/barlow-semi-condensed/latin-600.css'
import '@fontsource/overpass-mono/latin-400.css'
import './styles.css'
import { QueryClient, QueryClientProvider, useQuery, useQueryClient } from '@tanstack/react-query'
import { createRootRoute, createRoute, createRouter, Navigate, RouterProvider } from '@tanstack/react-router'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { ApiError, api, messageOf, unwrap } from './api/client'
import { Access } from './pages/Access'
import { Account } from './pages/Account'
import { Alerts } from './pages/Alerts'
import { Orchestrators, Servers } from './pages/Cluster'
import { Domains } from './pages/Domains'
import { type DeskView, isDeskView, KubeDesk } from './pages/desk'
import { Editor } from './pages/Editor'
import { Login, Setup } from './pages/Gate'
import { History } from './pages/History'
import { Import } from './pages/Import'
import { Infra } from './pages/Infra'
import { Logs } from './pages/Logs'
import { Networks, Services, Stacks } from './pages/lists'
import { Registries } from './pages/Registries'
import { Requests } from './pages/Requests'
import { Secrets } from './pages/Secrets'
import { Security } from './pages/Security'
import { Storage } from './pages/Storage'
import { Tasks } from './pages/Tasks'
import { Shell } from './Shell'
import { Page } from './ui/parts'

const text = (v: unknown) => (typeof v === 'string' && v ? v : undefined)

const root = createRootRoute({ notFoundComponent: () => <Navigate to="/" /> })
const app = createRoute({ getParentRoute: () => root, id: 'app', component: Shell })
const page = <P extends string>(path: P, component: () => React.ReactNode) =>
  createRoute({ getParentRoute: () => app, path, component })
const infra = createRoute({
  getParentRoute: () => app,
  path: '/',
  component: Infra,
  validateSearch: (
    s: Record<string, unknown>,
  ): {
    service?: string
    part?: string
    link?: string
    request?: string
    stack?: string
    tool?: Service['orchestrator']
    alone?: boolean
    network?: string
  } => ({
    service: text(s.service),
    part: text(s.part),
    link: text(s.link),
    request: text(s.request),
    stack: text(s.stack),
    alone: (s.alone === true && !!s.stack) || undefined,
    tool: isTool(s.tool) ? s.tool : undefined,
    network: text(s.network),
  }),
})
const logs = createRoute({
  getParentRoute: () => app,
  path: '/logs',
  component: Logs,
  validateSearch: (s: Record<string, unknown>): { service?: string } => ({ service: text(s.service) }),
})
const requests = createRoute({
  getParentRoute: () => app,
  path: '/requetes',
  component: Requests,
  validateSearch: (s: Record<string, unknown>): { id?: string; service?: string } => ({
    id: text(s.id),
    service: text(s.service),
  }),
})
const service = createRoute({
  getParentRoute: () => app,
  path: '/service',
  component: Editor,
  validateSearch: (s: Record<string, unknown>): { id?: string; stack?: string; kube?: boolean } => ({
    id: text(s.id),
    stack: text(s.stack),
    kube: s.kube === true || undefined,
  }),
})
const domains = createRoute({
  getParentRoute: () => app,
  path: '/domaines',
  component: Domains,
  validateSearch: (s: Record<string, unknown>): { service?: string } => ({ service: text(s.service) }),
})
const desk = createRoute({
  getParentRoute: () => app,
  path: '/kubernetes',
  component: KubeDesk,
  validateSearch: (s: Record<string, unknown>): { vue?: DeskView; objet?: string } => ({
    vue: isDeskView(s.vue) ? s.vue : undefined,
    objet: text(s.objet),
  }),
})
const importing = createRoute({
  getParentRoute: () => app,
  path: '/import',
  component: Import,
  validateSearch: (s: Record<string, unknown>): { stack?: string } => ({ stack: text(s.stack) }),
})
/** Une page qui échoue laisse le menu utilisable. */
const Broken = ({ reset }: { reset: () => void }) => (
  <Page title="Cette page n’a pas pu s’afficher" intro="Vos services ne sont pas touchés, ils tournent sans Nexora.">
    <span className="acts">
      <button type="button" className="btn main" onClick={reset}>
        Réessayer
      </button>
    </span>
  </Page>
)
const router = createRouter({
  defaultErrorComponent: Broken,
  routeTree: root.addChildren([
    app.addChildren([
      infra,
      logs,
      requests,
      service,
      importing,
      domains,
      desk,
      page('/historique', History),
      page('/services', Services),
      page('/stacks', Stacks),
      page('/taches', Tasks),
      page('/reseaux', Networks),
      page('/stockage', Storage),
      page('/secrets', Secrets),
      page('/orchestrateurs', Orchestrators),
      page('/serveurs', Servers),
      page('/acces', Access),
      page('/securite', Security),
      page('/registres', Registries),
      page('/alertes', Alerts),
      page('/connexion', Account),
    ]),
  ]),
})
declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}

const queries = new QueryClient({
  defaultOptions: {
    queries: {
      retry: (n, e) => n < 2 && !(e instanceof ApiError && e.status >= 400 && e.status < 500),
      refetchOnWindowFocus: false,
    },
  },
})

function Entry() {
  const client = useQueryClient()
  const session = useQuery({
    queryKey: ['session'],
    queryFn: () => unwrap(api.GET('/api/session')),
    refetchInterval: (q) => (q.state.status === 'error' ? 3000 : false),
  })
  const enter = () => client.invalidateQueries({ queryKey: ['session'] })
  if (!session.data) return <p className="empty">{session.isError ? messageOf(session.error) : ''}</p>
  if (session.data.state === 'setup') return <Setup onDone={enter} />
  if (session.data.state === 'login') return <Login passkey={session.data.passkey} onDone={enter} />
  return <RouterProvider router={router} />
}

const el = document.getElementById('root')
if (el)
  createRoot(el).render(
    <StrictMode>
      <QueryClientProvider client={queries}>
        <Entry />
      </QueryClientProvider>
    </StrictMode>,
  )
