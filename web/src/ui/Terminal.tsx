import { FitAddon } from '@xterm/addon-fit'
import { Terminal as Screen } from '@xterm/xterm'
import '@xterm/xterm/css/xterm.css'
import { useEffect, useRef, useState } from 'react'
import { api, unwrap } from '../api/client'
import { useSensitive } from './sensitive'
import type { Opened } from './Terminals'

const COLORS = { background: '#08090b', foreground: '#eceef2', cursor: '#eceef2', selectionBackground: '#3a4150' }

/** Un terminal : l'autorisation d'abord, puis la connexion au conteneur. */
export default function Terminal({ at, shown }: { at: Opened; shown: boolean }) {
  const [ticket, setTicket] = useState<string>()
  const [ended, setEnded] = useState<string>()
  const asked = useRef(false)
  const { submit, pending, identity } = useSensitive({
    action: async () => {
      const t = await unwrap(
        api.POST('/api/services/{id}/shell', {
          params: { path: { id: at.service } },
          body: { replica: at.replica },
        }),
      )
      setTicket(t.ticket)
    },
    onDone: () => {},
  })
  useEffect(() => {
    if (asked.current) return
    asked.current = true
    submit()
  })
  if (!ticket)
    return (
      <form
        className="sheet"
        onSubmit={(e) => {
          e.preventDefault()
          submit()
        }}
      >
        {identity}
        <button type="submit" className="btn main" disabled={pending}>
          {pending ? 'Ouverture' : 'Ouvrir le terminal'}
        </button>
      </form>
    )
  return (
    <>
      <Live key={ticket} ticket={ticket} shown={shown} onEnd={setEnded} />
      {ended !== undefined && (
        <div className="over" role="status">
          <span>{ended || 'Terminal fermé.'}</span>
          <button
            type="button"
            className="btn small"
            onClick={() => {
              setEnded(undefined)
              setTicket(undefined)
              submit()
            }}
          >
            Rouvrir
          </button>
        </div>
      )}
    </>
  )
}

function Live({ ticket, shown, onEnd }: { ticket: string; shown: boolean; onEnd: (why: string) => void }) {
  const box = useRef<HTMLDivElement>(null)
  const screen = useRef<Screen>(null)
  const end = useRef(onEnd)
  end.current = onEnd

  useEffect(() => {
    if (!box.current) return
    const term = new Screen({
      fontFamily: '"Overpass Mono", Consolas, monospace',
      fontSize: 14,
      cursorBlink: true,
      scrollback: 5000,
      theme: COLORS,
    })
    const fit = new FitAddon()
    term.loadAddon(fit)
    term.open(box.current)
    fit.fit()
    screen.current = term

    let ws: WebSocket | undefined
    let done = false
    const finish = (why: string) => {
      if (done) return
      done = true
      term.options.disableStdin = true
      end.current(why)
    }
    const text = new TextEncoder()
    const send = (data: string | Uint8Array<ArrayBuffer>) => ws?.readyState === WebSocket.OPEN && ws.send(data)
    // Au tour suivant : en développement, React monte deux fois, et l'autorisation ne sert qu'une fois.
    const start = setTimeout(() => {
      const scheme = location.protocol === 'https:' ? 'wss' : 'ws'
      ws = new WebSocket(`${scheme}://${location.host}/api/shells/${ticket}?cols=${term.cols}&rows=${term.rows}`)
      ws.binaryType = 'arraybuffer'
      ws.onmessage = (e) => {
        if (typeof e.data === 'string') finish((JSON.parse(e.data) as { end?: string }).end ?? '')
        else term.write(new Uint8Array(e.data as ArrayBuffer))
      }
      ws.onclose = () => finish('La connexion au terminal a été coupée.')
    })
    const typed = term.onData((d) => send(text.encode(d)))
    const raw = term.onBinary((d) => send(Uint8Array.from(d, (c) => c.charCodeAt(0))))
    const sized = term.onResize((s) => send(JSON.stringify({ size: s })))
    const watch = new ResizeObserver(() => box.current?.offsetParent && fit.fit())
    watch.observe(box.current)
    return () => {
      done = true
      clearTimeout(start)
      ws?.close()
      watch.disconnect()
      for (const x of [typed, raw, sized]) x.dispose()
      term.dispose()
    }
  }, [ticket])

  useEffect(() => {
    if (shown) screen.current?.focus()
  }, [shown])

  return <div ref={box} className="screen" />
}
