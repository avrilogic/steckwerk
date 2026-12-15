# Architecture

steckwerk is one Go program with two roles. The **agent** runs on the Raspberry
Pi that the devices are plugged into. The **server** runs on the VM that uses
them, keeps the rules and serves the web interface. The USB data itself never
passes through either program: it runs through USB/IP in the Linux kernel on
both ends.

```mermaid
flowchart LR
    subgraph Pi[Raspberry Pi]
        direction TB
        A[agent]
        UH[usbip-host]
        GC["/dev/gpiochip0"]
        SD[systemd]
        A -- "binds devices, sysfs" --> UH
        A -- "holds lines" --> GC
        A -. "keeps the GPIO lines while it restarts" .-> SD
    end
    subgraph VM[VM]
        direction TB
        S[server]
        VH[vhci-hcd]
        TTY["/dev/ttyUSB0"]
        K[Klipper]
        M[Moonraker]
        S -- "attaches ports, sysfs" --> VH
        VH --> TTY --> K
        S -- "is a print running?" --> M
        M -- "switch on/off, 127.0.0.1:7243" --> S
    end
    A == "control stream, TLS :7240" ==> S
    UH == "USB/IP, :7241" ==> VH
    W[browser] -- "web interface :7242" --> S
```

## Two connections, both from the Pi

**Control** (port 7240): Connect RPC over HTTP/2 with TLS. The agent joins once
with a join code from the web interface. The code holds the server's address,
the fingerprint of its key and a secret; the agent pins the key and gets a
token of its own in return. After that the agent keeps one bidirectional
stream open (`AgentService.Session` in `proto/steckwerk/v1/agent.proto`):

| Agent to server | Server to agent |
| --- | --- |
| `Hello`, first message of a session | `ExportUsb`: offer a device, with a one-time ticket |
| `UsbDevices`, the whole list on every change | `ReleaseUsb`: give a device back to the Pi |
| `GpioLines`, the whole list on every change | `SetGpio`: take a line as input or output |
| `CommandResult` for every command | `SwitchGpio`: set an output |
| `Ping` every 10 s | `Ping` |

A session that stays silent for 30 s ends, and the agent dials again.

**USB data** (port 7241): for every device a TCP connection. The agent dials,
both ends prove that they know the ticket from the control stream, and then
each side hands the socket to its kernel: the Pi to `usbip-host`, the VM to a
port of `vhci-hcd` (`internal/datalink`, `internal/usb`, `internal/vhci`). From
then on neither program reads a byte of it. USB/IP has no authentication of
its own, the ticket is where it gets one. The data stays unencrypted.

Because the Pi dials both connections, it opens no port. `usbipd` and its
port 3240, which accepts anyone, are not needed.

## Why restarts do not drop devices

A socket that belongs to the kernel keeps running when the program that set it
up stops. So agent and server can restart, be updated or crash, and the printer
stays connected. On start both read their notes in the runtime directory
(`/run/steckwerk`, `/run/steckwerk-agent`, kept by `RuntimeDirectoryPreserve`),
find the links that are still up and leave them alone.

GPIOs need the same care. When a program releases a GPIO line, the kernel may
turn it into an input, and a relay could drop in the middle of a print. The
agent therefore stores its open lines in systemd (`FileDescriptorStoreMax`).
systemd keeps them while the agent is away and hands them back on start, and
the agent takes over an output with the level it has.

A dead link shows within about 10 s: TCP keepalive and the kernel's user
timeout end it (`datalink.DeadAfter`). Klipper itself gives up after about 5 s
without its MCU, so a print is lost when the network is away longer than that.
steckwerk connects the device again as soon as the network is back.

## Rules

Each device on a Pi has a state: used by the Pi itself, ready, or connected.
What the server does with a ready device depends on the most specific rule:

1. vendor and product ID at this port (`bus_id`),
2. vendor and product ID at any port,
3. the agent's switch "new devices automatically".

The action is **auto** (keep it connected), **show** (connect only by hand) or
**never**. Cameras ignore "new devices automatically": streaming video over
USB/IP loads a small Pi heavily, so they are connected only when asked. Hubs,
the Pi's own network chip and mounted storage always stay on the Pi.

Serial adapters with a CH340 chip have no serial number and all share the ID
`1a86:7523`, many 3D printer boards included. Bind rules for them to the port.

The server only ever connects by itself. It disconnects a device when someone
clicks **Lösen** (release) and never on its own.

## Locked while printing

The server asks Moonraker every 2 s for the print state:

| Moonraker says | What is locked |
| --- | --- |
| printing or paused | releasing a device, and every switch marked "lock while printing" |
| standby, complete, cancelled, error | nothing |
| Klipper shut down or in error | nothing: no print can run, and switching off is often what is needed |
| no answer, or Klipper gone for less than 15 s | the same as printing; the web interface asks before it goes ahead anyway |
| no Moonraker configured | nothing |

Moonraker in turn controls switches through a small HTTP endpoint that is only
reachable on the VM itself (`127.0.0.1:7243`, `/pins/<name>`, `/on`, `/off`).
Moonraker does not poll HTTP power devices, so when a switch changes elsewhere,
the server tells Moonraker within seconds.

## Server parts

| Package | Does |
| --- | --- |
| `cmd/steckwerk` | the commands `server`, `password`, `join-code`, `join`, `agent`, `version`; every flag also works as `STECKWERK_<FLAG>` |
| `internal/server` | `core.go` keeps the devices connected and the rules applied, `session.go` talks to the agents, `control.go` serves the web interface, `auth.go` the password and sessions |
| `internal/agent` | the agent: lists devices and lines, carries out commands, reconnects |
| `internal/usb`, `internal/vhci` | USB/IP over sysfs, Pi side and VM side |
| `internal/datalink` | the ticket handshake on the data connection |
| `internal/gpio`, `internal/sd` | the GPIO character device, and the systemd file descriptor store |
| `internal/printer` | asks Moonraker whether a print is running |
| `internal/identity` | keys, join codes, tokens |
| `webui` | the web interface, SvelteKit, built into `internal/webui/dist` and embedded in the binary |
| `proto` | `agent.proto` (agent and server), `control.proto` (web interface and server) |

State lives in `/var/lib/steckwerk` on the VM (rules, switches, password hash,
the server's key, the agents) and in `/var/lib/steckwerk-agent` on the Pi (its
token and the list of its GPIO lines).

## Why not VirtualHere

VirtualHere is a finished product with automatic connections per device or
port, and it runs on a Pi 1. It is closed source, its Linux client needs a paid
licence that is bound to one machine, and it does nothing with GPIOs. Relay,
print lock and Moonraker switches would have to be built anyway, and they are
half of the job. The [original design note](entwurf.html) (German) has the
comparison and the mockup that came before the code.
