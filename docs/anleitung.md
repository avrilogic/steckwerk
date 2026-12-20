# Anleitung

Beispiel: der Pi `3dp1` am Drucker und die VM `klippercmd` mit Klipper.

## Was wo läuft

| Anschluss auf der VM | Wofür | Schutz |
| --- | --- | --- |
| 7240 | Steuerung der Agenten | TLS, Token je Agent, Agent prüft den Schlüssel des Servers |
| 7241 | USB-Daten | Anmeldung je Verbindung, danach **unverschlüsselt**: nur im eigenen Netz |
| 7242 | Weboberfläche | Passwort, aber HTTP |
| 7243 | Moonraker | nur auf der VM selbst erreichbar |

Ab 0.3.0 gibt es auf der VM außerdem den Socket `/run/steckwerk/control.sock`. Über ihn
können Programme von root die Geräte ohne Passwort sehen und bedienen, zum Beispiel der
Agent von edgegate. Was er kann, steht in [architecture.md](architecture.md#the-control-socket).
Abschalten: `STECKWERK_CONTROL_SOCKET=` in `/etc/default/steckwerk`.

Der Pi öffnet keinen Anschluss. `usbipd` (3240, ohne jede Anmeldung) wird nicht mehr
gebraucht.

Mit HTTPS über edgegate: `https://steckwerk.mgmt`, nur im LAN (Host `steckwerk`,
Zertifikat der internen CA, DNS-Eintrag legt edgegate in der OPNsense an). Der Host
braucht `proxy_buffering off;`, sonst bleibt die Seite stehen und zeigt Änderungen erst
nach einem Neuladen. Auf der Startseite `start.mgmt` stehen Fluidd und steckwerk
nebeneinander unter **3D-Druck**.

## Einrichten

Das geht neben dem alten Aufbau. Neue Geräte stehen auf „Nur anzeigen“, und
Verbindungen, die nicht von steckwerk sind, fasst es nie an.

**Auf der VM** (`steckwerk-amd64` und `deploy/steckwerk-server.service` hinkopieren):

```sh
sudo install -m 755 steckwerk-amd64 /usr/local/bin/steckwerk
sudo install -m 644 steckwerk-server.service /etc/systemd/system/
echo 'STECKWERK_HOST=klippercmd' | sudo tee /etc/default/steckwerk
sudo systemctl daemon-reload
sudo systemctl enable --now steckwerk-server
sudo steckwerk password
```

Dann `https://steckwerk.mgmt` öffnen (über edgegate, nur im LAN; direkt geht
`http://klippercmd:7242`), anmelden, **Add agent**. Oben rechts stellt
**DE** alles auf Deutsch um, auch die Meldungen von Server und Agent (ab 0.2.0;
voreingestellt ist Englisch). Die Beschriftungen unten sind die deutschen.

**Auf dem Pi** (`steckwerk-armv6` und `deploy/steckwerk-agent.service`):

```sh
install -m 755 steckwerk-armv6 /usr/local/bin/steckwerk
install -m 644 steckwerk-agent.service /etc/systemd/system/
steckwerk join          # fragt nach dem Beitrittscode
systemctl daemon-reload
systemctl enable --now steckwerk-agent
```

`STECKWERK_HOST` ist der Name, unter dem der Pi die VM erreicht. Er steckt im
Beitrittscode.

## Regeln

| Regel | Wirkung |
| --- | --- |
| Automatisch | verbindet das Gerät an jedem Anschluss, auch nach dem Umstecken |
| Automatisch, nur hier | nur an diesem Anschluss |
| Nur anzeigen | nur auf Knopfdruck |
| Nie | auch nicht auf Knopfdruck |

- Eine Regel für einen Anschluss geht vor. **Für CH340-Adapter immer „nur hier“
  nehmen:** Drucker und NodeMCU sehen für den Pi gleich aus.
- „Neue Geräte automatisch“ gilt für alles ohne eigene Regel, außer Kameras.
  Kameras belasten den Pi 1 stark und werden nur ausdrücklich verbunden.
- Hubs, der Netzwerkchip des Pi und eingehängte Datenträger bleiben immer am Pi.
- „Lösen“ gibt das Gerät an den Pi zurück. Es bleibt dort, bis jemand „Verbinden“
  drückt oder es neu eingesteckt wird.

## Während eines Drucks

Lösen und gesperrte Schalter sind gesperrt, solange Moonraker „druckt“ oder
„pausiert“ meldet. Antwortet Moonraker nicht, fragt die Oberfläche nach.

Druckt ein zweiter Drucker über OctoPrint, muss steckwerk auch dort nachfragen (ab 0.3.0).
Sonst lässt er sich mitten im Druck lösen. Auf der VM:

1. In OctoPrint einen Benutzer `steckwerk` anlegen, der nur den Status lesen darf, und
   für ihn einen API-Schlüssel erzeugen.
2. Den Schlüssel ablegen, ohne dass er im Verlauf der Shell landet:

   ```sh
   sudo install -m 600 /dev/null /var/lib/steckwerk/octoprint.key
   sudo tee /var/lib/steckwerk/octoprint.key >/dev/null   # einfügen, Enter, Strg+D
   ```

3. In `/etc/default/steckwerk`:

   ```sh
   STECKWERK_OCTOPRINT=http://127.0.0.1:5000
   STECKWERK_OCTOPRINT_KEY_FILE=/var/lib/steckwerk/octoprint.key
   ```

4. `sudo systemctl restart steckwerk-server`. Oben steht dann „OctoPrint druckt nicht“.

Ein Druck in OctoPrint sperrt das Lösen aller Geräte. Schalter richten sich weiter nur nach
Moonraker, sonst ließe sich das Netzteil des anderen Druckers stundenlang nicht
ausschalten.

`systemctl restart` ist für Agent und Server jederzeit unkritisch, USB und GPIOs
bleiben stehen. Auch nach `systemctl stop steckwerk-agent` behalten die GPIOs auf `3dp1` ihren
Zustand (am 14.12.2026 nachgemessen), nur schalten kann man sie dann nicht. Beim nächsten
Start übernimmt der Agent einen eingestellten Ausgang so, wie er ist.

## Drucker umstellen

Von einem Aufbau mit `usbipd` auf dem Pi und einem Skript, das auf der VM `usbip attach`
aufruft. `bind-printer` und `usbip-bind-vid@1a86:7523` sind die Dienste aus dem Beispiel.
Nur, wenn der Drucker aus ist.

1. Auf der VM den alten Weg abschalten und die Verbindung lösen:

   ```sh
   sudo systemctl stop klipper
   sudo systemctl disable --now bind-printer
   sudo usbip detach -p 0        # vorher mit "sudo usbip port" prüfen
   ```

2. Auf dem Pi:

   ```sh
   systemctl disable --now usbip-bind-vid@1a86:7523.service   # zieht sonst beim Hochfahren usbipd wieder mit hoch
   systemctl disable --now usbipd
   echo 23 > /sys/class/gpio/unexport
   ```

3. In der Oberfläche den Drucker auf „Automatisch, nur hier“ stellen.
4. **Neuer Schalter:** Name „Drucker“, GPIO 23, Ausgang, an bedeutet **0**, nicht nach
   einem Neustart einschalten, während eines Drucks sperren. Er heißt für Moonraker
   dann `drucker`. Der Name in der Adresse bleibt, auch wenn man ihn später umbenennt.
5. In `moonraker.conf` den alten Block `[power printer]` auskommentieren, nicht löschen,
   und diesen einsetzen:

   ```ini
   [power printer]
   type: http
   on_url: http://127.0.0.1:7243/pins/drucker/on
   off_url: http://127.0.0.1:7243/pins/drucker/off
   status_url: http://127.0.0.1:7243/pins/drucker
   request_template:
     {% if command in ["on", "off"] %}
       {% do http_request.set_method("POST") %}
       {% do http_request.set_body("") %}
     {% endif %}
     {% do http_request.send() %}
   response_template:
     {% set resp = http_request.last_response().json() %}
     {resp["state"]}
   locked_while_printing: True
   restart_klipper_when_powered: True
   restart_delay: 15
   ```

   Ohne `set_body` verschickt Moonraker kein `POST`. `locked_while_printing` bleibt wie
   im alten Block. `state_timeout` entfällt: Das gibt es nur bei `type: mqtt`, über HTTP
   wartet Moonraker von sich aus 20 s.

6. `sudo systemctl restart moonraker` und `sudo systemctl start klipper`.

Alte Skripte, die GPIO 23 noch über `/sys/class/gpio` schalten wollen, richten nichts an:
Der Agent hält den GPIO, sie brechen mit einem Fehler ab.

## Zurück zum alten Aufbau

Auch nur, wenn der Drucker aus ist.

1. Auf dem Pi:

   ```sh
   systemctl disable --now steckwerk-agent
   systemctl enable --now usbipd
   systemctl enable --now usbip-bind-vid@1a86:7523.service
   ```

2. Auf der VM:

   ```sh
   sudo systemctl disable --now steckwerk-server
   sudo usbip detach -p 0        # falls "sudo usbip port" noch etwas zeigt
   sudo systemctl enable bind-printer
   ```

3. In `moonraker.conf` den alten Block `[power printer]` zurückholen, den neuen
   löschen, `sudo systemctl restart moonraker`.
4. Den Drucker wie früher einschalten.

Ganz entfernen: `/usr/local/bin/steckwerk`, die Dienst-Datei in `/etc/systemd/system/`,
`/etc/default/steckwerk` und `/var/lib/steckwerk` (Pi: `/var/lib/steckwerk-agent`).

## Wenn etwas nicht geht

- **Fluidd zeigt den Drucker falsch an:** Moonraker fragt Schalter vom Typ `http` nicht
  laufend ab, deshalb sagt der Server ihm innerhalb von Sekunden Bescheid (ab 0.1.5).
  Solange der Pi aus ist, bleibt der letzte Stand stehen.
- `journalctl -u steckwerk-server -f` und `journalctl -u steckwerk-agent -f`
- **„anderweitig verbunden“:** Das Gerät hängt noch am alten Weg (`usbip port`).
- **„GPIO … wird schon benutzt“:** Ein anderes Programm hält ihn, oft `/sys/class/gpio`. Der Agent
  nimmt ihn, sobald er frei ist.
- **„OctoPrint sagt nicht, ob es druckt“:** Es läuft nicht, oder der Schlüssel fehlt oder darf
  den Status nicht lesen. Der Grund steht in `journalctl -u steckwerk-server`.
- **Passwort vergessen:** auf der VM `sudo steckwerk password`.
- **Pi neu aufgesetzt:** neuer Beitrittscode, gleicher Rechnername. Regeln und Schalter
  bleiben.
