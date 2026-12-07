# CCU Nuki Bridge

**Nuki-Schlösser als echte Geräte in deiner HomeMatic-Zentrale.** Die Bridge bindet Nuki Smart Locks, Opener und Smart Door über die Nuki Bridge, direkt per MQTT, über einen Matter-Server oder über Nuki Web ein und meldet sie der Zentrale wie Homematic-Geräte. Damit stehen sie überall zur Verfügung: in Programmen, Räumen, Gewerken, Favoriten, Skripten und in jeder Oberfläche, die mit der Zentrale spricht. Läuft als Add-on direkt auf der CCU3 und auf OpenCCU.

<p>
  <img src="docs/schloesser.png" width="190" alt="Schlösser">
  <img src="docs/schloss.png" width="190" alt="Schloss bedienen">
  <img src="docs/opener.png" width="190" alt="Opener">
  <img src="docs/schloesser-dark.png" width="190" alt="Dunkelmodus">
</p>

## Funktionen

- **Vier Anbindungen** – pro Schloss frei wählbar:
  - **Nuki Bridge** (lokale HTTP-API): Bridge im Netz finden, per Knopfdruck an der Bridge verbinden, Änderungen kommen sofort per Callback
  - **MQTT** (Smart Lock 3.0 Pro, 4. Generation, Ultra, Go): eingebauter Broker auf der Zentrale – die Schlösser verbinden sich direkt, ganz ohne Bridge und Cloud. Alternativ ein vorhandener Broker
  - **Matter** über einen vorhandenen Matter-Server (z. B. Home Assistant)
  - **Nuki Web** (Cloud) für Schlösser an anderen Standorten
- **Echte CCU-Geräte** mit eigener Schnittstelle „Nuki“: verriegeln, entriegeln, öffnen, Lock ’n’ Go – in der WebUI mit den gewohnten Türschloss-Tasten und in Programmen
- **Opener**: Ring to Open und Dauermodus als Schalter, Türöffner per Taste, **Klingeln als Tastendruck** – z. B. um bei Klingeln eine Nachricht zu senden oder das Licht einzuschalten
- **Türsensor** als Tür-/Fensterkontakt, **Batterie** von Schloss, Keypad und Türsensor als Servicemeldungen der Zentrale
- **Letzte Aktion und Auslöser** (App, Taste, Keypad, Auto-Lock, MQTT …) als Datenpunkte für Programme
- **Firewall**: benötigte Ports mit einem Klick nur fürs Heimnetz freigeben
- Eigene Oberfläche im Glas-Design für Smartphone, Tablet und PC – Hell- und Dunkelmodus

## Unterstützte Geräte

| Gerät | Nuki Bridge | MQTT | Matter | Nuki Web |
|---|:-:|:-:|:-:|:-:|
| Smart Lock 1.0 / 2.0 | ✓ | – | – | ✓ |
| Smart Lock 3.0 / 3.0 Pro | ✓ | ✓ (3.0 Pro) | – | ✓ |
| Smart Lock 4. Generation (Pro) | ✓ | ✓ | ✓ | ✓ |
| Smart Lock Ultra / Go / Pro (5. Gen) | ✓ | ✓ | ✓ | ✓ |
| Opener | ✓ | – | – | ✓ |
| Smart Door | ✓ | – | – | ✓ |
| Keypad, Keypad 2, Door Sensor | über das zugehörige Schloss | | | |

So erscheinen die Geräte in der Zentrale:

| Kanal | Typ | Datenpunkte |
|---|---|---|
| Schloss | `KEYMATIC` | `STATE` (verriegelt/entriegelt), `OPEN`, `STATE_UNCERTAIN`, `LOCK_STATE`, `LOCK_ACTION`, `LAST_ACTION`, `LAST_TRIGGER`, `LAST_AUTH_ID`, `LAST_CODE_ID`, `ERROR` |
| Türsensor | `SHUTTER_CONTACT` | `STATE` (zu/offen), `DOOR_STATE` |
| Opener Ring to Open | `SWITCH` | `STATE`, `OPENER_STATE`, `OPENER_ACTION` |
| Opener Dauermodus | `SWITCH` | `STATE` |
| Opener Türöffner | `DDC` | `STATE` (Tür öffnen) |
| Opener Klingel | `KEY_TRANSCEIVER` | `PRESS_SHORT` |
| Wartung (Kanal 0) | `MAINTENANCE` | `UNREACH`, `LOW_BAT`, `BATTERY_LEVEL`, `BATTERY_CHARGING`, `KEYPAD_LOW_BAT`, `DOOR_SENSOR_LOW_BAT` |

`LOCK_ACTION` nimmt die Nuki-Aktionen an: 1 Entriegeln, 2 Verriegeln, 3 Öffnen, 4 Lock ’n’ Go, 5 Lock ’n’ Go mit Öffnen, 6 Voll verriegeln (4. Gen/Ultra über MQTT und Nuki Web). Die Adressen beginnen mit `NUK`, gefolgt von der Nuki-ID – zum Beispiel `Nuki.NUK1A2B3C4D:1.STATE` in Skripten.

## Installation

1. Die Datei `ccu-nuki-bridge-<version>.tar.gz` unter [Releases](../../releases/latest) herunterladen (nicht entpacken).
2. In der WebUI der Zentrale: **Einstellungen → Systemsteuerung → Zusatzsoftware**, Datei auswählen und **Installieren**. Beim ersten Mal startet die Zentrale danach neu, damit sie die neue Schnittstelle lädt.
3. Aufrufen: `http://<IP-der-Zentrale>/addons/nukibridge/` oder über **Zusatzsoftware → CCU Nuki Bridge → Einstellen**.
4. Mit einem Administrator der Zentrale anmelden und unter **Hinzufügen** die Anbindung wählen.

**Aktualisieren:** neue Version einfach über die alte installieren – Geräte und Einstellungen bleiben erhalten, ein Neustart ist dann nicht nötig.
**Entfernen:** Zusatzsoftware → CCU Nuki Bridge → Deinstallieren. Freigegebene Firewall-Ports werden dabei wieder geschlossen.

### Nuki Bridge

In der Nuki-App unter **Bridge verwalten** die **HTTP-API aktivieren**. In der CCU Nuki Bridge unter **Hinzufügen → Bridge im Netzwerk suchen** (oder IP-Adresse eintragen), **Verbinden** tippen und innerhalb von 30 Sekunden den Knopf an der Bridge kurz drücken. Danach die Schlösser und Opener der Bridge auswählen. Die Bridge meldet jede Änderung sofort an die Zentrale (Port 8721).

### MQTT

Unter **Einstellungen → MQTT** den eingebauten Broker einschalten; Benutzer und Passwort werden angezeigt. In der Nuki-App: **Schloss → Einstellungen → Funktionen & Konfiguration → MQTT** – Host ist die IP-Adresse der Zentrale, Port 1883, dazu Benutzer und Passwort. **„Sperren erlauben“** einschalten, damit die Zentrale das Schloss bedienen darf. Das Schloss erscheint dann unter **Hinzufügen → MQTT**.
Läuft schon ein Broker (z. B. Mosquitto), kann die Bridge stattdessen diesen verwenden.

### Matter

Das Schloss im vorhandenen Matter-Server in Betrieb nehmen (z. B. im Matter-Add-on von Home Assistant). Unter **Einstellungen → Matter** die Adresse des Servers eintragen, z. B. `ws://192.168.1.10:5580/ws`. Alle Türschlösser des Servers erscheinen unter **Hinzufügen → Matter**. Über Matter gibt es kein Lock ’n’ Go.

### Nuki Web

Unter [web.nuki.io](https://web.nuki.io) → **API** ein API-Token mit den Rechten zum Ansehen und Bedienen der Smart Locks erzeugen und unter **Einstellungen → Nuki Web** eintragen. Nuki Web wird regelmäßig abgefragt (Standard 30 Sekunden), Änderungen kommen daher mit etwas Verzögerung an.

### Firewall

Steht die Firewall der Zentrale auf „eingeschränkt“, zeigt die Bridge unter **Einstellungen** an, welche Ports gesperrt sind (Callback der Nuki Bridge 8721, MQTT 1883), und gibt sie auf Wunsch frei – nur fürs Heimnetz, wie unter Systemsteuerung → Firewall → Port-Freigabe.

## Voraussetzungen

- HomeMatic CCU3 oder OpenCCU (Raspberry Pi, x86/VM) mit Firmware 3.x
- je nach Anbindung: Nuki Bridge mit aktivierter HTTP-API, Schloss mit MQTT-Unterstützung, ein Matter-Server oder ein Nuki-Web-Konto
- Für die Oberfläche ein aktueller Browser (Safari, Chrome, Firefox, Edge)

## Technik

Die Bridge ist ein kleines Programm in Go ohne Abhängigkeiten. Sie meldet sich bei der Logikschicht der Zentrale als eigene Schnittstelle (`Nuki`, XML-RPC auf `127.0.0.1:2062`) an – so wie die Funk-Schnittstellen von Homematic und Homematic IP. Mit den Geräten spricht sie über die Nuki Bridge HTTP-API (Token gehasht übertragen), MQTT 3.1.1/5 (eigener Broker oder vorhandener Broker), die WebSocket-Schnittstelle des Matter-Servers und die Nuki Web API. Die Oberfläche (React, TypeScript, Vite) nutzt die Anmeldung der Zentrale; nur Administratoren können Geräte verwalten. Nach außen offen sind nur der Callback-Port für die Nuki Bridge und – falls eingeschaltet – der MQTT-Broker mit Benutzer und Passwort.

```
addon/        update_script, rc.d-Skript, CGI und Firewall-Hilfe für die Zentrale
bridge/       Dienst (Go)
ui/           Oberfläche (React)
tools/        Nuki-Simulator für Tests ohne echte Geräte
```

## Selbst bauen

Benötigt Go 1.22 und Node.js 20 oder neuer.

```sh
cd ui && npm ci && cd ..
sh build-addon.sh         # erzeugt ccu-nuki-bridge-<version>.tar.gz
```

Das Paket enthält das Programm für ARM (CCU3, Raspberry Pi 32 Bit), ARM64 (Raspberry Pi 64 Bit) und x86-64; bei der Installation wird das passende ausgewählt.

Zum Testen ohne echte Geräte simuliert `tools/nukisim` eine Nuki Bridge mit Smart Lock und Opener, die Bridge-Suche, Nuki Web, zwei MQTT-Schlösser und einen Matter-Server:

```sh
cd tools/nukisim && go run . -mqttpass <Passwort des Brokers>
```

## Lizenz

[MIT](LICENSE)

Nuki ist eine Marke der Nuki Home Solutions GmbH. HomeMatic und Homematic IP sind Marken der eQ-3 AG. Matter ist eine Marke der Connectivity Standards Alliance. Dieses Projekt ist unabhängig und steht in keiner Verbindung zu diesen Unternehmen.

---

**English:** CCU Nuki Bridge integrates Nuki Smart Locks, Opener and Smart Door into HomeMatic CCU3 and OpenCCU as native CCU devices, usable in programs, rooms and every CCU interface. Devices can be connected via the Nuki Bridge HTTP API (with instant callbacks), directly via MQTT (built-in broker on the CCU or an existing broker), through an existing Matter server, or via the Nuki Web API. Download the `.tar.gz` from Releases, install it under *Settings → Control panel → Additional software*, then open `http://<ccu>/addons/nukibridge/`.
