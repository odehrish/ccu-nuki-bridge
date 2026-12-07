import { useSyncExternalStore } from 'react'

export type Source = 'bridge' | 'web' | 'mqtt' | 'matter'
export interface Device {
  id: string; address: string; name: string; model: string; hmType: string; type: number; opener: boolean
  source: Source; bridgeId?: string; matterNode?: number
  online: boolean; lastSeen: number; error?: string; fw?: string; doorSensor: boolean; keypad: boolean
  channels: Record<string, Record<string, unknown>>
}
export interface Found {
  source: Source; id: string; name: string; type: number; added: boolean; addedSource: string
  bridgeId?: string; webId?: number; connected?: boolean; node?: number; endpoint?: number; vendor?: string; product?: string; available?: boolean
}
export interface BridgeStatus {
  id: string; host: string; port: number; online: boolean; error: string; callbackError: string; callbackSeen: boolean
  devices: number; lastOk?: number; firmware?: string
}
export interface State {
  version: string; devices: Device[]; found: Found[]; ccu: boolean
  bridges: BridgeStatus[]
  web: { configured: boolean; error: string; devices: number; lastOk?: number }
  mqtt: { enabled: boolean; port: number; user: string; pass: string; external: boolean; extHost: string; extUser: string; hasExtPass: boolean
    running?: boolean; error?: string; clients?: string[] }
  matter: { url: string; connected: boolean; error: string; nodes: number; sdkVersion?: string }
  settings: { bridgePollSec: number; webPollSec: number; callbackPort: number }
  firewall: { known: boolean; mode: string; needed: number[]; missing: number[] }
}

type Auth = 'unknown' | 'loggedIn' | 'loggedOut'

const KEY = 'nukibridge.sid'
const store = (k: string) => { try { return localStorage.getItem(k) } catch { return null } }
const save = (k: string, v: string | null) => { try { if (v) localStorage.setItem(k, v); else localStorage.removeItem(k) } catch { /* privat */ } }

class Api {
  sid = ''
  auth: Auth = 'unknown'
  state: State | null = null
  connected = true
  private ls = new Set<() => void>()
  private timer = 0

  subscribe = (l: () => void) => { this.ls.add(l); return () => { this.ls.delete(l) } }
  private emit() { this.ls.forEach((l) => l()) }

  async boot() {
    const url = new URLSearchParams(location.search).get('sid')
    const candidates = [url, store(KEY), store('shellybridge.sid'), store('glassdesign.sid')].filter(Boolean).map((s) => s!.replace(/@/g, ''))
    for (const sid of candidates) {
      this.sid = sid
      try {
        await this.refresh()
        save(KEY, sid)
        this.setAuth('loggedIn')
        return
      } catch { /* naechste Sitzung probieren */ }
    }
    this.sid = ''
    this.setAuth('loggedOut')
  }

  private setAuth(a: Auth) {
    this.auth = a
    if (a === 'loggedIn') this.poll()
    else { clearTimeout(this.timer); this.state = null }
    this.emit()
  }

  private poll() {
    clearTimeout(this.timer)
    const wait = document.hidden ? 15000 : 3000
    this.timer = window.setTimeout(async () => {
      try { await this.refresh() } catch { /* Fehler wird angezeigt */ }
      if (this.auth === 'loggedIn') this.poll()
    }, wait)
  }

  async login(user: string, pass: string) {
    const res = await fetch('/api/homematic.cgi', {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, cache: 'no-store',
      body: JSON.stringify({ version: '1.1', method: 'Session.login', params: { username: user, password: pass } }),
    }).catch(() => { throw new Error('Keine Verbindung zur Zentrale.') })
    const json = await res.json().catch(() => ({ error: { message: 'Ungültige Antwort der Zentrale.' } }))
    if (json.error || !json.result) throw new Error(json.error?.code === 501 ? 'Benutzername oder Passwort falsch – oder zu viele offene Sitzungen.' : json.error?.message ?? 'Anmeldung fehlgeschlagen.')
    this.sid = String(json.result)
    await this.refresh()
    save(KEY, this.sid)
    this.setAuth('loggedIn')
  }

  async logout() {
    const sid = this.sid
    save(KEY, null)
    this.sid = ''
    this.setAuth('loggedOut')
    fetch('/api/homematic.cgi', { method: 'POST', body: JSON.stringify({ version: '1.1', method: 'Session.logout', params: { _session_id_: sid } }) }).catch(() => {})
  }

  async call<T = unknown>(path: string, body?: unknown): Promise<T> {
    let res: Response
    try {
      res = await fetch(`api.cgi?path=${encodeURIComponent(path)}&sid=${encodeURIComponent(this.sid)}`, {
        method: body === undefined ? 'GET' : 'POST', cache: 'no-store',
        headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
        body: body === undefined ? undefined : JSON.stringify(body),
      })
    } catch {
      this.setConnected(false)
      throw new Error('Keine Verbindung zur Zentrale.')
    }
    const json = await res.json().catch(() => ({ error: `Ungültige Antwort (HTTP ${res.status})` }))
    if (res.status === 401) {
      if (this.auth === 'loggedIn') { save(KEY, null); this.setAuth('loggedOut') }
      throw new Error(json.error ?? 'Nicht angemeldet')
    }
    this.setConnected(res.status !== 503)
    if (!res.ok || json.error) throw new Error(json.error ?? `HTTP ${res.status}`)
    return json as T
  }

  private setConnected(c: boolean) {
    if (c !== this.connected) { this.connected = c; this.emit() }
  }

  async refresh() {
    this.state = await this.call<State>('/state')
    this.emit()
    return this.state
  }

  /** Aktion ausfuehren und danach sofort neu laden */
  async act<T = unknown>(path: string, body?: unknown) {
    const r = await this.call<T>(path, body ?? {})
    this.refresh().catch(() => {})
    return r
  }

  control(address: string, key: string, value: unknown) {
    return this.act('/control', { address, key, value })
  }

  action(id: string, action: number) {
    return this.act('/action', { id, action })
  }
}

export const api = new Api()
document.addEventListener('visibilitychange', () => { if (!document.hidden && api.auth === 'loggedIn') api.refresh().catch(() => {}) })

export function useApi() {
  const auth = useSyncExternalStore(api.subscribe, () => api.auth)
  const state = useSyncExternalStore(api.subscribe, () => api.state)
  const connected = useSyncExternalStore(api.subscribe, () => api.connected)
  return { auth, state, connected }
}


// ------------------------------------------------------------------ Darstellung

export const SOURCE_NAME: Record<Source, string> = { bridge: 'Nuki Bridge', web: 'Nuki Web', mqtt: 'MQTT', matter: 'Matter' }

export function typeText(t: number): string {
  switch (t) {
    case 0: return 'Smart Lock'
    case 2: return 'Opener'
    case 3: return 'Smart Door'
    case 4: return 'Smart Lock 3.0 / 4. Gen'
    case 5: return 'Smart Lock Ultra / Go / Pro'
    case -1: return 'Matter-Schloss'
  }
  return `Nuki (${t})`
}

const LOCK_TEXT = ['Nicht kalibriert', 'Verriegelt', 'Entriegelt …', 'Entriegelt', 'Verriegelt …', 'Falle gezogen', 'Entriegelt (Lock ’n’ Go)',
  'Öffnet …', 'Startet …', 'Motor blockiert', 'Unbekannt']
const OPENER_TEXT: Record<number, string> = { 0: 'Nicht eingelernt', 1: 'Bereit', 3: 'Ring to Open aktiv', 5: 'Tür geöffnet', 7: 'Öffnet …', 8: 'Startet …' }
export const DOOR_TEXT = ['–', 'Sensor deaktiviert', 'Tür zu', 'Tür offen', 'Unbekannt', 'Kalibriert …', 'Nicht kalibriert', 'Manipuliert']

const ch = (d: Device, i: number) => d.channels[String(i)] ?? {}
const num = (v: unknown) => (typeof v === 'number' ? v : Number(v))

export function lockIndex(d: Device): number | undefined {
  const v = ch(d, 1).LOCK_STATE
  return v === undefined ? undefined : num(v)
}

/** Zustand als Text; kurz = fuer die Liste (ohne Tuer und Dauermodus) */
export function stateText(d: Device, short = false): string {
  if (!d.online) return 'Offline'
  if (d.opener) {
    const v = ch(d, 1).OPENER_STATE
    let t = v === undefined ? '' : (short && num(v) === 3 ? 'Ring to Open' : OPENER_TEXT[num(v)] ?? 'Unbekannt')
    if (!short && ch(d, 2).STATE) t += ' · Dauermodus'
    return t
  }
  const i = lockIndex(d)
  let t = i === undefined ? '' : LOCK_TEXT[i] ?? 'Unbekannt'
  const door = doorText(d)
  if (!short && door) t += ` · ${door}`
  return t
}

/** Tuerzustand (nur zu/offen), sonst leer */
export function doorText(d: Device): string {
  const door = ch(d, 2).DOOR_STATE
  if (d.opener || !d.doorSensor || door === undefined) return ''
  return num(door) === 2 || num(door) === 3 ? DOOR_TEXT[num(door)] : ''
}

export function isLocked(d: Device) {
  const i = lockIndex(d)
  return i === 1 || i === 4
}

export function batteryText(d: Device): string | undefined {
  const m = ch(d, 0)
  if (m.BATTERY_LEVEL !== undefined) return `${num(m.BATTERY_LEVEL)} %${m.BATTERY_CHARGING ? ' · lädt' : ''}`
  if (m.LOW_BAT !== undefined) return m.LOW_BAT ? 'Schwach' : 'OK'
  return undefined
}

export const TRIGGER_TEXT = ['Unbekannt', 'System', 'Von Hand', 'Taste', 'Automatisch', 'Auto-Lock', 'HomeKit/Matter', 'MQTT', 'Keypad', 'Nuki Web']
export const ACTION_TEXT = ['–', 'Entriegeln', 'Verriegeln', 'Öffnen', 'Lock ’n’ Go', 'Lock ’n’ Go + Öffnen', 'Voll verriegeln']

export function ago(ts: number): string {
  if (!ts) return '–'
  const s = Math.max(0, Date.now() / 1000 - ts)
  if (s < 60) return 'gerade eben'
  if (s < 3600) return `vor ${Math.round(s / 60)} min`
  if (s < 86400) return `vor ${Math.round(s / 3600)} h`
  return new Date(ts * 1000).toLocaleString('de-DE')
}

export const goTab = (t: string) => window.dispatchEvent(new CustomEvent('nukibridge:tab', { detail: t }))
