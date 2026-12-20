# steckwerk

Ein Go-Programm mit zwei Rollen (`agent`, `server`), Steuerung über Connect RPC
(`connect-go` v2), Weboberfläche in SvelteKit 3. Code, Kommentare und Log-Zeilen
englisch. Oberfläche, Meldungen und Befehlszeile gibt es englisch (Standard) und
deutsch; die Sprache gilt für die ganze Installation und wird oben in der Oberfläche
umgeschaltet. Beide Texte stehen nebeneinander im Code: `l10n.T(en, de)` in Go,
`t(en, de)` in der Oberfläche, `l10n.F` für Ereignisse, die später in der dann
gewählten Sprache erscheinen. `docs/anleitung.md` ist deutsch. README,
`docs/architecture.md` und `docs/user-guide.md` sind für GitHub englisch; wer etwas
am Verhalten ändert, zieht sie mit.

## Regeln

- **Eine bestehende USB-Verbindung nie ohne Grund anfassen.** Bricht sie beim
  Drucken ab, ist der Druck verloren. Der Server verbindet nur; getrennt wird
  ausschließlich auf Knopfdruck und nie während eines Drucks.
- Was trennt, geht durch `core.guardLink` (fragt Moonraker und OctoPrint frisch), was
  schaltet, durch `core.guardPin` (nur Moonraker, sonst bliebe dessen Drucker an,
  solange der andere druckt).
- Über den Control-Socket (`socket.go`) geht nur, was in `socketCalls` steht. Dort gibt
  es kein Passwort, also nichts zum Verwalten aufnehmen.
- Auf `3dp1` und `klippercmd` nichts ohne Jeans Ja ändern und nie während eines
  Drucks. Keine Zugänge ins Repo.

## Bauen und testen

Es braucht nur Docker:

```sh
docker build --target dist -o dist --build-arg VERSION=0.3.0 .   # dist/steckwerk-amd64, -armv6
docker build --target dev -t steckwerk-dev .                     # Go, Node und buf
docker run --rm -v "$PWD:/src" steckwerk-dev go test -race ./...
docker run --rm -v "$PWD:/src" steckwerk-dev sh -c 'buf lint && buf generate'
docker run --rm -v "$PWD:/src" -w /src/webui steckwerk-dev sh -c 'npm ci && npm run check && npm test'
```

`buf generate` braucht `webui/node_modules` (vorher `npm ci`). Der erzeugte Code in
`gen/` und `webui/src/lib/gen/` gehört ins Repo.

Oberfläche mit erfundenem Pi ansehen (Passwort `demo-demo`; braucht die gebaute
Web-App in `internal/webui/dist`):

```sh
docker run --rm -p 127.0.0.1:7242:7242 -e STECKWERK_DEMO=:7242 -v "$PWD:/src" steckwerk-dev \
  go test -run TestDemo -timeout 0 ./internal/server
```

`/demo/printing`, `/demo/standby` und `/demo/down` stellen den Drucker um,
`/demo/octoprint/printing`, `…/ready` und `…/down` den an OctoPrint,
`/demo/replug/1-1.3` steckt ein Gerät neu ein. Mit `STECKWERK_DEMO_SOCKET=<Pfad>` gibt es
auch den Control-Socket.

Bilder für README und Handbuch neu machen, während die Demo läuft (braucht Chrome oder
Edge; unter Windows aus PowerShell starten, aus Git Bash startet Edge nicht):

```sh
cd scripts/screenshots && CHROME=<Pfad zu chrome oder msedge> go run . -out ../../docs/images
```

Umstecken, Neustarts und Netzausfall mit echtem Kernel, in einer virtuellen Maschine
(braucht `dist/`, dauert einige Minuten):

```sh
docker build -t steckwerk-e2e test/e2e
docker run --rm -v "$PWD/dist:/dist:ro" -v "$PWD/deploy:/deploy:ro" steckwerk-e2e
```

## Aufbau

| Ordner | Inhalt |
| --- | --- |
| `proto/` | Schnittstellen: `agent.proto` (Agent und Server), `control.proto` (Weboberfläche) |
| `internal/agent` | Rolle auf dem Pi |
| `internal/server` | Rolle auf der VM: `core.go` hält die Geräte verbunden, `control.go` bedient die Oberfläche, `socket.go` Programme auf der VM |
| `internal/usb`, `internal/vhci` | USB/IP über sysfs, Pi-Seite und VM-Seite |
| `internal/datalink` | TCP-Verbindung für USB-Daten, wird nach der Anmeldung dem Kernel übergeben |
| `internal/gpio`, `internal/sd` | GPIO-Zeichengerät, systemd hält die Leitungen beim Neustart |
| `internal/printer` | fragt Moonraker und OctoPrint, ob gedruckt wird |
| `scripts/screenshots` | Bilder in `docs/images` aus der Demo, eigenes `go.mod` (chromedp) |

## Stolperfallen

- **GPIO loslassen kann schalten.** Laut Quellcode macht der Kernel eine freigegebene
  Leitung zum Eingang. Auf `3dp1` (5.10.17) bleibt sie nachgemessen stehen, verlassen
  sollte man sich darauf nicht. Deshalb liegen die Leitungen im Speicher von systemd
  (`FileDescriptorStoreMax`), und `gpio.Chip.Request` übernimmt einen Ausgang so, wie
  er ist.
- systemd 241 hält zwei GPIO-Leitungen für dieselbe, weil dem Pi-Kernel `kcmp`
  fehlt. `internal/sd` macht sie über Status-Flags unterscheidbar, das geht für bis zu
  8 Leitungen.
- `Receive` eines Zwei-Wege-Streams endet nicht, wenn nur der Kontext abbricht.
  Immer zusätzlich `stream.Close()` (siehe `agent.session`).
- CH340-Adapter haben keine Seriennummer und alle dieselbe VID:PID
  (`1a86:7523`), auch der Drucker. Regeln für sie an den Anschluss binden.
