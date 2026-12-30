const files = import.meta.glob<string>('../assets/logos/*.webp', { eager: true, query: '?url', import: 'default' })
const LOGOS = new Map(Object.entries(files).map(([path, url]) => [path.replace(/^.*\/(.+)\.webp$/, '$1'), url]))

/** Noms d'images qui ne ressemblent pas au nom du logiciel. */
const ALIASES: Record<string, string> = {
  postgres: 'postgresql',
  postgis: 'postgresql',
  timescaledb: 'postgresql',
  pgvector: 'postgresql',
  pgbouncer: 'postgresql',
  mongo: 'mongodb',
  traefik: 'traefikproxy',
  httpd: 'apache',
  node: 'nodedotjs',
  golang: 'go',
  kafka: 'apachekafka',
  nats: 'natsdotio',
  mosquitto: 'eclipsemosquitto',
  tomcat: 'apachetomcat',
  cassandra: 'apachecassandra',
  influx: 'influxdb',
  plausible: 'plausibleanalytics',
  paperless: 'paperlessngx',
  homeassistant: 'homeassistant',
  wikijs: 'wikidotjs',
  wiki: 'wikidotjs',
  adguardhome: 'adguard',
  cloudflared: 'cloudflare',
  authentikserver: 'authentik',
  sonarqube: 'sonarqubeserver',
  noderedd: 'nodered',
  registry: 'docker',
  dind: 'docker',
  cadvisor: 'docker',
  alpine: 'alpinelinux',
  next: 'nextdotjs',
  vue: 'vuedotjs',
  synapse: 'matrix',
  element: 'element',
  rails: 'rubyonrails',
  cockroach: 'cockroachlabs',
  elastic: 'elasticsearch',
  wgeasy: 'wireguard',
}
const clean = (s: string) => s.toLowerCase().replace(/[^a-z0-9]/g, '')

/** Trouve le logo d'une image, ou null si le logiciel n'est pas connu. */
export function logoFor(image: string): string | null {
  const path = (image.split('@')[0] ?? '').replace(/:[^/:]*$/, '').split('/')
  if (path.length > 1 && /[.:]|^localhost$/.test(path[0] ?? '')) path.shift()
  const words = [
    path.at(-1) ?? '',
    ...(path.at(-1) ?? '').split(/[-_.]/),
    ...(path.length > 1 ? [path.at(-2) ?? ''] : []),
  ]
  for (const word of words) {
    const key = clean(word)
    const url = LOGOS.get(ALIASES[key] ?? key)
    if (url && !key.startsWith('_')) return url
  }
  return null
}

export const special = (name: 'vide' | 'visiteurs' | 'externes') => LOGOS.get(`_${name}`) ?? ''

export function initials(name: string): string {
  const parts = name.split(/[^a-zA-Z0-9]+/).filter(Boolean)
  return ((parts[0]?.[0] ?? '?') + (parts[1]?.[0] ?? parts[0]?.[1] ?? '')).toUpperCase()
}
