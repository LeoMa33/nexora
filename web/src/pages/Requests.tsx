import { getRouteApi } from '@tanstack/react-router'
import { useState } from 'react'
import { useLive } from '../api/live'
import { time } from '../lib/format'
import { special } from '../lib/logos'
import { delayText, outcome, toneOf } from '../lib/traffic'
import { Failure, Page, ServiceLogo } from '../ui/parts'
import { RequestPanel, SensorDialog, useRequests, useSensor } from './traffic'

const route = getRouteApi('/app/requetes')

export function Requests() {
  const view = useLive((s) => s.view)
  const live = useLive((s) => s.traffic)
  const { id, service } = route.useSearch()
  const navigate = route.useNavigate()
  const [text, setText] = useState('')
  const [failed, setFailed] = useState(false)
  const [turning, setTurning] = useState<'on' | 'off'>()
  const on = live?.on ?? false
  const list = useRequests({ text: text.trim() || undefined, service, failed: failed || undefined, limit: 200 }, on)
  const sensor = useSensor(view?.agents[0])
  if (!view) return null
  const rows = list.data ?? []
  const longest = Math.max(1, ...rows.map((r) => r.took))
  const pick = (next?: string) => navigate({ search: (s) => ({ ...s, id: next }) })
  return (
    <div className="split">
      <Page
        title="Requêtes"
        intro="Chaque requête entrante, suivie d’Internet jusqu’au dernier service. À fort trafic, Nexora garde les erreurs et un échantillon du reste."
        aside={
          on ? (
            <button type="button" className="btn small" onClick={() => setTurning('off')}>
              Arrêter la mesure
            </button>
          ) : null
        }
      >
        <Failure>{sensor.data?.problem}</Failure>
        {!on ? (
          <div className="empty">
            <p>La mesure du trafic n’est pas active. Rien n’est lu entre vos services.</p>
            {sensor.data?.on && !sensor.data.problem ? (
              <p>Elle démarre, les premières requêtes arrivent dans quelques secondes.</p>
            ) : (
              <button type="button" className="btn main" onClick={() => setTurning(sensor.data?.on ? 'off' : 'on')}>
                {sensor.data?.on ? 'Désactiver la mesure' : 'Mesurer le trafic'}
              </button>
            )}
          </div>
        ) : (
          <>
            {(live?.lost ?? 0) > 0 && (
              <p className="mute">Le serveur est très chargé : une partie des échanges n’a pas pu être comptée.</p>
            )}
            <div className="tools">
              <input
                type="search"
                aria-label="Chercher une requête"
                placeholder="Chercher un domaine, une adresse"
                value={text}
                onChange={(e) => setText(e.target.value)}
              />
              <select
                aria-label="Service"
                value={service ?? ''}
                onChange={(e) => navigate({ search: { service: e.target.value || undefined } })}
              >
                <option value="">Tous les services</option>
                {view.services.map((s) => (
                  <option key={s.id} value={s.id}>
                    {s.name}
                  </option>
                ))}
              </select>
              <label>
                <input type="checkbox" checked={failed} onChange={(e) => setFailed(e.target.checked)} /> Erreurs
                seulement
              </label>
              {live && live.kept < 1 && (
                <span className="mute push">
                  Fort trafic : {Math.max(1, Math.round(live.kept * 100))} % des requêtes sont gardées, en plus des
                  erreurs
                </span>
              )}
            </div>
            <Failure>{list.isError && list.error.message}</Failure>
            {rows.length === 0 ? (
              <p className="empty">
                {text || failed || service
                  ? 'Aucune requête ne correspond.'
                  : 'Aucune requête depuis le démarrage de la mesure.'}
              </p>
            ) : (
              <div className="table requests">
                {rows.map((r) => (
                  <button key={r.id} type="button" aria-pressed={r.id === id} onClick={() => pick(r.id)}>
                    <span className="mono mute">{time(new Date(r.at))}</span>
                    <span className="mono">{r.method}</span>
                    <span>
                      <span className="mono">{r.path}</span>
                      <small className="mute">{r.host}</small>
                    </span>
                    <span className="hops">
                      {r.route.slice(0, 6).map((hop) => {
                        const s = view.services.find((x) => x.id === hop)
                        return s ? (
                          <span key={hop} title={s.name}>
                            <ServiceLogo service={s} size={32} />
                          </span>
                        ) : (
                          <img
                            key="dehors"
                            src={special('visiteurs')}
                            width={32}
                            height={32}
                            alt=""
                            title="Extérieur"
                          />
                        )
                      })}
                    </span>
                    <span>
                      {delayText(r.took)}
                      <span className="lapse">
                        <i style={{ left: 0, width: `${Math.max(2, (r.took / longest) * 100)}%` }} />
                      </span>
                    </span>
                    <b className={toneOf(r)}>{outcome(r)}</b>
                  </button>
                ))}
              </div>
            )}
          </>
        )}
      </Page>
      {id && (
        <RequestPanel
          key={id}
          view={view}
          id={id}
          onClose={() => pick()}
          onOpen={(s) => navigate({ to: '/', search: { service: s } })}
        />
      )}
      {turning && <SensorDialog view={view} on={turning === 'on'} onClose={() => setTurning(undefined)} />}
    </div>
  )
}
