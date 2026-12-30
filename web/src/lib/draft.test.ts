import { describe, expect, it } from 'vitest'
import type { View } from '../api/client'
import { adviceFor, changesOf, emptyDraft, parseEnv, splitCommand, splitImage, toDraft, toForm } from './draft'

const view = { services: [], networks: [], volumes: [], nodes: [] } as unknown as View
const postgres = { ...emptyDraft('site'), name: 'db', image: 'postgres:17' }

describe('créer un service', () => {
  it('sépare une image et sa version', () => {
    expect(splitImage('reg.local:5000/app')).toEqual({ repo: 'reg.local:5000/app', tag: '' })
    expect(splitImage('ghcr.io/moi/app:1.2')).toEqual({ repo: 'ghcr.io/moi/app', tag: '1.2' })
  })

  it('lit un fichier .env', () => {
    expect(parseEnv('# note\nexport A="b=c"\n\nD=\nrien').map((e) => [e.name, e.value])).toEqual([
      ['A', 'b=c'],
      ['D', ''],
    ])
  })

  it('découpe une commande avec ses guillemets', () => {
    expect(splitCommand(`sh -c "echo a b" --x='y z'`)).toEqual(['sh', '-c', 'echo a b', '--x=y z'])
  })

  it('corrige une base sans mot de passe ni volume', () => {
    let form = toForm(postgres)
    for (const id of ['motdepasse', 'donnees']) {
      const a = adviceFor(form, view).find((x) => x.id === id)
      expect(a?.fix).toBeDefined()
      if (a?.fix) form = a.fix.apply(form)
    }
    const d = toDraft(form)
    expect(d.env[0]).toMatchObject({ name: 'POSTGRES_PASSWORD_FILE', value: d.secrets[0]?.path })
    expect(d.secrets[0]?.value).toHaveLength(32)
    expect(d.mounts[0]?.target).toBe('/var/lib/postgresql/data')
    expect(adviceFor(form, view).filter((a) => a.tone === 'bad')).toEqual([])
  })

  it('ne montre aucun mot de passe dans l’aperçu', () => {
    const after = { ...postgres, env: [{ name: 'POSTGRES_PASSWORD', value: 'tres-secret', hidden: false }] }
    after.secrets = [{ name: 'cle', path: '/run/secrets/cle', value: 'tres-secret' }]
    const shown = JSON.stringify(changesOf(postgres, after, (x) => x))
    expect(shown).toContain('POSTGRES_PASSWORD')
    expect(shown).not.toContain('tres-secret')
  })

  it('annonce chaque changement une seule fois', () => {
    const after = { ...postgres, image: 'postgres:18', networks: ['n1'], replicas: 2 }
    expect(changesOf(postgres, after, () => 'interne')).toEqual([
      { label: 'Image', before: 'postgres:17', after: 'postgres:18' },
      { label: 'Répliques', before: '1', after: '2' },
      { label: 'Réseau interne', before: undefined, after: 'relié' },
    ])
  })
  it('résume une vérification de santé avec les valeurs habituelles', () => {
    const health = {
      ...postgres.fine.health,
      kind: 'command' as const,
      test: ['CMD-SHELL', 'pg_isready -q'],
      every: 10,
    }
    const after = { ...postgres, fine: { ...postgres.fine, health, noNewPrivileges: true } }
    expect(changesOf(postgres, after, (x) => x)).toEqual([
      {
        label: 'Vérification de santé',
        before: 'celle de l’image',
        after: 'pg_isready -q, toutes les 10 s, réponse sous 30 s, 3 échecs',
      },
      { label: 'Obtenir plus de droits', before: 'permis', after: 'refusé' },
    ])
  })
})
