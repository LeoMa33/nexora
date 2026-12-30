import type { Service, View } from '../api/client'
import type { components } from '../api/schema'
import { bytes } from './format'
import { isDatabase, isProxy } from './infra'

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
export const toDraft = (f: Form): Draft => ({
  ...f,
  image: f.image.trim(),
  env: f.env.map(bare).filter((e) => e.name || e.value),
  ports: f.ports.map(bare).filter((p) => p.target > 0),
  mounts: f.mounts.map(bare).filter((m) => m.source || m.target),
  secrets: f.secrets.map(bare).filter((x) => x.name || x.value),
  configs: f.configs.map(bare).filter((x) => x.name || x.value),
})

export const fullName = (d: Pick<Draft, 'name' | 'stack'>) => (d.stack ? `${d.stack}_${d.name}` : d.name)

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
  const slug = (s: string) =>
    `${fullName(d)}_${s}`
      .toLowerCase()
      .replace(/[^a-z0-9_.-]/g, '_')
      .slice(0, 64)
  const database = isDatabase({ image: d.image } as Service)
  const path = dataPath(d.image)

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
      title: `${e.name} est lisible par tout administrateur de Docker`,
      text: file
        ? 'Un secret ne peut plus être relu après sa création.'
        : 'Si l’application sait lire cette valeur dans un fichier, utilisez plutôt un secret.',
      fix: file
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

  const kept = d.env.filter((e) => e.hidden).map((e) => e.name)
  if (kept.length > 0)
    out.push({
      id: 'env-gardees',
      tone: 'info',
      title: `${kept.join(', ')} : valeur en clair dans Docker`,
      text: 'Nexora la masque, mais Docker la montre à tout administrateur. Remplacez-la par un secret si l’application sait lire un fichier.',
    })

  const open = d.ports.filter((p) => p.published > 0)
  const proxy = view.services.find(isProxy)
  const web = open.filter((p) => p.published !== 80 && p.published !== 443)
  if (database && open.length > 0)
    out.push({
      id: 'base-ouverte',
      tone: 'bad',
      title: `Votre base sera joignable depuis Internet sur le port ${open.map((p) => p.published).join(', ')}`,
      text: 'Vos autres services la joignent déjà par leur réseau commun, sans port ouvert.',
      fix: { label: 'Fermer ce port', apply: (f) => ({ ...f, ports: [] }) },
    })
  else if (web.length > 0)
    out.push({
      id: 'ports',
      tone: 'warn',
      title: `Port ${web.map((p) => p.published).join(', ')} ouvert à tout Internet, sans chiffrement`,
      text: proxy
        ? `Pour un site, passez plutôt par ${proxy.name} : placez les deux services dans un même réseau, puis laissez ce port fermé.`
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
  if (d.networks.length === 0 && !d.newNetwork)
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
  // Dans un fichier Compose, Nexora ne crée pas encore de secret et ne choisit pas les réseaux.
  const list = d.file
    ? out.filter((a) => a.id !== 'reseau').map((a) => (/^env-|^motdepasse/.test(a.id) ? { ...a, fix: undefined } : a))
    : out
  const order = { bad: 0, warn: 1, info: 2 }
  return list.sort((a, b) => order[a.tone] - order[b.tone])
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
      (p.published ? `ouvert sur ${p.published}` : 'ouvert sur un port au choix') +
      (p.mode === 'host' ? ', sur son serveur seulement' : ''),
  )
  // Une valeur sensible n'est jamais réaffichée, même dans l'aperçu.
  many(
    'Variable',
    a.env,
    b.env,
    (e) => e.name,
    (e) => (e.hidden ? 'masquée' : looksSecret(e) ? 'nouvelle valeur masquée' : e.value || 'vide'),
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
  one('Démarrer avant d’arrêter', yes(a.startFirst), yes(b.startFirst))
  one('Retour automatique en cas d’échec', yes(a.autoRollback), yes(b.autoRollback))
  return out
}
/** Une image rappelée par son empreinte reste lisible. */
const shortImage = (x: string) => x.replace(/@sha256:(.{12}).*/, ' (exemplaire $1)')
const limit = (n: number) => (n ? bytes(n) : 'aucune')
const cores = (n: number) => (n ? `${n.toLocaleString('fr-FR')} cœur${n >= 2 ? 's' : ''}` : 'aucune')
