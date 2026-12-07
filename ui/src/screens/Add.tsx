import { useState } from 'react'
import { api, useApi, typeText, goTab, SOURCE_NAME, type Found, type Source } from '../api'
import { Screen, Section, List, Row, Spinner } from '../ui/kit'
import { Icon } from '../ui/icons'
import { useSheet, SheetHeader } from '../ui/sheet'
import { toast, toastError } from '../ui/toast'

const white = { borderColor: 'rgba(255,255,255,0.3)', borderTopColor: '#fff' }
const wide = { width: '100%', justifyContent: 'center', height: 48, borderRadius: 24, marginTop: 12 } as const

function foundIcon(f: Found) {
  return f.type === 2 ? 'bell' : 'lock'
}

function FoundRows({ list, busy, onAdd }: { list: Found[]; busy: string | null; onAdd: (f: Found) => void }) {
  return (
    <>
      {list.map((f) => {
        const key = `${f.source}:${f.id}`
        const here = f.added && f.addedSource === f.source
        const sub = [typeText(f.type), f.source === 'matter' ? `Knoten ${f.node}` : f.id]
        if (f.source === 'mqtt' && f.connected === false) sub.push('getrennt')
        if (f.source === 'matter' && f.available === false) sub.push('nicht erreichbar')
        return (
          <Row key={key} icon={foundIcon(f)} iconBg={here ? 'var(--label3)' : 'var(--orange)'} title={f.name || typeText(f.type)} subtitle={sub.join(' · ')}
            right={here
              ? <span className="t-sub c2" style={{ display: 'flex', alignItems: 'center', gap: 4 }}><Icon name="check" size={16} /> Eingebunden</span>
              : <button className="pill-btn tint" disabled={busy === key} onClick={() => onAdd(f)}>
                  {busy === key ? <Spinner style={white} /> : f.added ? 'Hierüber nutzen' : 'Hinzufügen'}
                </button>} />
        )
      })}
    </>
  )
}

export function AddScreen() {
  const { state } = useApi()
  const { open } = useSheet()
  const [busy, setBusy] = useState<string | null>(null)
  const [searching, setSearching] = useState(false)
  const [bridges, setBridges] = useState<{ id: string; host: string; port: number; added: boolean }[] | null>(null)
  if (!state) return null
  const found = state.found
  const by = (s: Source) => found.filter((f) => f.source === s)

  const add = async (f: Found) => {
    const key = `${f.source}:${f.id}`
    setBusy(key)
    try {
      await api.act('/add', { source: f.source, id: f.id })
      toast(f.added ? `Läuft jetzt über ${SOURCE_NAME[f.source]}` : 'Hinzugefügt – erscheint gleich in der Zentrale')
    } catch (e) { toastError(e) } finally { setBusy(null) }
  }

  const discover = async () => {
    setSearching(true)
    try {
      const r = await api.call<{ bridges: { id: string; host: string; port: number; added: boolean }[] }>('/bridge/discover')
      setBridges(r.bridges)
      if (!r.bridges.length) toast('Keine Bridge gefunden – IP-Adresse eintragen', 'info')
    } catch (e) { toastError(e) } finally { setSearching(false) }
  }

  const connect = (b?: { id: string; host: string; port: number }) =>
    open((close) => <BridgeSheet initial={b} close={close} />)

  const mqtt = state.mqtt
  const ccuHost = location.hostname

  return (
    <Screen title="Hinzufügen">
      <Section title="Nuki Bridge" footer="Die Bridge muss in der Nuki-App die HTTP-API aktiviert haben (Bridge verwalten → „HTTP-API aktivieren“). Rückmeldungen kommen sofort per Callback an die Zentrale.">
        <List>
          {state.bridges.map((b) => (
            <Row key={b.id} icon="antenna" iconBg={b.online ? 'var(--green)' : 'var(--red)'} title={`Bridge ${b.host}`}
              subtitle={b.online ? `${b.devices} ${b.devices === 1 ? 'Gerät' : 'Geräte'}${b.firmware ? ` · Firmware ${b.firmware}` : ''}` : b.error || 'nicht erreichbar'} />
          ))}
          <Row icon="search" iconBg="var(--blue)" title={searching ? 'Suche läuft …' : 'Bridge im Netzwerk suchen'} action
            right={searching ? <Spinner /> : undefined} onClick={searching ? undefined : discover} />
          {bridges?.filter((b) => !b.added && !state.bridges.some((x) => x.id === b.id)).map((b) => (
            <Row key={b.id} icon="antenna" iconBg="var(--teal)" title={`Bridge ${b.host}`} subtitle={`ID ${b.id}`}
              right={<button className="pill-btn tint" onClick={() => connect(b)}>Verbinden</button>} />
          ))}
          <Row icon="plus" iconBg="var(--gray, #8e8e93)" title="Bridge per IP-Adresse verbinden" chevron onClick={() => connect()} />
          <FoundRows list={by('bridge')} busy={busy} onAdd={add} />
        </List>
      </Section>

      <Section title="MQTT (Smart Lock 3.0 Pro, 4. Gen, Ultra, Go)" footer={mqtt.enabled && !mqtt.external
        ? <>In der Nuki-App: Schloss → Einstellungen → Funktionen & Konfiguration → MQTT. Host <b>{ccuHost}</b>, Port <b>{mqtt.port}</b>, Benutzer <b>{mqtt.user}</b>, Passwort siehe Einstellungen. „Sperren erlauben“ einschalten, damit die Zentrale das Schloss bedienen darf.</>
        : 'Schlösser mit WLAN oder Thread verbinden sich direkt mit der Zentrale – ganz ohne Bridge und Cloud.'}>
        <List>
          {!mqtt.enabled
            ? <Row icon="wave" iconBg="var(--purple)" title="MQTT einrichten" subtitle="Eingebauter Broker oder vorhandener Broker" chevron onClick={() => goTab('settings')} />
            : by('mqtt').length === 0
              ? <Row icon="wave" iconBg="var(--purple)" title={<span className="c2">Noch kein Schloss verbunden</span>} subtitle={mqtt.error || (mqtt.running ? 'Broker läuft' : undefined)} />
              : <FoundRows list={by('mqtt')} busy={busy} onAdd={add} />}
        </List>
      </Section>

      <Section title="Matter" footer="Die Schlösser werden im Matter-Server (z. B. dem von Home Assistant) in Betrieb genommen und erscheinen dann hier. Lock ’n’ Go gibt es über Matter nicht.">
        <List>
          {!state.matter.url
            ? <Row icon="link" iconBg="var(--indigo)" title="Matter-Server verbinden" subtitle="Adresse des Matter-Servers eintragen" chevron onClick={() => goTab('settings')} />
            : by('matter').length === 0
              ? <Row icon="link" iconBg="var(--indigo)" title={<span className="c2">{state.matter.connected ? 'Kein Türschloss im Matter-Server' : 'Matter-Server nicht verbunden'}</span>} subtitle={state.matter.error || undefined} />
              : <FoundRows list={by('matter')} busy={busy} onAdd={add} />}
        </List>
      </Section>

      <Section title="Nuki Web (Cloud)" footer="Für Schlösser an anderen Standorten ohne Bridge im Netz der Zentrale. Nuki Web wird regelmäßig abgefragt (Einstellungen), Änderungen kommen daher mit etwas Verzögerung an." style={{ paddingBottom: 24 }}>
        <List>
          {!state.web.configured
            ? <Row icon="cloudSun" iconBg="var(--blue)" title="Nuki Web einrichten" subtitle="API-Token aus web.nuki.io eintragen" chevron onClick={() => goTab('settings')} />
            : by('web').length === 0
              ? <Row icon="cloudSun" iconBg="var(--blue)" title={<span className="c2">Keine Geräte im Konto</span>} subtitle={state.web.error || undefined} />
              : <FoundRows list={by('web')} busy={busy} onAdd={add} />}
        </List>
      </Section>
    </Screen>
  )
}

function BridgeSheet({ initial, close }: { initial?: { id: string; host: string; port: number }; close: () => void }) {
  const [host, setHost] = useState(initial?.host ?? '')
  const [port, setPort] = useState(String(initial?.port ?? 8080))
  const [token, setToken] = useState('')
  const [busy, setBusy] = useState(false)

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    setBusy(true)
    try {
      await api.act('/bridge/add', { id: initial?.id ?? '', host: host.trim(), port: Number(port) || 8080, token: token.trim() })
      toast('Bridge verbunden – Geräte unten auswählen')
      close()
    } catch (err) { toastError(err) } finally { setBusy(false) }
  }

  return (
    <form className="sheet-body" onSubmit={submit}>
      <SheetHeader title="Nuki Bridge verbinden" subtitle={initial ? `Bridge ${initial.host}` : 'per IP-Adresse'} onClose={close} />
      <div className="list glass-thin">
        <label className="row"><span style={{ width: 112, flexShrink: 0 }}>IP-Adresse</span>
          <input className="field" value={host} onChange={(e) => setHost(e.target.value)} placeholder="z. B. 192.168.1.40" inputMode="url" autoCapitalize="none" autoCorrect="off" required />
        </label>
        <label className="row"><span style={{ width: 112, flexShrink: 0 }}>Port</span>
          <input className="field" value={port} onChange={(e) => setPort(e.target.value)} inputMode="numeric" />
        </label>
        <label className="row"><span style={{ width: 112, flexShrink: 0 }}>API-Token</span>
          <input className="field" type="password" value={token} onChange={(e) => setToken(e.target.value)} placeholder="leer = Knopf an der Bridge" autoComplete="new-password" />
        </label>
      </div>
      <div className="t-foot c2" style={{ padding: '8px 16px 0' }}>
        Ohne Token: Nach „Verbinden“ innerhalb von 30 Sekunden den Knopf an der Bridge kurz drücken. Alternativ das Token aus der Nuki-App (Bridge verwalten → HTTP-API) eintragen.
      </div>
      <button className="pill-btn tint" type="submit" disabled={busy || !host.trim()} style={{ ...wide, marginTop: 16 }}>
        {busy ? <><Spinner style={white} /> {token.trim() ? 'Verbinde …' : 'Knopf an der Bridge drücken …'}</> : 'Verbinden'}
      </button>
    </form>
  )
}
