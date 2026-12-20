<h1 align="center">steckwerk</h1>

<p align="center">
  Plug USB devices and GPIOs into a Raspberry Pi, use them on a VM.<br>
  steckwerk keeps them connected: after replugging, after restarts and after the network was away.
</p>

<p align="center">
  <img src="docs/images/overview.png" alt="The web interface: one Raspberry Pi with a camera, a 3D printer and a serial adapter, two switches for GPIOs, and the latest events." width="820">
</p>

## Why

Klipper, Home Assistant or a build server run well in a virtual machine, but the
printer, the relay and the serial adapters sit next to a Raspberry Pi somewhere
else. USB/IP from the Linux kernel can bridge that, yet on its own it reconnects
nothing, listens on the Pi without any authentication, and knows nothing about
GPIOs. steckwerk adds what is missing:

- **Reconnects by itself.** A rule per device decides what happens: connect it
  to the VM on any port, only on this port, only on request, or never. A
  replugged device comes back on its own.
- **Restarts are harmless.** The USB data runs through the kernel on both ends.
  Agent and server can restart, update or crash, and the printer stays
  connected.
- **GPIOs as switches.** A relay for the printer's power supply or a light
  becomes a switch in the browser and an HTTP endpoint for Moonraker. Outputs
  keep their level while the agent restarts.
- **Locked while printing.** steckwerk asks Moonraker, and OctoPrint if you have
  one. While a print runs or is paused, nobody disconnects the printer by accident, and locked switches stay
  as they are. steckwerk never disconnects anything on its own.
- **Nothing open on the Pi.** The Pi connects out to the VM. The control
  connection uses TLS with the server's key pinned when the Pi joins, and every
  data connection proves itself with a one-time ticket.
- **One file, no dependencies.** A static Go binary with the web interface
  inside, for the VM (amd64) and the Pi (ARMv6, so even a Pi 1).

```mermaid
flowchart LR
    subgraph Pi[Raspberry Pi]
        D[USB devices] --- K1[kernel: usbip-host]
        G[GPIOs] --- A[steckwerk agent]
    end
    subgraph VM[virtual machine]
        S[steckwerk server] --- K2[kernel: vhci-hcd]
        K2 --> T["/dev/ttyUSB0 for Klipper"]
        M[Moonraker] -- "power switch, print state" --- S
    end
    A -- "control: Connect RPC over TLS, port 7240" --> S
    K1 -- "USB data: USB/IP, port 7241" --> K2
    B[browser] -- "web interface, port 7242" --> S
```

How it works inside: [architecture](docs/architecture.md). What the web
interface shows and does: [user guide](docs/user-guide.md). The interface and
all messages are in English or German: **EN**/**DE** at the top of the page.

## Install

You need a Linux VM with the kernel module `vhci-hcd` and a Raspberry Pi with
`usbip-host` (`sudo modprobe` them to check). The user-space tools of the
`usbip` package are not needed. Build both binaries with Docker, without Go or
Node on your machine:

```sh
docker build --target dist -o dist --build-arg VERSION=0.1.5 .
# dist/steckwerk-amd64 for the VM, dist/steckwerk-armv6 for the Pi
```

**On the VM**, with `steckwerk-amd64` and `deploy/steckwerk-server.service`:

```sh
sudo install -m 755 steckwerk-amd64 /usr/local/bin/steckwerk
sudo install -m 644 steckwerk-server.service /etc/systemd/system/
echo 'STECKWERK_HOST=vm.example' | sudo tee /etc/default/steckwerk   # the name the Pi reaches the VM by
sudo systemctl daemon-reload
sudo systemctl enable --now steckwerk-server
sudo steckwerk password
```

Open `http://vm.example:7242`, sign in and click **Add agent**. It shows a
join code that works once and for one hour.

**On the Pi**, with `steckwerk-armv6` and `deploy/steckwerk-agent.service`:

```sh
sudo install -m 755 steckwerk-armv6 /usr/local/bin/steckwerk
sudo install -m 644 steckwerk-agent.service /etc/systemd/system/
sudo steckwerk join          # paste the join code
sudo systemctl daemon-reload
sudo systemctl enable --now steckwerk-agent
```

The Pi shows up in the browser with its devices. New devices start as "only on
request", so nothing changes until you pick a rule. Connections that steckwerk
did not make are never touched, so it can run next to an existing USB/IP setup
while you move over device by device.

| Port on the VM | Purpose | Protection |
| --- | --- | --- |
| 7240 | control of the agents | TLS, a token per agent, the agent checks the server's key |
| 7241 | USB data | a one-time ticket per connection, then **unencrypted**: keep it in your own network |
| 7242 | web interface | password over plain HTTP: put a reverse proxy with TLS in front if you need one |
| 7243 | switches for Moonraker | only reachable on the VM itself |

Programs of root on the VM can follow and operate the devices without the
password, through the Unix socket `/run/steckwerk/control.sock`
([architecture](docs/architecture.md#the-control-socket); `-control-socket` with an
empty value turns it off).

Behind a reverse proxy, turn its buffering off, or the page stops updating
live: the page keeps one long request open and the server sends each change
through it. For nginx:

```nginx
location / {
    proxy_pass http://vm.example:7242;
    proxy_buffering off;
    proxy_read_timeout 1h;
    proxy_set_header X-Forwarded-Proto $scheme;
}
```

With `X-Forwarded-Proto: https` the session cookie is marked `Secure`.

### With Klipper and Moonraker

The server asks Moonraker at `http://127.0.0.1:7125` whether a print is
running (`-moonraker` changes it, empty turns the lock off). A switch named
`drucker` becomes a power device in `moonraker.conf`:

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

### With OctoPrint

If another printer on the Pi prints through OctoPrint, let steckwerk ask it
too. Its prints then lock disconnecting devices. In `/etc/default/steckwerk`:

```sh
STECKWERK_OCTOPRINT=http://127.0.0.1:5000
STECKWERK_OCTOPRINT_KEY_FILE=/var/lib/steckwerk/octoprint.key
```

The file holds an API key of an OctoPrint user that needs no more than the
permission to read the status. Switches keep following Moonraker alone, so a
long print in OctoPrint does not keep the other printer's power on.

The [setup guide](docs/anleitung.md) (German) has the whole move from a plain
USB/IP setup, the way back, and what to do when something does not work.

## Develop

Everything builds and runs in Docker:

```sh
docker build --target dev -t steckwerk-dev .
docker run --rm -v "$PWD:/src" steckwerk-dev go test -race ./...
docker run --rm -v "$PWD:/src" -w /src/webui steckwerk-dev sh -c 'npm ci && npm run check && npm test'
```

A demo with a made-up Raspberry Pi serves the web interface on
`http://127.0.0.1:7242` (password `demo-demo`; build the web app into
`internal/webui/dist` first):

```sh
docker run --rm -p 127.0.0.1:7242:7242 -e STECKWERK_DEMO=:7242 -v "$PWD:/src" steckwerk-dev \
  go test -run TestDemo -timeout 0 ./internal/server
```

The pictures in `docs/images` come from that demo:
`cd scripts/screenshots && go run . -out ../../docs/images` (needs Chrome or
Edge, `CHROME=<path>` picks one). Replugging, restarts and network loss are
tested with a real kernel in a virtual machine, see `test/e2e`.
[CLAUDE.md](CLAUDE.md) has the notes for working on the code (German).

## License

[AGPL-3.0](LICENSE)
