# User guide

The web interface runs on the VM at port 7242 and asks for the password that
`sudo steckwerk password` set. It updates live; there is nothing to reload. The
labels are German, this guide gives each one in English. All pictures come from
the demo with a made-up Raspberry Pi (see the README).

## Overview

![Overview with one Pi, three devices, two switches and the events](images/overview.png)

The bar at the top says how many agents are connected (**1 von 1 Agent
verbunden**) and what Moonraker reports (**Drucker druckt nicht**, the printer
is not printing). **Agent hinzufügen** adds a Pi, **Abmelden** signs out.

Below comes a card for each Pi, with its name, since when it is connected and
its address. Each row is a USB device:

- the name, which you can click to rename (`Drucker` here), the vendor and
  product ID and the port on the Pi (`1a86:7523 an 1-1.3`),
- its state: **am Pi** (on the Pi, nobody uses it remotely), **verbunden**
  (connected to the VM, with the device file it got there) or **anderweitig
  verbunden** (connected by something else, for example an older USB/IP
  script; steckwerk leaves it alone),
- the rule, see below,
- **Verbinden** (connect now) or **Lösen** (release: give it back to the Pi).

Cameras carry the note **Kamera, hohe Last** (camera, high load). Hubs, the
Pi's network chip and mounted storage are folded away under **… gehören dem Pi
und bleiben dort** (belong to the Pi and stay there); they cannot be
connected.

**Neue Geräte automatisch** (new devices automatically) connects every device
without a rule of its own as soon as it appears, except cameras.

## Rules

| Label | Meaning |
| --- | --- |
| Automatisch | keep this device connected, on whatever port it is plugged into |
| Automatisch, nur hier | keep it connected, but only on this port |
| Nur anzeigen | show it, connect it only when you click Verbinden |
| Nie | never connect it, not even on a click |

A rule for one port wins over a rule for the device anywhere. Take
**Automatisch, nur hier** for serial adapters with a CH340 chip: they have no
serial number and share one ID, so a printer and a NodeMCU look the same to
the Pi.

**Lösen** gives a device back to the Pi. It stays there until somebody clicks
**Verbinden** or plugs it in again, whatever its rule says.

## Switches

The section **Schalter** lists the GPIOs that steckwerk handles. An output has
a toggle and shows **an** (on) or **aus** (off); an input only shows its
level. **unbekannt** (unknown) means the agent is not connected or does not
hold the line yet.

**Neuer Schalter** adds one, **Bearbeiten** changes it:

![Dialog for a switch: name, agent, GPIO, direction, which level means on, two options](images/switch.png)

- **Name** is what you see, and the address for Moonraker
  (`/pins/drucker-netzteil/on`). The address keeps its first name when you
  rename the switch later.
- **Agent** and **GPIO**: the Pi and the line number (BCM numbering, as in
  `gpioinfo`). If another program holds the line, the dialog says so; the agent
  takes it as soon as it is free.
- **Richtung**: output to switch something (**Ausgang**) or input to watch it
  (**Eingang**).
- **An bedeutet**: whether on is 1 (3.3 V) or 0 (0 V). Many relay boards switch
  on at 0.
- **Nach einem Neustart des Pi einschalten**: switch it on when the Pi boots.
  Off by default, so a power cut does not start the printer by itself.
- **Während eines Drucks sperren**: lock it while a print runs, see below.

## While printing

![The same overview while printing: the release button of the printer and its power switch are locked](images/printing.png)

When Moonraker reports a print or a pause, the top bar turns to **Drucker
druckt, Schalten gesperrt** (printing, switching locked). **Lösen** is greyed
out, and every switch with the lock option shows **gesperrt, druckt**. Moonraker
refuses its own power button then as well, if `locked_while_printing` is set.

When Moonraker does not answer, steckwerk treats that as printing. A click on a
locked control then asks **Trotzdem ausführen?** (do it anyway?) and goes ahead
only on **Trotzdem**.

## Adding a Pi

![Dialog with a join code](images/add-agent.png)

**Agent hinzufügen** shows a join code. Run `sudo steckwerk join` on the Pi and
paste it. The code works once and for one hour; it holds the address of the
VM, the fingerprint of the server's key and a secret. Then start the agent
(`sudo systemctl enable --now steckwerk-agent`), and the Pi appears with its
devices, all on **Nur anzeigen**.

While a Pi is away, its card says **nicht verbunden** (not connected), and
devices that were connected keep running. **Agent entfernen** at the bottom of
the card removes the Pi together with its rules and switches; it needs a new
join code to come back. A Pi that was only set up again also needs a new join
code, and with the same host name it keeps its rules and switches.

## Events

**Ereignisse** lists what happened since the server started: agents coming
and going, devices connected and released, switches changed, and from where
(the web interface or Moonraker). Problems are red.

## Dark mode

The interface follows the system setting:

![Overview in dark mode](images/overview-dark.png)
