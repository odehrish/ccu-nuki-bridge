import { useState } from 'react'
import { motion } from 'motion/react'
import { api, useApi, ago, stateText, doorText, isLocked, batteryText, typeText, goTab, lockIndex, SOURCE_NAME, DOOR_TEXT, TRIGGER_TEXT, ACTION_TEXT, type Device, type Source } from '../api'
import { Screen, Section, List, Row, Switch, Empty, Spinner } from '../ui/kit'
import { Icon } from '../ui/icons'
import { useSheet, useConfirm, SheetHeader } from '../ui/sheet'
import { toast, toastError } from '../ui/toast'
import { springDefault, haptic } from '../ui/physics'

const GROUPS: { source: Source; title: string }[] = [
  { source: 'bridge', title: 'Nuki Bridge' },
  { source: 'mqtt', title: 'MQTT' },
  { source: 'matter', title: 'Matter' },
  { source: 'web', title: 'Nuki Web' },
]

const v = (d: Device, i: number, k: string) => d.channels[String(i)]?.[k]

function deviceIcon(d: Device) {
  if (d.opener) return 'bell'
  return isLocked(d) ? 'lock' : 'lockOpen'
}
function deviceColor(d: Device) {
  if (!d.online) return 'var(--label3)'
  if (d.opener) return v(d, 1, 'STATE') ? 'var(--orange)' : 'var(--indigo, #5856d6)'
  const i = lockIndex(d)
  if (i === 9 || i === 0) return 'var(--red)'
  return isLocked(d) ? 'var(--green)' : 'var(--orange)'
}

export function sourceLine(d: Device, bridges: { id: string; host: string }[]) {
  if (d.source === 'bridge') {
    const b = bridges.find((x) => x.id === d.bridgeId)
    return b ? `Nuki Bridge ${b.host}` : 'Nuki Bridge'
  }
  return SOURCE_NAME[d.source]
}

export function DevicesScreen() {
  const { state } = useApi()
  const { open } = useSheet()
  const [busy, setBusy] = useState(false)
  if (!state) return null
  const devs = state.devices
  const offline = devs.filter((d) => !d.online).length
  const fw = state.firewall

  const reload = async () => {
    setBusy(true)
    try { await api.act('/refresh') } catch (e) { toastError(e) } finally { setBusy(false) }
  }

  return (
    <Screen title="Nuki" right={
      <button className="circle-btn glass" onClick={reload} aria-label="Aktualisieren">{busy ? <Spinner /> : <Icon name="refresh" size={20} />}</button>
    }>
      {(!state.ccu || fw.missing.length > 0) && (
        <Section>
          <List>
            {!state.ccu && <Row icon="warn" iconBg="var(--orange)" title="Zentrale noch nicht verbunden" subtitle="Nach der Installation die Zentrale einmal neu starten." />}
            {fw.missing.length > 0 && <Row icon="warn" iconBg="var(--orange)" title="Firewall blockiert Rückmeldungen" subtitle={`Port ${fw.missing.join(' und ')} freigeben`} chevron onClick={() => goTab('settings')} />}
          </List>
        </Section>
      )}
      {devs.length === 0 ? (
        <Empty icon="lock" title="Noch keine Nuki-Geräte" text="Verbinde eine Nuki Bridge, Nuki Web, MQTT oder einen Matter-Server und wähle dann deine Schlösser aus.">
          <button className="pill-btn tint" style={{ marginTop: 16 }} onClick={() => goTab('add')}>Gerät hinzufügen</button>
        </Empty>
      ) : (
        <>
          <div className="t-sub c2" style={{ padding: '0 20px 6px' }}>
            {devs.length} {devs.length === 1 ? 'Gerät' : 'Geräte'}{offline > 0 && <span style={{ color: 'var(--red)' }}> · {offline} offline</span>}
          </div>
          {GROUPS.map((g) => {
            const list = devs.filter((d) => d.source === g.source)
            if (!list.length) return null
            return (
              <Section key={g.source} title={g.title}>
                <List>
                  {list.map((d) => (
                    <Row key={d.id} icon={deviceIcon(d)} iconBg={deviceColor(d)} title={d.name || typeText(d.type)}
                      subtitle={[d.online && doorText(d), d.online && d.opener && v(d, 2, 'STATE') && 'Dauermodus', d.model || typeText(d.type)].filter(Boolean).join(' · ')}
                      detail={<span style={{ color: d.online ? undefined : 'var(--red)' }}>{stateText(d, true)}</span>} chevron
                      onClick={() => open((close) => <DeviceSheet id={d.id} close={close} />)} />
                  ))}
                </List>
              </Section>
            )
          })}
          <div className="t-foot c2" style={{ padding: '4px 20px 24px' }}>
            Alle Schlösser stehen in der Zentrale als normale Geräte bereit – für Programme, Räume, Gewerke und Favoriten.
          </div>
        </>
      )}
    </Screen>
  )
}

function BigButton({ icon, label, onClick, color, disabled, busy }: { icon: string; label: string; onClick: () => void; color: string; disabled?: boolean; busy?: boolean }) {
  return (
    <motion.button whileTap={{ scale: 0.94 }} transition={springDefault} disabled={disabled} onClick={onClick}
      style={{ display: 'flex', flexDirection: 'column', alignItems: 'center', gap: 8, padding: '14px 6px 12px', borderRadius: 22, background: 'var(--fill3)', opacity: disabled ? 0.45 : 1 }}>
      <span style={{ width: 48, height: 48, borderRadius: 24, display: 'grid', placeItems: 'center', background: color, color: '#fff' }}>
        {busy ? <Spinner style={{ borderColor: 'rgba(255,255,255,0.3)', borderTopColor: '#fff' }} /> : <Icon name={icon} size={26} />}
      </span>
      <span className="t-foot" style={{ fontWeight: 600, textAlign: 'center' }}>{label}</span>
    </motion.button>
  )
}

function DeviceSheet({ id, close }: { id: string; close: () => void }) {
  const { state } = useApi()
  const confirm = useConfirm()
  const [busy, setBusy] = useState<number | null>(null)
  const d = state?.devices.find((x) => x.id === id)
  if (!state || !d) return <div className="sheet-body"><SheetHeader title="Gerät entfernt" onClose={close} /></div>
  const m = d.channels['0'] ?? {}

  const act = async (n: number, label: string, ask?: string) => {
    if (ask && !await confirm({ title: ask, message: 'Die Tür lässt sich danach ohne Schlüssel aufdrücken.', confirm: label })) return
    setBusy(n)
    haptic()
    try { await api.action(d.id, n); toast(`${label} gesendet`) } catch (e) { toastError(e) } finally { setBusy(null) }
  }
  const control = (ch: number, key: string, value: unknown) => api.control(`${d.address}:${ch}`, key, value).catch(toastError)
  const remove = async () => {
    if (!await confirm({ title: `„${d.name}“ entfernen?`, message: 'Das Gerät wird auch aus der Zentrale gelöscht; Programme, die es verwenden, müssen angepasst werden.', confirm: 'Entfernen', destructive: true })) return
    try { await api.act('/remove', { id: d.id }); toast('Entfernt'); close() } catch (e) { toastError(e) }
  }

  const off = !d.online
  const lastAction = v(d, 1, 'LAST_ACTION')
  const trigger = v(d, 1, 'LAST_TRIGGER')
  const door = v(d, 2, 'DOOR_STATE')

  return (
    <div className="sheet-body">
      <SheetHeader title={d.name || typeText(d.type)} subtitle={`${d.model || typeText(d.type)} · ${sourceLine(d, state.bridges)}`} onClose={close} />
      {off && (
        <div className="list glass-thin" style={{ marginBottom: 16 }}>
          <Row icon="warn" iconBg="var(--red)" title="Nicht erreichbar" subtitle={d.error || `Zuletzt gemeldet ${ago(d.lastSeen)}`} />
        </div>
      )}

      <div style={{ display: 'flex', alignItems: 'center', gap: 14, padding: '4px 6px 16px' }}>
        <span style={{ width: 60, height: 60, borderRadius: 30, display: 'grid', placeItems: 'center', background: deviceColor(d), color: '#fff' }}>
          <Icon name={deviceIcon(d)} size={32} />
        </span>
        <div>
          <div className="t-title2" style={{ fontWeight: 700 }}>{stateText(d) || '–'}</div>
          {v(d, 1, 'STATE_UNCERTAIN') === true && <div className="t-sub c2">Zustand wird gerade aktualisiert …</div>}
          {v(d, 1, 'ERROR') === 2 && <div className="t-sub" style={{ color: 'var(--red)' }}>Motor blockiert – bitte Tür prüfen</div>}
        </div>
      </div>

      {d.opener ? (
        <>
          <div style={{ display: 'grid', gridTemplateColumns: '1fr', gap: 10, marginBottom: 16 }}>
            <BigButton icon="door" label="Tür öffnen (Summer)" color="var(--orange)" disabled={off} busy={busy === 3} onClick={() => act(3, 'Öffnen')} />
          </div>
          <div className="list glass-thin" style={{ marginBottom: 16 }}>
            <Row icon="bell" iconBg="var(--indigo, #5856d6)" title="Ring to Open" subtitle="Nächstes Klingeln öffnet die Tür"
              right={<Switch on={!!v(d, 1, 'STATE')} disabled={off} onChange={(on) => control(1, 'STATE', on)} label="Ring to Open" />} />
            <Row icon="door" iconBg="var(--teal, #30b0c7)" title="Dauermodus" subtitle="Jedes Klingeln öffnet die Tür"
              right={<Switch on={!!v(d, 2, 'STATE')} disabled={off} onChange={(on) => control(2, 'STATE', on)} label="Dauermodus" />} />
            <Row icon="button" iconBg="var(--gray, #8e8e93)" title="Klingel" subtitle="Löst „Tastendruck kurz“ in der Zentrale aus"
              right={<button className="pill-btn" style={{ background: 'var(--fill3)' }} onClick={async () => { await control(4, 'PRESS_SHORT', true); toast('Klingel-Ereignis gesendet') }}>Testen</button>} />
          </div>
        </>
      ) : (
        <>
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr 1fr', gap: 10, marginBottom: 10 }}>
            <BigButton icon="lock" label="Verriegeln" color="var(--green)" disabled={off} busy={busy === 2} onClick={() => act(2, 'Verriegeln')} />
            <BigButton icon="lockOpen" label="Entriegeln" color="var(--orange)" disabled={off} busy={busy === 1} onClick={() => act(1, 'Entriegeln')} />
            <BigButton icon="door" label="Öffnen" color="var(--red)" disabled={off} busy={busy === 3} onClick={() => act(3, 'Öffnen', 'Tür öffnen (Falle ziehen)?')} />
          </div>
          {d.source !== 'matter' && (
            <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 10, marginBottom: 16 }}>
              <button className="pill-btn" disabled={off} style={{ justifyContent: 'center', background: 'var(--fill3)', height: 44, borderRadius: 22 }} onClick={() => act(4, 'Lock ’n’ Go')}>
                {busy === 4 ? <Spinner /> : 'Lock ’n’ Go'}
              </button>
              {(d.type === 4 || d.type === 5) && d.source !== 'bridge' ? (
                <button className="pill-btn" disabled={off} style={{ justifyContent: 'center', background: 'var(--fill3)', height: 44, borderRadius: 22 }} onClick={() => act(6, 'Voll verriegeln')}>
                  {busy === 6 ? <Spinner /> : 'Voll verriegeln'}
                </button>
              ) : (
                <button className="pill-btn" disabled={off} style={{ justifyContent: 'center', background: 'var(--fill3)', height: 44, borderRadius: 22 }} onClick={() => act(5, 'Lock ’n’ Go + Öffnen', 'Öffnen und danach verriegeln?')}>
                  {busy === 5 ? <Spinner /> : 'Lock ’n’ Go + Öffnen'}
                </button>
              )}
            </div>
          )}
          {(d.doorSensor || lastAction !== undefined) && (
            <div className="list glass-thin" style={{ marginBottom: 16 }}>
              {d.doorSensor && <Row icon="door" iconBg="var(--teal, #30b0c7)" title="Türsensor" detail={door === undefined ? '–' : DOOR_TEXT[Number(door)] ?? '–'} />}
              {lastAction !== undefined && Number(lastAction) > 0 && (
                <Row icon="automation" iconBg="var(--gray, #8e8e93)" title="Letzte Aktion"
                  detail={`${ACTION_TEXT[Number(lastAction)] ?? '–'}${trigger !== undefined ? ` · ${TRIGGER_TEXT[Number(trigger)] ?? ''}` : ''}`} />
              )}
            </div>
          )}
        </>
      )}

      <div className="section-head" style={{ padding: '4px 4px 6px' }}><h2 className="t-title3">In der Zentrale</h2></div>
      <div className="list glass-thin">
        <Row title="Adresse" detail={<span style={{ userSelect: 'all' }}>{d.address}</span>} />
        <Row title="Gerätetyp" detail={d.hmType} />
      </div>
      <div className="t-foot c2" style={{ padding: '6px 16px 16px' }}>
        {d.opener
          ? 'In Programmen: „Ring to Open“ und „Dauermodus“ als Schalter, „Türöffner“ zum Öffnen, „Klingel“ als Taster (Tastendruck kurz) – z. B. um bei Klingeln eine Nachricht zu senden.'
          : 'In Programmen: Schaltzustand „verriegelt/entriegelt“, „Tür öffnen“, LOCK_ACTION für Lock ’n’ Go sowie LOCK_STATE, LAST_ACTION und LAST_TRIGGER als Bedingungen.'}
      </div>

      <div className="section-head" style={{ padding: '4px 4px 6px' }}><h2 className="t-title3">Gerät</h2></div>
      <div className="list glass-thin" style={{ marginBottom: 16 }}>
        <Row title="Anbindung" detail={sourceLine(d, state.bridges)} />
        <Row title={d.source === 'matter' ? 'Matter-Knoten' : 'Nuki-ID'} detail={d.source === 'matter' ? d.matterNode : d.id} />
        {d.fw && <Row title="Firmware" detail={d.fw} />}
        {batteryText(d) && <Row title="Batterie" detail={<span style={{ color: m.LOW_BAT ? 'var(--red)' : undefined }}>{batteryText(d)}</span>} />}
        {d.keypad && <Row title="Keypad-Batterie" detail={<span style={{ color: m.KEYPAD_LOW_BAT ? 'var(--red)' : undefined }}>{m.KEYPAD_LOW_BAT ? 'Schwach' : 'OK'}</span>} />}
        {d.doorSensor && m.DOOR_SENSOR_LOW_BAT !== undefined && <Row title="Türsensor-Batterie" detail={<span style={{ color: m.DOOR_SENSOR_LOW_BAT ? 'var(--red)' : undefined }}>{m.DOOR_SENSOR_LOW_BAT ? 'Schwach' : 'OK'}</span>} />}
        <Row title="Zuletzt gemeldet" detail={ago(d.lastSeen)} />
      </div>

      <div className="list glass-thin" style={{ marginBottom: 8 }}>
        <Row title="Gerät entfernen" destructive action onClick={remove} />
      </div>
    </div>
  )
}
