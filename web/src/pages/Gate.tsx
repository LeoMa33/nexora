import { useMutation } from '@tanstack/react-query'
import { type FormEvent, type ReactNode, useState } from 'react'
import { api, messageOf, unwrap } from '../api/client'
import { loginWithPasskey, passkeySupported } from '../api/passkey'
import { Logo } from '../ui/Icon'
import { Failure, Field } from '../ui/parts'

function Frame({
  title,
  intro,
  children,
  onSubmit,
}: {
  title: string
  intro: ReactNode
  children: ReactNode
  onSubmit: () => void
}) {
  const submit = (e: FormEvent) => {
    e.preventDefault()
    onSubmit()
  }
  return (
    <main className="gate">
      <form onSubmit={submit}>
        <div className="brand">
          <Logo /> Nexora
        </div>
        <h1>{title}</h1>
        <p className="mute">{intro}</p>
        {children}
      </form>
    </main>
  )
}

const Digits = ({ value, onChange, focus }: { value: string; onChange: (v: string) => void; focus?: boolean }) => (
  <Field
    label="Code à 6 chiffres"
    className="code"
    inputMode="numeric"
    autoComplete="one-time-code"
    pattern="[0-9 ]{6,7}"
    title="Les 6 chiffres affichés par votre application"
    required
    maxLength={7}
    autoFocus={focus}
    value={value}
    onChange={(e) => onChange(e.target.value)}
  />
)

export function Login({ passkey, onDone }: { passkey: boolean; onDone: () => void }) {
  const canUse = passkey && passkeySupported()
  const [password, setPassword] = useState('')
  const [digits, setDigits] = useState('')
  const byKey = useMutation({ mutationFn: loginWithPasskey, onSuccess: onDone })
  const byPassword = useMutation({
    mutationFn: () => unwrap(api.POST('/api/login', { body: { password, digits } })),
    onSuccess: onDone,
    onError: () => setDigits(''),
  })
  const error = byKey.error ?? byPassword.error
  return (
    <Frame
      title="Connexion"
      intro="Votre infrastructure continue de tourner, connecté ou non."
      onSubmit={() => {
        byKey.reset()
        byPassword.mutate()
      }}
    >
      {canUse && (
        <>
          <button
            type="button"
            className="btn main"
            disabled={byKey.isPending}
            onClick={() => {
              byPassword.reset()
              byKey.mutate()
            }}
          >
            Utiliser une passkey
          </button>
          <p className="or">ou</p>
        </>
      )}
      <Field
        label="Mot de passe"
        type="password"
        autoComplete="current-password"
        required
        autoFocus={!canUse}
        value={password}
        onChange={(e) => setPassword(e.target.value)}
      />
      <Digits value={digits} onChange={setDigits} />
      <Failure>{error && messageOf(error)}</Failure>
      <button type="submit" className={`btn${canUse ? '' : ' main'}`} disabled={byPassword.isPending}>
        Se connecter
      </button>
    </Frame>
  )
}

export function Setup({ onDone }: { onDone: () => void }) {
  const [code, setCode] = useState('')
  const [password, setPassword] = useState('')
  const [digits, setDigits] = useState('')
  const start = useMutation({ mutationFn: () => unwrap(api.POST('/api/setup/start', { body: { code, password } })) })
  const finish = useMutation({
    mutationFn: () => unwrap(api.POST('/api/setup/finish', { body: { code, digits } })),
    onSuccess: onDone,
    onError: () => setDigits(''),
  })
  if (!start.data)
    return (
      <Frame
        title="Créer votre compte"
        intro="Le code d’installation s’affiche à la fin de la commande d’installation."
        onSubmit={() => start.mutate()}
      >
        <Field
          label="Code d’installation"
          className="mono"
          placeholder="XXXX-XXXX-XXXX"
          autoComplete="off"
          required
          autoFocus
          maxLength={20}
          value={code}
          onChange={(e) => setCode(e.target.value)}
        />
        <Field
          label="Mot de passe"
          type="password"
          autoComplete="new-password"
          minLength={12}
          required
          hint="12 caractères au moins."
          value={password}
          onChange={(e) => setPassword(e.target.value)}
        />
        <Failure>{start.isError && messageOf(start.error)}</Failure>
        <button type="submit" className="btn main" disabled={start.isPending}>
          Continuer
        </button>
      </Frame>
    )
  return (
    <Frame
      title="Ajouter le second facteur"
      intro="Scannez ce QR code avec une application comme Aegis, 2FAS ou Google Authenticator."
      onSubmit={() => finish.mutate()}
    >
      <img className="qr" src={start.data.qr} width="200" height="200" alt="QR code à scanner" />
      <p className="mute small">
        Sans appareil photo, saisissez cette clé : <span className="mono pick">{start.data.secret}</span>
      </p>
      <Digits value={digits} onChange={setDigits} focus />
      <Failure>{finish.isError && messageOf(finish.error)}</Failure>
      <button type="submit" className="btn main" disabled={finish.isPending}>
        Créer le compte
      </button>
    </Frame>
  )
}
