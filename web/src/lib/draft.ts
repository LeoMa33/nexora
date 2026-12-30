import type { Service, View } from '../api/client'
import type { components } from '../api/schema'
import { bytes, plural } from './format'
import { isDatabase, isProxy, spaceOf } from './infra'

export type Draft = components['schemas']['Draft']
export type Env = Draft['env'][number]
export type Port = Draft['ports'][number]
export type Mount = Draft['mounts'][number]
export type File = Draft['secrets'][number]

/** Une ligne de formulaire garde son identité quand on en retire une autre. */
export type Row<T> = T & { k: number }
export type Form = Omit<Draft, 'env' | 'ports' | 'mounts' | 'secrets' | 'configs'> & {
  env: Row<Env>[]
  ports: Row<Port>[]
  mounts: Row<Mount>[]
  secrets: Row<File>[]
  configs: Row<File>[]
  /** Connu pour un service en place seulement. */
  privileged?: boolean
}
let last = 0
export const row = <T>(x: T): Row<T> => ({ ...x, k: ++last })
const bare = <T>({ k: _, ...x }: Row<T>) => x as unknown as T

export const emptyDraft = (stack = ''): Draft => ({
  name: '',
  stack,
  mode: 'replicated',
  replicas: 1,
  image: '',
  refresh: false,
  command: [],
  commandHidden: false,
  env: [],
  ports: [],
  mounts: [],
  networks: [],
  newNetwork: '',
  secrets: [],
  configs: [],
  limits: { cpus: 0, memoryBytes: 0 },
  fine: {
    reserved: { cpus: 0, memoryBytes: 0 },
    health: { kind: 'auto', test: [], path: '', port: 0, every: 0, wait: 0, start: 0, tries: 0, restart: true },
    user: '',
    readOnly: false,
    noNewPrivileges: false,
    dropAll: false,
    capAdd: [],
    init: false,
    relaunch: 'always',
    grace: 0,
  },
  startFirst: false,
  autoRollback: true,
  version: 0,
})

export const toForm = (d: Draft): Form => ({
  ...d,
  env: d.env.map(row),
  ports: d.ports.map(row),
  mounts: d.mounts.map(row),
  secrets: d.secrets.map(row),
  configs: d.configs.map(row),
})

/** Le formulaire tel qu'il sera envoyé, sans ses lignes vides. */
export const toDraft = ({ privileged: _, ...f }: Form): Draft => ({
  ...f,
  image: f.image.trim(),
  env: f.env.map(bare).filter((e) => e.name || e.value),
  ports: f.ports.map(bare).filter((p) => p.target > 0),
  mounts: f.mounts.map(bare).filter((m) => m.source || m.target),
  secrets: f.secrets.map(bare).filter((x) => x.name || x.value),
  configs: f.configs.map(bare).filter((x) => x.name || x.value),
})

export const inKube = (d: Pick<Draft, 'orchestrator'>) => d.orchestrator === 'kubernetes'
export const fullName = (d: Pick<Draft, 'name' | 'stack' | 'orchestrator'>) =>
  inKube(d) ? `${d.stack || 'default'}/${d.name}` : d.stack ? `${d.stack}_${d.name}` : d.name

/** Un nom que Kubernetes accepte. */
export const kubeSlug = (s: string) =>
  s
    .normalize('NFD')
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^[^a-z]+|-+$/g, '')
    .slice(0, 63)

/** Adapte un formulaire commencé à l'orchestrateur choisi. */
export function moveForm(f: Form, orchestrator: 'swarm' | 'kubernetes'): Form {
  const kube = orchestrator === 'kubernetes'
  const slug = kube ? kubeSlug : (s: string) => s
  const files = (list: Form['secrets']) => list.map((x) => ({ ...x, name: slug(x.name), key: undefined }))
  return {
    ...f,
    orchestrator,
    name: slug(f.name),
    stack: '',
    networks: [],
    newNetwork: '',
    autoRollback: !kube,
    startFirst: kube && !f.mounts.some((m) => m.type === 'volume'),
    ports: f.ports.map((p) => ({ ...p, published: 0, mode: kube ? 'cluster' : 'ingress' })),
    mounts: f.mounts.map((m) => (m.type === 'volume' ? { ...m, source: slug(m.source) } : m)),
    env: f.env.filter((e) => !e.from),
    secrets: files(f.secrets),
    configs: files(f.configs),
    fine: {
      ...f.fine,
      init: f.fine.init && !kube,
      relaunch: kube ? 'always' : f.fine.relaunch,
      user: kube && !/^\d+(:\d+)?$/.test(f.fine.user) ? '' : f.fine.user,
      health: !kube && /http|tcp/.test(f.fine.health.kind) ? emptyDraft().fine.health : f.fine.health,
    },
  }
}

/** Sépare « registre:5000/app:1.2 » en nom et version. */
export function splitImage(full: string): { repo: string; tag: string } {
  const image = full.split('@')[0] ?? ''
  const at = image.lastIndexOf(':')
  return at > image.lastIndexOf('/') ? { repo: image.slice(0, at), tag: image.slice(at + 1) } : { repo: image, tag: '' }
}

/** Découpe une commande comme le ferait un terminal, guillemets compris. */
export function splitCommand(text: string): string[] {
  const out: string[] = []
  for (const m of text.matchAll(/((?:[^\s"']+|"[^"]*"|'[^']*')+)/g))
    out.push((m[1] ?? '').replace(/"([^"]*)"|'([^']*)'/g, (_, a, b) => a ?? b ?? ''))
  return out
}
export const joinCommand = (args: string[]) =>
  args.map((a) => (/[\s"']/.test(a) || a === '' ? (a.includes('"') ? `'${a}'` : `"${a}"`) : a)).join(' ')

/** Lit un fichier .env, avec ses commentaires et ses guillemets. */
export function parseEnv(text: string): Env[] {
  return text
    .split(/\r?\n/)
    .map((l) => l.trim().replace(/^(export|-)\s+/, ''))
    .filter((l) => l && !l.startsWith('#') && l.includes('='))
    .map((l) => {
      const at = l.indexOf('=')
      const value = l.slice(at + 1).trim()
      return { name: l.slice(0, at).trim(), value: value.replace(/^(["'])(.*)\1$/, '$2'), hidden: false }
    })
}

const SENSITIVE = /pass|pwd|secret|token|key|credential|private|salt|dsn|webhook/i
export const looksSecret = (e: Env) =>
  !e.hidden &&
  !!e.value &&
  !/_FILE$/i.test(e.name) &&
  (SENSITIVE.test(e.name) || /:\/\/[^/\s@]+:[^/\s@]+@/.test(e.value))

/** Le nom de la variable qui lit la valeur dans un fichier, si l'image sait le faire. */
export function fileVariable(image: string, name: string): string {
  if (/grafana/.test(image)) return `${name}__FILE`
  return /postgres|timescale|pgvector|mariadb|mysql|mongo|nextcloud|wordpress|vaultwarden|nginx-proxy-manager/.test(
    image,
  )
    ? `${name}_FILE`
    : ''
}

/** Le dossier où un logiciel connu garde ses données. */
export function dataPath(image: string): string {
  const { repo, tag } = splitImage(image)
  if (/(^|\/)postgres$/.test(repo))
    return Number.parseInt(tag, 10) < 18 ? '/var/lib/postgresql/data' : '/var/lib/postgresql'
  if (/mariadb$|mysql$/.test(repo)) return '/var/lib/mysql'
  if (/(^|\/)mongo$/.test(repo)) return '/data/db'
  return ''
}

/** Une vérification de santé qui convient à une image connue. */
export function probeHint(image: string, port: number): string {
  const { repo } = splitImage(image)
  if (/postgres|postgis|timescale|pgvector/.test(repo)) return 'pg_isready -q'
  if (/mariadb$/.test(repo)) return 'healthcheck.sh --connect --innodb_initialized'
  if (/mysql$/.test(repo)) return 'mysqladmin ping -h 127.0.0.1'
  if (/redis$/.test(repo)) return 'redis-cli ping'
  if (/valkey$/.test(repo)) return 'valkey-cli ping'
  if (/(^|\/)mongo$/.test(repo)) return `mongosh --quiet --eval "db.adminCommand('ping')"`
  return port ? `wget -q -O /dev/null http://127.0.0.1:${port}/ || exit 1` : ''
}

/** Les réglages d'une vérification quand on ne les écrit pas. */
export const defaultsOf = (d: Pick<Draft, 'orchestrator'>) =>
  inKube(d) ? { every: 10, wait: 5, tries: 3 } : { every: 30, wait: 30, tries: 3 }

/** Une vérification de santé, en une ligne. */
export function probeText(h: Draft['fine']['health'], d: Pick<Draft, 'orchestrator'>): string {
  const usual = defaultsOf(d)
  const what = {
    auto: inKube(d) ? 'quand le port répond' : 'celle de l’image',
    none: 'aucune',
    kept: 'écrite à la main',
    command: h.test[0] === 'CMD' ? joinCommand(h.test.slice(1)) : (h.test[1] ?? ''),
    http: `adresse ${h.path} sur le port ${h.port}`,
    tcp: `port ${h.port}`,
  }[h.kind]
  if (/auto|none|kept/.test(h.kind)) return what
  return [
    what,
    `toutes les ${h.every || usual.every} s`,
    `réponse sous ${h.wait || usual.wait} s`,
    plural(h.tries || usual.tries, 'échec'),
    h.start && `${h.start} s pour démarrer`,
    inKube(d) && !h.restart && 'sans relance',
  ]
    .filter(Boolean)
    .join(', ')
}

const password = () =>
  Array.from(
    crypto.getRandomValues(new Uint8Array(32)),
    (b) => 'abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789'[b % 55],
  ).join('')

export type Advice = {
  id: string
  tone: 'bad' | 'warn' | 'info'
  title: string
  text: string
  fix?: { label: string; apply: (f: Form) => Form }
}

/** Les bonnes pratiques que ce service ne suit pas encore. */
export function adviceFor(form: Form, view: View): Advice[] {
  const d = toDraft(form)
  const out: Advice[] = []
  if (!d.image) return out
  const { tag } = splitImage(d.image)
  const kube = inKube(d)
  const slug = (s: string) =>
    kube
      ? kubeSlug(`${d.name}-${s}`)
      : `${fullName(d)}_${s}`
          .toLowerCase()
          .replace(/[^a-z0-9_.-]/g, '_')
          .slice(0, 64)
  const database = isDatabase({ image: d.image } as Service)
  const path = dataPath(d.image)

  if (form.privileged)
    out.push({
      id: 'privilegie',
      tone: 'bad',
      title: 'Ce conteneur a tous les droits sur le serveur',
      text: 'Une faille dans ce service donnerait le contrôle du serveur. Gardez ce mode pour les seuls outils qui l’exigent.',
    })
  const socket = d.mounts.find((m) => /docker\.sock$/.test(m.source))
  if (socket)
    out.push({
      id: 'socket',
      tone: 'bad',
      title: 'Ce service pourra tout faire sur le serveur',
      text: 'Le fichier docker.sock donne le contrôle complet de Docker. Ne le donnez qu’à un outil de confiance, sans port ouvert sur Internet.',
    })
  const root = d.mounts.find(
    (m) => m.type === 'bind' && /^\/($|etc|root|boot|usr|var\/?$|var\/lib\/docker)/.test(m.source),
  )
  if (root && !root.readOnly)
    out.push({
      id: 'systeme',
      tone: 'bad',
      title: `${root.source} appartient au système du serveur`,
      text: 'Une erreur du service pourrait rendre le serveur inutilisable.',
      fix: {
        label: 'Passer en lecture seule',
        apply: (f) => ({
          ...f,
          mounts: f.mounts.map((m) => (m.source === root.source ? { ...m, readOnly: true } : m)),
        }),
      },
    })

  const isPostgres = /(^|\/)postgres(:|$)/.test(d.image)
  const rootVariable = isPostgres
    ? 'POSTGRES_PASSWORD'
    : /mariadb(:|$)/.test(d.image)
      ? 'MARIADB_ROOT_PASSWORD'
      : /mysql(:|$)/.test(d.image)
        ? 'MYSQL_ROOT_PASSWORD'
        : ''
  if (rootVariable && !d.env.some((e) => /PASSWORD|TRUST_AUTH|HOST_AUTH/.test(e.name)))
    out.push({
      id: 'motdepasse',
      tone: 'bad',
      title: 'Cette base refuse de démarrer sans mot de passe',
      text: 'Nexora peut en créer un au hasard et le garder dans un secret. Vous pourrez donner ce même secret aux services qui s’y connectent.',
      fix: {
        label: 'Créer le mot de passe',
        apply: (f) => ({
          ...f,
          env: [
            ...f.env,
            row({ name: `${rootVariable}_FILE`, value: `/run/secrets/${slug('mot_de_passe')}`, hidden: false }),
          ],
          secrets: [
            ...f.secrets,
            row({ name: slug('mot_de_passe'), path: `/run/secrets/${slug('mot_de_passe')}`, value: password() }),
          ],
        }),
      },
    })
  for (const e of form.env.filter(looksSecret)) {
    const file = fileVariable(d.image, e.name)
    const name = slug(e.name)
    out.push({
      id: `env-${e.name}`,
      tone: 'warn',
      title: `${e.name} est lisible par tout administrateur ${kube ? 'du cluster' : 'de Docker'}`,
      text: kube
        ? 'Kubernetes peut la garder dans un secret et la donner au service sous le même nom.'
        : file
          ? 'Un secret ne peut plus être relu après sa création.'
          : 'Si l’application sait lire cette valeur dans un fichier, utilisez plutôt un secret.',
      fix:
        kube && !d.version
          ? {
              label: 'En faire un secret',
              apply: (f) => ({
                ...f,
                env: f.env.map((x) => (x.k === e.k ? { ...x, value: '', from: `secret:${name}/valeur` } : x)),
                secrets: [...f.secrets, row({ name, key: 'valeur', path: `/run/secrets/${name}`, value: e.value })],
              }),
            }
          : file
            ? {
                label: 'En faire un secret',
                apply: (f) => ({
                  ...f,
                  env: f.env.map((x) => (x.k === e.k ? { ...x, name: file, value: `/run/secrets/${name}` } : x)),
                  secrets: [...f.secrets, row({ name, path: `/run/secrets/${name}`, value: e.value })],
                }),
              }
            : undefined,
    })
  }

  const kept = d.env.filter((e) => e.hidden && !e.from).map((e) => e.name)
  if (kept.length > 0)
    out.push({
      id: 'env-gardees',
      tone: 'info',
      title: `${kept.join(', ')} : valeur en clair dans ${kube ? 'Kubernetes' : 'Docker'}`,
      text: 'Nexora la masque, mais tout administrateur peut la lire. Remplacez-la par un secret si l’application sait lire un fichier.',
    })

  const open = d.ports.filter((p) => (kube ? p.mode !== 'cluster' : p.published > 0))
  const proxy = view.services.find(isProxy)
  const web = open.filter((p) => p.published !== 80 && p.published !== 443)
  if (database && open.length > 0)
    out.push({
      id: 'base-ouverte',
      tone: 'bad',
      title: `Votre base sera joignable depuis Internet sur le port ${open.map((p) => p.published || p.target).join(', ')}`,
      text: 'Vos autres services la joignent déjà par leur réseau commun, sans port ouvert.',
      fix: {
        label: kube ? 'Garder ce port dans le cluster' : 'Fermer ce port',
        apply: (f) => ({ ...f, ports: kube ? f.ports.map((p) => ({ ...p, published: 0, mode: 'cluster' })) : [] }),
      },
    })
  else if (web.length > 0)
    out.push({
      id: 'ports',
      tone: 'warn',
      title: `Port ${web.map((p) => p.published || p.target).join(', ')} ouvert à tout Internet, sans chiffrement`,
      text: proxy
        ? kube
          ? `Pour un site, gardez ce port dans le cluster et publiez-le par ${proxy.name}, depuis la page Domaines.`
          : `Pour un site, passez plutôt par ${proxy.name} : placez les deux services dans un même réseau, puis laissez ce port fermé.`
        : 'Pour un site, un reverse proxy ajoute le HTTPS et garde ce port fermé.',
    })

  if (!tag || tag === 'latest')
    out.push({
      id: 'version',
      tone: 'warn',
      title: 'Version non fixée',
      text: 'Avec « latest », une relance peut installer une nouvelle version sans prévenir. Choisissez un numéro.',
    })
  if (database && path && !d.mounts.some((m) => m.target.startsWith(path) || path.startsWith(`${m.target}/`)))
    out.push({
      id: 'donnees',
      tone: 'bad',
      title: 'Les données seront perdues à la prochaine relance',
      text: `Cette base écrit dans ${path}, qui n’est pas dans un volume.`,
      fix: {
        label: 'Ajouter un volume',
        apply: (f) => ({
          ...f,
          mounts: [...f.mounts, row({ type: 'volume', source: slug('donnees'), target: path, readOnly: false })],
          startFirst: kube && !f.version ? false : f.startFirst,
        }),
      },
    })
  if (database && d.mode === 'replicated' && d.replicas > 1)
    out.push({
      id: 'replicas',
      tone: 'bad',
      title: 'Une base ne se copie pas en ajoutant des répliques',
      text: 'Plusieurs répliques sur le même volume peuvent abîmer les données.',
      fix: { label: 'Garder une réplique', apply: (f) => ({ ...f, replicas: 1 }) },
    })
  if (d.startFirst && d.mounts.some((m) => m.type === 'volume' && !m.readOnly))
    out.push({
      id: 'startfirst',
      tone: 'warn',
      title: 'Deux versions écriront en même temps dans le volume',
      text: 'Pendant une mise à jour, la nouvelle démarre avant l’arrêt de l’ancienne.',
      fix: { label: 'Arrêter l’ancienne d’abord', apply: (f) => ({ ...f, startFirst: false }) },
    })
  if (!kube && d.networks.length === 0 && !d.newNetwork)
    out.push({
      id: 'reseau',
      tone: 'info',
      title: 'Aucun réseau',
      text: 'Vos autres services ne pourront pas joindre celui-ci. Cochez un réseau, ou créez-en un.',
    })
  if (!d.limits.memoryBytes)
    out.push({
      id: 'memoire',
      tone: 'info',
      title: 'Aucune limite de mémoire',
      text: 'Une fuite de mémoire pourrait arrêter vos autres services.',
      fix: {
        label: `Limiter à ${bytes(database ? 2 ** 30 : 2 ** 29)}`,
        apply: (f) => ({ ...f, limits: { ...f.limits, memoryBytes: database ? 2 ** 30 : 2 ** 29 } }),
      },
    })
  const { reserved } = d.fine
  const room = Math.max(0, ...view.nodes.map((n) => n.memoryBytes))
  const cpus = Math.max(0, ...view.nodes.map((n) => n.cpus))
  if (!d.file && room && (reserved.memoryBytes > room || reserved.cpus > cpus))
    out.push({
      id: 'reserve',
      tone: 'bad',
      title: 'Aucun serveur n’a autant à réserver',
      text: `Le plus grand a ${bytes(room)} de mémoire et ${plural(cpus, 'cœur')}. Le service ne démarrerait jamais.`,
      fix: {
        label: 'Retirer la réservation',
        apply: (f) => ({ ...f, fine: { ...f.fine, reserved: { cpus: 0, memoryBytes: 0 } } }),
      },
    })
  if (d.fine.readOnly && !d.file && !d.mounts.some((m) => m.target === '/tmp'))
    out.push({
      id: 'tmp',
      tone: 'info',
      title: 'Le service ne pourra pas écrire dans /tmp',
      text: 'Beaucoup d’applications en ont besoin. Un dossier en mémoire suffit, il se vide à chaque relance.',
      fix: {
        label: 'Ajouter /tmp en mémoire',
        apply: (f) => ({
          ...f,
          mounts: [...f.mounts, row({ type: 'tmpfs', source: '', target: '/tmp', readOnly: false })],
        }),
      },
    })
  if (!d.fine.noNewPrivileges)
    out.push({
      id: 'droits',
      tone: 'info',
      title: 'Un programme du service peut obtenir plus de droits',
      text: 'La plupart des applications n’en ont pas besoin. Seules celles qui utilisent sudo cesseraient de marcher.',
      fix: {
        label: 'L’empêcher',
        apply: (f) => ({ ...f, fine: { ...f.fine, noNewPrivileges: true } }),
      },
    })
  // Dans un fichier Compose, Nexora ne crée pas encore de secret et ne choisit pas les réseaux.
  const list = d.file
    ? out.filter((a) => a.id !== 'reseau').map((a) => (/^env-|^motdepasse/.test(a.id) ? { ...a, fix: undefined } : a))
    : out
  const order = { bad: 0, warn: 1, info: 2 }
  return list.sort((a, b) => order[a.tone] - order[b.tone])
}

export const RELAUNCH: Record<Draft['fine']['relaunch'], string> = {
  always: 'toujours',
  failure: 'après une erreur seulement',
  never: 'jamais',
}

export type Change = { label: string; before?: string; after?: string }

/** Ce qui change entre deux versions d'un service, en clair. */
export function changesOf(a: Draft, b: Draft, networkName: (id: string) => string): Change[] {
  const out: Change[] = []
  const one = (label: string, before: string, after: string) => before !== after && out.push({ label, before, after })
  const many = <T>(label: string, x: T[], y: T[], key: (v: T) => string, show: (v: T) => string) => {
    const [from, to] = [new Map(x.map((v) => [key(v), show(v)])), new Map(y.map((v) => [key(v), show(v)]))]
    for (const [k, v] of from) if (!to.has(k)) out.push({ label: `${label} ${k}`, before: v })
    for (const [k, v] of to) if (from.get(k) !== v) out.push({ label: `${label} ${k}`, before: from.get(k), after: v })
  }
  const yes = (v: boolean) => (v ? 'oui' : 'non')
  one('Image', shortImage(a.image), shortImage(b.image))
  if (b.refresh) out.push({ label: 'Image', after: 'dernière publication de cette version' })
  one('Répliques', String(a.replicas), String(b.replicas))
  if (a.commandHidden && !b.commandHidden)
    out.push({ label: 'Commande', before: 'masquée', after: joinCommand(b.command) })
  else one('Commande', joinCommand(a.command), joinCommand(b.command))
  many(
    'Port',
    a.ports,
    b.ports,
    (p) => `${p.target}/${p.protocol}`,
    (p) =>
      p.mode === 'cluster'
        ? `dans le cluster${p.published && p.published !== p.target ? `, sur ${p.published}` : ''}`
        : (p.published ? `ouvert sur ${p.published}` : 'ouvert sur un port au choix') +
          (p.mode === 'host' ? ', sur son serveur seulement' : ''),
  )
  // Une valeur sensible n'est jamais réaffichée, même dans l'aperçu.
  many(
    'Variable',
    a.env,
    b.env,
    (e) => e.name,
    (e) =>
      e.from ? sourceOf(e.from) : e.hidden ? 'masquée' : looksSecret(e) ? 'nouvelle valeur masquée' : e.value || 'vide',
  )
  many(
    'Volume',
    a.mounts,
    b.mounts,
    (m) => m.target,
    (m) => `${m.source || 'sans nom'}${m.readOnly ? ', lecture seule' : ''}`,
  )
  many('Réseau', a.networks, b.networks, networkName, () => 'relié')
  if (b.newNetwork) out.push({ label: `Réseau ${b.newNetwork}`, after: 'nouveau' })
  many(
    'Secret',
    a.secrets,
    b.secrets,
    (x) => x.name,
    (x) => `${x.path}${x.value ? ', nouveau' : ''}`,
  )
  many(
    'Fichier',
    a.configs,
    b.configs,
    (x) => x.name,
    (x) => `${x.path}${x.value ? ', nouveau' : ''}`,
  )
  one('Limite de mémoire', limit(a.limits.memoryBytes), limit(b.limits.memoryBytes))
  one('Limite de processeur', cores(a.limits.cpus), cores(b.limits.cpus))
  const [f, g] = [a.fine, b.fine]
  one('Mémoire réservée', limit(f.reserved.memoryBytes), limit(g.reserved.memoryBytes))
  one('Processeur réservé', cores(f.reserved.cpus), cores(g.reserved.cpus))
  one('Vérification de santé', probeText(f.health, a), probeText(g.health, b))
  one('Relance après un arrêt', RELAUNCH[f.relaunch], RELAUNCH[g.relaunch])
  one('Compte', f.user || 'celui de l’image', g.user || 'celui de l’image')
  one('Obtenir plus de droits', f.noNewPrivileges ? 'refusé' : 'permis', g.noNewPrivileges ? 'refusé' : 'permis')
  one('Écriture hors des volumes', f.readOnly ? 'refusée' : 'permise', g.readOnly ? 'refusée' : 'permise')
  one('Droits système', f.dropAll ? 'retirés' : 'habituels', g.dropAll ? 'retirés' : 'habituels')
  one('Droits système ajoutés', f.capAdd.join(', ') || 'aucun', g.capAdd.join(', ') || 'aucun')
  one('Nettoyage des programmes en arrière-plan', yes(f.init), yes(g.init))
  one('Délai d’arrêt', f.grace ? `${f.grace} s` : 'habituel', g.grace ? `${g.grace} s` : 'habituel')
  one('Démarrer avant d’arrêter', yes(a.startFirst), yes(b.startFirst))
  if (!inKube(b)) one('Retour automatique en cas d’échec', yes(a.autoRollback), yes(b.autoRollback))
  return out
}
/** « secret:nom/entrée », en clair. */
export const sourceOf = (from: string) => {
  const [kind = '', rest = ''] = from.split(/:(.*)/)
  const [name, key] = rest.split('/')
  const where: Record<string, string> = { secret: 'secret', config: 'fichier' }
  return where[kind]
    ? `${where[kind]} ${name}, entrée ${key}`
    : kind === 'champ'
      ? `Kubernetes, ${rest}`
      : 'donnée par Kubernetes'
}

/** Les volumes, secrets et fichiers qu'un service peut prendre, sous le nom qu'il leur donne. */
export function reachable<T extends { name: string; kube: boolean }>(
  list: T[],
  d: Pick<Draft, 'orchestrator' | 'stack'>,
): T[] {
  if (!inKube(d)) return list.filter((x) => !x.kube)
  const space = d.stack || 'default'
  return list
    .filter((x) => x.kube && spaceOf(x as unknown as Service) === space)
    .map((x) => ({ ...x, name: x.name.slice(space.length + 1) }))
}
/** Une image rappelée par son empreinte reste lisible. */
const shortImage = (x: string) => x.replace(/@sha256:(.{12}).*/, ' (exemplaire $1)')
const limit = (n: number) => (n ? bytes(n) : 'aucune')
const cores = (n: number) => (n ? `${n.toLocaleString('fr-FR')} cœur${n >= 2 ? 's' : ''}` : 'aucune')
