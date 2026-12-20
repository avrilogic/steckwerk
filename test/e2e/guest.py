"""Runs inside the VM, see run.py. Uses the real binary, the real service files
and the real kernel drivers; only the USB stick is emulated."""

import glob
import http.client
import json
import os
import secrets
import socket
import subprocess
import sys
import time


def sh(cmd, **kw):
    return subprocess.run(cmd, shell=True, check=True, text=True, stdout=subprocess.PIPE, **kw).stdout


def read(path):
    try:
        with open(path) as f:
            return f.read().strip()
    except OSError:
        return ""


def wait(what, ok, limit=60):
    start = time.monotonic()
    while True:
        r = ok()
        if r:
            print(f"  ok: {what} ({time.monotonic() - start:.1f} s)")
            return r
        if time.monotonic() - start > limit:
            raise AssertionError(f"never happened: {what}")
        time.sleep(0.2)


def same(what, seconds, get):
    first = get()
    assert first, f"{what}: nothing there"
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        assert get() == first, f"{what}: changed from {first} to {get()}"
        time.sleep(0.2)
    print(f"  ok: {what} unchanged for {seconds} s")


class API:
    cookie = ""

    def __call__(self, method, **body):
        c = http.client.HTTPConnection("127.0.0.1", 7242, timeout=40)
        c.request("POST", "/steckwerk.v1.ControlService/" + method, json.dumps(body),
                  {"Content-Type": "application/json", "Cookie": self.cookie})
        r = c.getresponse()
        data = json.loads(r.read())
        assert r.status == 200, f"{method}: {r.status} {data}"
        if r.getheader("Set-Cookie"):
            self.cookie = r.getheader("Set-Cookie").split(";")[0]
        return data


class Socket(http.client.HTTPConnection):
    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX)
        self.sock.connect("/run/steckwerk/control.sock")


def local(method, **body):
    """Like root's programs do, without a password."""
    c = Socket("steckwerk", timeout=40)
    c.request("POST", "/steckwerk.v1.ControlService/" + method, json.dumps(body),
              {"Content-Type": "application/json", "Steckwerk-Via": "e2e"})
    r = c.getresponse()
    return r.status, json.loads(r.read())


api = API()
STICK = {"vendorId": 0x0403, "productId": 0x6001}


def stick():
    """The stick's port on the Pi's side."""
    for d in glob.glob("/sys/bus/usb/devices/*/idVendor"):
        path = os.path.realpath(os.path.dirname(d))
        if "vhci" not in path and read(d) == "0403":
            return path


def link():
    """The link as the server noted it and the kernel has it, None without one."""
    links = json.loads(read("/run/steckwerk/links.json") or "[]")
    ports = [l.split() for l in read("/sys/devices/platform/vhci_hcd.0/status").splitlines()[1:]]
    used = [p for p in ports if p[2] == "006"]
    pi = stick()
    if pi and read(pi + "/usbip_status") == "2" and len(links) == 1 and len(used) == 1:
        return links[0]["link_id"], used[0][5]


def tty():
    found = glob.glob("/sys/devices/platform/vhci_hcd.0/usb*/*/*/ttyUSB*")
    return "/dev/" + os.path.basename(found[0]) if found else None


def data_flows(word):
    dev = wait("serial port is there", tty)
    wait("udev made the file", lambda: os.path.exists(dev))
    fd = os.open(dev, os.O_WRONLY | os.O_NOCTTY)
    os.write(fd, (word + "\n").encode())
    time.sleep(1)
    os.close(fd)
    print("HOST expect", word)


def local_up():
    try:
        return local("DeleteRule", ruleId="x")[0] == 404
    except OSError:
        return False


def login(password):
    def attempt():
        try:
            return api("Login", password=password) == {}
        except OSError:
            return False

    return attempt


def network(on):
    sh(f"iptables -{'D' if on else 'I'} INPUT -i lo -p tcp -m multiport --ports 7240,7241 -j DROP")


def main():
    os.makedirs("/payload")
    sh("tar -xf /dev/vdb -C /payload")
    sh("install -m 755 /payload/steckwerk-amd64 /usr/local/bin/steckwerk")
    sh("install -m 644 /payload/*.service /etc/systemd/system/")
    with open("/etc/default/steckwerk", "w") as f:
        f.write("STECKWERK_HOST=127.0.0.1\nSTECKWERK_MOONRAKER=\n")
    print("kernel", os.uname().release, "systemd", sh("systemctl --version").split()[1])
    wait("stick plugged in", stick)

    print("== set up")
    password = secrets.token_urlsafe(12)
    subprocess.run(["steckwerk", "password"], input=password, text=True, check=True, stdout=subprocess.DEVNULL)
    sh("systemctl daemon-reload; systemctl enable --now steckwerk-server")
    wait("server is up and takes the password", login(password))
    sh("STECKWERK_HOST=127.0.0.1 steckwerk join-code | steckwerk join")
    sh("systemctl enable --now steckwerk-agent")
    time.sleep(3)
    assert not link(), "connected without a rule"
    api("SetRule", rule=dict(STICK, agentId="e2e", action="RULE_ACTION_AUTO", name="Stick"))
    wait("connected by rule", link)
    data_flows("first")

    print("== restarts")
    for what in ("restart steckwerk-agent", "restart steckwerk-server", "kill -s KILL steckwerk-agent", "kill -s KILL steckwerk-server"):
        print(" ", what)
        before = link()
        sh("systemctl " + what)
        same("link", 8, link)
        assert link() == before
    data_flows("after-restarts")

    print("== short network outage, 5 s")
    before = link()
    network(False)
    time.sleep(5)
    network(True)
    same("link", 10, link)
    assert link() == before
    data_flows("after-short-outage")

    print("== long network outage, 45 s")
    network(False)
    wait("both ends gave up", lambda: not link(), 40)
    time.sleep(20)
    network(True)
    wait("connected again", link)
    assert link() != before
    data_flows("after-long-outage")

    print("== replug")
    before = link()
    print("HOST unplug")
    wait("stick gone", lambda: not stick())
    wait("link gone", lambda: not tty())
    time.sleep(3)
    print("HOST plug")
    wait("stick back", stick)
    wait("connected again", link)
    assert link() != before
    data_flows("after-replug")

    print("== replug while the server is down")
    sh("systemctl stop steckwerk-server")
    print("HOST unplug")
    wait("stick gone", lambda: not stick())
    print("HOST plug")
    wait("stick back", stick)
    sh("systemctl start steckwerk-server")
    wait("connected again", link)
    data_flows("after-server-down")

    print("== disconnect by hand")
    api("DisconnectUsb", agentId="e2e", busId=os.path.basename(stick()))
    wait("given back to the Pi", lambda: glob.glob(stick() + "/*/ttyUSB*"))
    time.sleep(5)
    assert not link(), "came back on its own"
    print("  ok: stays away")
    api("ConnectUsb", agentId="e2e", busId=os.path.basename(stick()))
    wait("connected by hand", link)
    data_flows("by-hand")

    print("== the control socket")
    mode = oct(os.stat("/run/steckwerk/control.sock").st_mode & 0o777)
    assert mode == "0o600", mode
    bus = os.path.basename(stick())
    assert subprocess.run(["setpriv", "--reuid=65534", "--regid=65534", "--clear-groups", "python3", "-c",
                           "import socket; socket.socket(socket.AF_UNIX).connect('/run/steckwerk/control.sock')"],
                          stderr=subprocess.DEVNULL).returncode != 0, "open to everybody"
    print("  ok: closed to others")
    assert local("SetAutoNew", agentId="e2e", autoNew=True)[0] == 403
    assert local("DisconnectUsb", agentId="e2e", busId=bus) == (200, {})
    wait("given back to the Pi", lambda: glob.glob(stick() + "/*/ttyUSB*"))
    assert local("ConnectUsb", agentId="e2e", busId=bus) == (200, {})
    wait("connected through the socket", link)
    before = link()
    sh("systemctl kill -s KILL steckwerk-server")
    time.sleep(1)
    wait("socket answers after a kill", local_up)
    assert link() == before
    data_flows("last")
    print("HOST passed")


try:
    main()
except BaseException as e:  # always tell the host
    print("HOST note", repr(e))
    print(sh("journalctl -u 'steckwerk-*' -n 60 --no-pager -o cat; grep -v ' 004 ' /sys/devices/platform/vhci_hcd.0/status; dmesg | grep -iE 'usb|vhci' | tail -30; true"))
    print("HOST failed", repr(e))
    sys.exit(1)
