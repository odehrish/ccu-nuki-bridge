import { useEffect, useState } from 'react'
import { api, useApi, ago, type BridgeStatus } from '../api'
import { Screen, Section, List, Row, Switch, Stepper, Spinner, Segmented } from '../ui/kit'
import { useConfirm } from '../ui/sheet'
import { toast, toastError } from '../ui/toast'
import { BrandIcon } from './Login'

declare const __APP_VERSION__: string

const white = { borderColor: 'rgba(255,255,255,0.3)', borderTopColor: '#fff' }
const wide = { width: '100%', justifyContent: 'center', height: 48, borderRadius: 24, marginTop: 12 } as const
const mono = { fontFamily: 'ui-monospace, Menlo, monospace', fontSize: 14, userSelect: 'all' as const }
const copy = (t: string) => navigator.clipboard?.writeText(t).then(() => toast('Kopiert'), () => toast('Bitte manuell kopieren', 'info'))

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return <label className="row"><span style={{ width: 112, flexShrink: 0 }}>{label}</span>{children}</label>
}

export function SettingsScreen() {
  const { state } = useApi()
  const confirm = useConfirm()
  // Nuki Web
  const [webToken, setWebToken] = useState('')
  const [savingWeb, setSavingWeb] = useState(false)
  // MQTT
  const [mqttMode, setMqttMode] = useState<'builtin' | 'external'>('builtin')
  const [mqttPort, setMqttPort] = useState('1883')
  const [mqttUser, setMqttUser] = useState('nuki')
  const [extHost, setExtHost] = useState('')
  const [extUser, setExtUser] = useState('')
  const [extPass, setExtPass] = useState('')
  const [savingMqtt, setSavingMqtt] = useState(false)
  const [showPass, setShowPass] = useState(false)
  // Matter
  const [matterUrl, setMatterUrl] = useState('')
  const [savingMatter, setSavingMatter] = useState(false)
  const [fwBusy, setFwBusy] = useState(false)

  const m = state?.mqtt
  useEffect(() => {
    if (!m) return
    setMqttMode(m.external ? 'external' : 'builtin')
    setMqttPort(String(m.port))
    setMqttUser(m.user)
    setExtHost(m.extHost)
    setExtUser(m.extUser)
  }, [m?.external, m?.port, m?.user, m?.extHost, m?.extUser])
  useEffect(() => { if (state) setMatterUrl(state.matter.url) }, [state?.matter.url])
  if (!state || !m) return null
  const web = state.web
  const fw = state.firewall
  const set = state.settings

  const saveWeb = async (e: React.FormEvent) => {
    e.preventDefault()
    setSavingWeb(true)
    try {
      await api.act('/web', { token: webToken.trim(), keepToken: !webToken.trim() })
      setWebToken('')
      toast('Nuki Web verbunden')
    } catch (err) { toastError(err) } finally { setSavingWeb(false) }
  }
  const removeWeb = async () => {
    if (!await confirm({ title: 'Nuki Web trennen?', message: 'Über Nuki Web eingebundene Schlösser sind danach nicht mehr erreichbar.', confirm: 'Trennen', destructive: true })) return
    api.act('/web', { token: '' }).then(() => toast('Getrennt'), toastError)
  }

  const saveMqtt = async (enabled: boolean, extra: Record<string, unknown> = {}) => {
    setSavingMqtt(true)
    try {
      await api.act('/mqtt', {
        enabled, external: mqttMode === 'external', port: Number(mqttPort) || 1883, user: mqttUser.trim(),
        extHost: extHost.trim(), extUser: extUser.trim(), extPass, ...extra,
      })
      setExtPass('')
      toast(enabled ? 'MQTT gespeichert' : 'MQTT ausgeschaltet')
    } catch (err) { toastError(err) } finally { setSavingMqtt(false) }
  }

  const saveMatter = async (e: React.FormEvent) => {
    e.preventDefault()
    setSavingMatter(true)
    try { await api.act('/matter', { url: matterUrl.trim() }); toast(matterUrl.trim() ? 'Matter-Server gespeichert' : 'Matter getrennt') } catch (err) { toastError(err) } finally { setSavingMatter(false) }
  }

  const removeBridge = async (b: BridgeStatus) => {
    if (!await confirm({ title: `Bridge ${b.host} entfernen?`, message: 'Alle Geräte dieser Bridge werden auch aus der Zentrale gelöscht.', confirm: 'Entfernen', destructive: true })) return
    api.act('/bridge/remove', { id: b.id }).then(() => toast('Bridge entfernt'), toastError)
  }

  const openFirewall = async () => {
    setFwBusy(true)
    try { await api.act('/firewall/open'); toast('Ports freigegeben') } catch (e) { toastError(e) } finally { setFwBusy(false) }
  }

  const setPoll = (key: 'bridgePollSec' | 'webPollSec', n: number) => api.act('/settings', { [key]: Math.min(3600, Math.max(10, n)) }).catch(toastError)

  return (
    <Screen title="Einstellungen">
      {fw.needed.length > 0 && (
        <Section title="Firewall der Zentrale" footer={`Die Bridge meldet Änderungen an Port ${set.callbackPort}, die Schlösser verbinden sich per MQTT mit Port ${m.port}. Freigegeben wird nur für das Heimnetz (Einstellungen → Systemsteuerung → Firewall → „Port-Freigabe“).`}>
          <List>
            {fw.missing.length > 0 ? (
              <Row icon="warn" iconBg="var(--orange)" title={`Port ${fw.missing.join(', ')} gesperrt`} subtitle={`Firewall-Modus ${fw.mode === 'RESTRICTIVE' ? 'eingeschränkt' : fw.mode || 'unbekannt'}`}
                right={<button className="pill-btn tint" disabled={fwBusy} onClick={openFirewall}>{fwBusy ? <Spinner style={white} /> : 'Freigeben'}</button>} />
            ) : (
              <Row icon="check" iconBg="var(--green)" title="Ports freigegeben" detail={fw.needed.join(', ')} />
            )}
          </List>
        </Section>
      )}

      <Section title="Nuki Bridge" footer="Neue Bridges verbindest du unter „Hinzufügen“. Die Bridge wird zusätzlich regelmäßig abgefragt – falls eine Rückmeldung verloren geht.">
        <List>
          {state.bridges.length === 0 && <Row title={<span className="c2">Keine Bridge verbunden</span>} />}
          {state.bridges.map((b) => (
            <Row key={b.id} icon="antenna" iconBg={b.online ? 'var(--green)' : 'var(--red)'} title={`Bridge ${b.host}:${b.port}`}
              subtitle={!b.online ? (b.error || 'nicht erreichbar') : b.callbackError ? `Rückmeldung: ${b.callbackError}` : `${b.callbackSeen ? 'Rückmeldungen kommen an' : 'Rückmeldung eingerichtet'}${b.lastOk ? ` · abgefragt ${ago(b.lastOk)}` : ''}`}
              right={<button className="pill-btn" style={{ background: 'var(--fill3)', color: 'var(--red)' }} onClick={() => removeBridge(b)}>Entfernen</button>} />
          ))}
          <Row title="Abfrageintervall" detail={`${set.bridgePollSec} s`} right={<Stepper onMinus={() => setPoll('bridgePollSec', set.bridgePollSec - 10)} onPlus={() => setPoll('bridgePollSec', set.bridgePollSec + 10)} />} />
        </List>
      </Section>

      <Section title="MQTT" footer={mqttMode === 'builtin'
        ? 'Der eingebaute Broker läuft auf der Zentrale. Die Schlösser verbinden sich direkt mit ihr (nur im Heimnetz, ohne Verschlüsselung – so wie es Nuki vorsieht).'
        : 'Vorhandenen Broker nutzen (z. B. Mosquitto). Die Bridge abonniert dort nuki/# und sendet Befehle an nuki/<ID>/lockAction.'}>
        <List>
          <Row title="MQTT verwenden" right={<Switch on={m.enabled} onChange={(on) => saveMqtt(on)} label="MQTT" />} />
          {m.enabled && (
            <>
              <div className="row"><Segmented value={mqttMode} onChange={setMqttMode} options={[{ value: 'builtin', label: 'Eingebauter Broker' }, { value: 'external', label: 'Vorhandener Broker' }]} /></div>
              {mqttMode === 'builtin' ? (
                <>
                  <Field label="Port"><input className="field" value={mqttPort} onChange={(e) => setMqttPort(e.target.value)} inputMode="numeric" /></Field>
                  <Field label="Benutzer"><input className="field" value={mqttUser} onChange={(e) => setMqttUser(e.target.value)} autoCapitalize="none" autoCorrect="off" maxLength={32} /></Field>
                  <Row title="Passwort" detail={<span style={mono}>{showPass ? m.pass : '••••••••••••'}</span>}
                    right={<span style={{ display: 'flex', gap: 6 }}>
                      <button className="pill-btn" style={{ background: 'var(--fill3)' }} onClick={() => setShowPass(!showPass)}>{showPass ? 'Verbergen' : 'Zeigen'}</button>
                      <button className="pill-btn" style={{ background: 'var(--fill3)' }} onClick={() => copy(m.pass)}>Kopieren</button>
                    </span>} />
                  <Row title="Neues Passwort erzeugen" action onClick={async () => {
                    if (await confirm({ title: 'Neues Passwort erzeugen?', message: 'Alle Schlösser müssen danach in der Nuki-App mit dem neuen Passwort verbunden werden.', confirm: 'Erzeugen' })) saveMqtt(true, { newPass: true })
                  }} />
                  <Row title="Status" detail={m.error ? <span style={{ color: 'var(--red)' }}>{m.error}</span> : m.running ? `läuft · ${m.clients?.length ?? 0} verbunden` : 'gestoppt'} />
                </>
              ) : (
                <>
                  <Field label="Broker"><input className="field" value={extHost} onChange={(e) => setExtHost(e.target.value)} placeholder="z. B. 192.168.1.10:1883" inputMode="url" autoCapitalize="none" autoCorrect="off" /></Field>
                  <Field label="Benutzer"><input className="field" value={extUser} onChange={(e) => setExtUser(e.target.value)} placeholder="optional" autoCapitalize="none" autoCorrect="off" /></Field>
                  <Field label="Passwort"><input className="field" type="password" value={extPass} onChange={(e) => setExtPass(e.target.value)} placeholder={m.hasExtPass ? 'unverändert' : 'optional'} autoComplete="new-password" /></Field>
                  {m.external && <Row title="Status" detail={m.error ? <span style={{ color: 'var(--red)' }}>{m.error}</span> : m.running ? 'verbunden' : 'verbinde …'} />}
                </>
              )}
            </>
          )}
        </List>
        {m.enabled && (
          <button className="pill-btn tint" disabled={savingMqtt || (mqttMode === 'external' && !extHost.trim())} style={wide} onClick={() => saveMqtt(true)}>
            {savingMqtt ? <Spinner style={white} /> : 'Speichern'}
          </button>
        )}
      </Section>

      <Section title="Matter" footer="Adresse des vorhandenen Matter-Servers (python-matter-server, z. B. das Matter-Add-on von Home Assistant). Standard-Port ist 5580.">
        <form onSubmit={saveMatter}>
          <div className="list glass-thin">
            <Field label="Server"><input className="field" value={matterUrl} onChange={(e) => setMatterUrl(e.target.value)} placeholder="ws://192.168.1.10:5580/ws" inputMode="url" autoCapitalize="none" autoCorrect="off" /></Field>
            {state.matter.url && <Row title="Status" detail={state.matter.connected ? `verbunden · ${state.matter.nodes} Knoten` : <span style={{ color: 'var(--red)' }}>{state.matter.error || 'nicht verbunden'}</span>} />}
          </div>
          <button className="pill-btn tint" type="submit" disabled={savingMatter || matterUrl.trim() === state.matter.url} style={wide}>
            {savingMatter ? <Spinner style={white} /> : 'Speichern'}
          </button>
        </form>
      </Section>

      <Section title="Nuki Web" footer="Token erzeugen unter web.nuki.io → Menü → API → „API-Token generieren“ mit den Rechten zum Ansehen und Bedienen der Smart Locks. Das Token gilt für das ganze Konto – behandle es wie ein Passwort.">
        <form onSubmit={saveWeb}>
          <div className="list glass-thin">
            <Field label="API-Token"><input className="field" type="password" value={webToken} onChange={(e) => setWebToken(e.target.value)} placeholder={web.configured ? 'unverändert' : 'Token einfügen'} autoComplete="new-password" /></Field>
            {web.configured && <Row title="Status" detail={web.error ? <span style={{ color: 'var(--red)' }}>{web.error}</span> : web.lastOk ? `verbunden, ${ago(web.lastOk)}` : 'eingerichtet'} />}
            {web.configured && <Row title="Abfrageintervall" detail={`${set.webPollSec} s`} right={<Stepper onMinus={() => setPoll('webPollSec', set.webPollSec - 10)} onPlus={() => setPoll('webPollSec', set.webPollSec + 10)} />} />}
          </div>
          <button className="pill-btn tint" type="submit" disabled={savingWeb || !webToken.trim()} style={wide}>
            {savingWeb ? <Spinner style={white} /> : 'Verbinden'}
          </button>
        </form>
        {web.configured && <div className="list glass-thin" style={{ marginTop: 12 }}><Row title="Nuki Web trennen" destructive action onClick={removeWeb} /></div>}
      </Section>

      <Section title="Zentrale">
        <List>
          <Row title="Logikschicht verbunden" detail={state.ccu ? 'Ja' : <span style={{ color: 'var(--orange)' }}>Nein – Zentrale neu starten</span>} />
          <Row title="Alle Geräte neu an die Zentrale melden" action onClick={() => api.act('/resync').then(() => toast('Geräte werden neu gemeldet'), toastError)} />
        </List>
      </Section>

      <Section style={{ paddingBottom: 30 }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 14, padding: '6px 16px 14px' }}>
          <BrandIcon size={52} />
          <div>
            <div className="t-headline">CCU Nuki Bridge</div>
            <div className="t-sub c2">Version {state.version} · Oberfläche {__APP_VERSION__}</div>
          </div>
        </div>
        <List>
          <Row title="Abmelden" destructive action onClick={() => api.logout()} />
        </List>
      </Section>
    </Screen>
  )
}
