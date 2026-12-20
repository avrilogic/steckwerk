# User guide

The web interface runs on the VM at port 7242 and asks for the password that
`sudo steckwerk password` set. It updates live; there is nothing to reload. All
pictures come from the demo with a made-up Raspberry Pi (see the README).

## Overview

![Overview with one Pi, three devices, two switches and the events](images/overview.png)

The bar at the top says how many agents are connected (**1 of 1 agent
connected**) and what Moonraker reports (**Printer is not printing**). If the
server also asks an OctoPrint, both are named. **EN** and
**DE** switch the language between English and German, for everybody and for
the messages of server and agents too. **Add agent** adds a Pi, **Sign out**
signs out.

Below comes a card for each Pi, with its name, since when it is connected and
its address. Each row is a USB device:

- the name, which you can click to rename (`Printer` here), the vendor and
  product ID and the port on the Pi (`1a86:7523 at 1-1.3`),
- its state: **on the Pi** (nobody uses it remotely), **connected** (to the VM,
  with the device file it got there) or **connected elsewhere** (by something
  else, for example an older USB/IP script; steckwerk leaves it alone),
- the rule, see below,
- **Connect** (now) or **Disconnect** (give it back to the Pi).

Cameras carry the note **Camera, high load**. Hubs, the Pi's network chip and
mounted storage are folded away under **… belong to the Pi and stay there**;
they cannot be connected.

**Auto-connect new devices** connects every device without a rule of its own
as soon as it appears, except cameras.

## Rules

| Label | Meaning |
| --- | --- |
| Automatic | keep this device connected, on whatever port it is plugged into |
| Automatic, here only | keep it connected, but only on this port |
| Show only | show it, connect it only when you click Connect |
| Never | never connect it, not even on a click |

A rule for one port wins over a rule for the device anywhere. Take
**Automatic, here only** for serial adapters with a CH340 chip: they have no
serial number and share one ID, so a printer and a NodeMCU look the same to
the Pi.

**Disconnect** gives a device back to the Pi. It stays there until somebody
clicks **Connect** or plugs it in again, whatever its rule says, and the row says
**disconnected by hand** and since when. Only a restart of the server forgets it.

## Switches

The section **Switches** lists the GPIOs that steckwerk handles. An output has
a toggle and shows **on** or **off**; an input only shows its level.
**unknown** means the agent is not connected or does not hold the line yet.

**New switch** adds one, **Edit** changes it:

![Dialog for a switch: name, agent, GPIO, direction, which level means on, two options](images/switch.png)

- **Name** is what you see, and the address for Moonraker
  (`/pins/printer-power/on`). The address keeps its first name when you
  rename the switch later.
- **Agent** and **GPIO**: the Pi and the line number (BCM numbering, as in
  `gpioinfo`). If another program holds the line, the dialog says so; the agent
  takes it as soon as it is free.
- **Direction**: **Output, for switching** or **Input, for display**.
- **On means**: whether on is 1 (3.3 V) or 0 (0 V). Many relay boards switch
  on at 0.
- **Switch on after the Pi restarts**: off by default, so a power cut does not
  start the printer by itself. An output that is already switched on stays as
  it is when the agent takes it over.
- **Lock while printing**: see below.

## While printing

![The same overview while printing: the release button of the printer and its power switch are locked](images/printing.png)

When Moonraker reports a print or a pause, the top bar turns to **Printer is
printing, switching locked**. **Disconnect** is greyed out, and every switch
with the lock option shows **locked, printing**. Moonraker refuses its own
power button then as well, if `locked_while_printing` is set.

A print in OctoPrint (**OctoPrint is printing, disconnecting locked**) greys out
**Disconnect** for every device. Switches stay usable then: they follow Moonraker
alone.

When Moonraker does not answer, steckwerk treats that as printing. The same goes
for disconnecting when OctoPrint does not tell its state. A click on a
locked control then asks **Proceed anyway?** and goes ahead only on **Proceed
anyway**.

## Adding a Pi

![Dialog with a join code](images/add-agent.png)

**Add agent** shows a join code. Run `sudo steckwerk join` on the Pi and
paste it. The code works once and for one hour; it holds the address of the
VM, the fingerprint of the server's key and a secret. Then start the agent
(`sudo systemctl enable --now steckwerk-agent`), and the Pi appears with its
devices, all on **Show only**.

While a Pi is away, its card says **not connected**, and devices that were
connected keep running. **Remove agent** at the bottom of
the card removes the Pi together with its rules and switches; it needs a new
join code to come back. A Pi that was only set up again also needs a new join
code, and with the same host name it keeps its rules and switches.

## Events

**Events** lists what happened since the server started: agents coming
and going, devices connected and released, switches changed, and from where
(nothing for the web interface, else **via Moonraker** or the name of another
program on the VM). Problems are red.

## Dark mode

The interface follows the system setting:

![Overview in dark mode](images/overview-dark.png)
