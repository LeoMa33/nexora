import { useNavigate } from '@tanstack/react-router'
import type { MouseEvent } from 'react'
import type { Service, View } from '../api/client'
import { isKube, isNPM, isOwn, linkable, spaceOf, TOOLS } from '../lib/infra'
import { type Item, openMenu } from '../ui/Menu'
import { useTerminals } from '../ui/Terminals'
import { askAction, askStack } from './manage'

/** Les menus du clic droit, les mêmes sur la carte et dans les listes. */
export function useMenus(view: View | null) {
  const go = useNavigate()
  const terminal = useTerminals((t) => t.open)

  const service = (e: MouseEvent, s: Service, onLink?: () => void) => {
    const own = isOwn(s)
    const kube = isKube(s)
    const sized = s.mode === 'replicated' || s.mode === 'stateful'
    const compose = s.orchestrator === 'compose'
    const fixed = kube && !sized && s.mode !== 'global'
    const off = s.desired === 0 || s.state === 'stopped'
    const live = s.tasks.find((t) => t.state === 'running')
    const part = (name?: string) => () => go({ to: '/', search: { service: s.id, part: name } })
    openMenu(e, s.shortName, `${TOOLS[s.orchestrator].name}${s.stack ? `, ${s.stack}` : ''}`, [
      [
        { label: 'Ouvrir la fiche', run: part() },
        { label: 'Voir les logs', run: () => go({ to: '/logs', search: { service: s.id } }) },
        !own && live && { label: 'Ouvrir un terminal', run: () => terminal(s, live.id, s.name) },
      ],
      [
        onLink && linkable(s) && { label: 'Relier à un autre service', run: onLink },
        !own &&
          !kube &&
          !isNPM(s) &&
          view?.services.some(isNPM) && {
            label: 'Publier sur Internet',
            run: () => go({ to: '/domaines', search: { service: s.id } }),
          },
        { label: 'Variables', run: part('env') },
        { label: 'Volumes', run: part('vol') },
      ],
      own
        ? []
        : [
            !fixed && { label: 'Changer de version', run: part('ver') },
            s.previous !== '' && { label: 'Revenir en arrière', run: () => askAction(s, 'rollback') },
            sized && !compose && { label: 'Changer le nombre de répliques', run: () => askAction(s, 'scale') },
            !fixed && !off && { label: 'Redémarrer', run: () => askAction(s, 'restart') },
            (sized || compose) &&
              (off
                ? { label: 'Démarrer', run: () => askAction(s, 'start') }
                : { label: 'Arrêter', run: () => askAction(s, 'stop') }),
          ],
      own ? [] : [{ label: 'Supprimer', danger: true, run: () => askAction(s, 'remove') }],
    ])
  }

  const stack = (e: MouseEvent, kind: Service['orchestrator'], name: string) => {
    const kube = kind === 'kubernetes'
    const own = name === 'nexora'
    const all = view?.services.filter((s) => s.orchestrator === kind && (kube ? spaceOf(s) : s.stack) === name) ?? []
    openMenu(e, name, `${kube ? 'Espace de noms' : kind === 'compose' ? 'Projet' : 'Stack'} de ${TOOLS[kind].name}`, [
      [
        { label: 'Mettre en avant', run: () => go({ to: '/', search: { stack: name } }) },
        { label: 'Voir seule sur la carte', run: () => go({ to: '/', search: { stack: name, alone: true } }) },
      ],
      [
        !own &&
          kind !== 'compose' && {
            label: 'Ajouter un service',
            run: () => go({ to: '/service', search: { stack: name, kube: kube || undefined } }),
          },
        !own &&
          kind === 'swarm' && {
            label: 'Redéployer depuis un fichier',
            run: () => go({ to: '/import', search: { stack: name } }),
          },
        !own && { label: 'Redémarrer ses services', run: () => askStack(name, all) },
      ],
      [{ label: 'Voir la page Stacks', run: () => go({ to: '/stacks' }) }],
    ])
  }

  const create = (kube?: boolean): Item[] => [
    { label: 'Créer un service', run: () => go({ to: '/service', search: { kube } }) },
    { label: 'Importer un fichier Compose', run: () => go({ to: '/import', search: {} }) },
  ]
  const frame = (e: MouseEvent, kind: Service['orchestrator']) =>
    openMenu(e, TOOLS[kind].name, 'Orchestrateur', [
      kind === 'compose' ? [] : create(kind === 'kubernetes' || undefined),
      [
        { label: 'Voir seul sur la carte', run: () => go({ to: '/', search: { tool: kind } }) },
        { label: 'Voir les orchestrateurs', run: () => go({ to: '/orchestrateurs' }) },
        kind === 'kubernetes' && { label: 'Ouvrir la page Kubernetes', run: () => go({ to: '/kubernetes' }) },
      ],
    ])
  return { service, stack, frame, create }
}
