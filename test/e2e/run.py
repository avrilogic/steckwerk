"""Boots the VM, plugs the emulated USB stick in and out when the guest asks,
and checks that what the guest wrote to the stick has arrived.

    docker build -t steckwerk-e2e test/e2e
    docker run --rm -v "$PWD/dist:/dist:ro" -v "$PWD/deploy:/deploy:ro" steckwerk-e2e
"""

import json
import os
import socket
import subprocess
import tarfile
import threading
import time

with tarfile.open("/tmp/payload.tar", "w") as t:
    t.add("/dist/steckwerk-amd64", "steckwerk-amd64")
    for unit in ("steckwerk-agent.service", "steckwerk-server.service"):
        t.add("/deploy/" + unit, unit)

STICK = {"driver": "usb-serial", "id": "stick", "chardev": "c1", "bus": "xhci.0", "port": "1"}
kvm = os.path.exists("/dev/kvm")
vm = subprocess.Popen([
    "qemu-system-x86_64", "-M", "q35", "-accel", "kvm" if kvm else "tcg,thread=multi", "-cpu", "max", "-smp", "2", "-m", "1024",
    "-display", "none", "-no-reboot", "-serial", "stdio", "-monitor", "none", "-nic", "none",
    "-kernel", "/vm/vmlinuz", "-initrd", "/vm/initrd", "-append", "root=/dev/vda rw console=ttyS0 quiet loglevel=3 net.ifnames=0",
    "-drive", "file=/vm/disk.img,format=raw,if=virtio", "-drive", "file=/tmp/payload.tar,format=raw,if=virtio,readonly=on",
    "-qmp", "unix:/tmp/qmp,server=on,wait=off",
    "-device", "qemu-xhci,id=xhci", "-chardev", "file,id=c1,path=/tmp/serial.out",
    "-device", ",".join([STICK["driver"]] + [f"{k}={v}" for k, v in STICK.items() if k != "driver"]),
], stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, text=True, errors="replace")
threading.Timer(1500, vm.kill).start()


def qmp(command, **arguments):
    s = socket.socket(socket.AF_UNIX)
    s.connect("/tmp/qmp")
    f = s.makefile("rw")
    f.readline()
    for m in ({"execute": "qmp_capabilities"}, {"execute": command, "arguments": arguments}):
        f.write(json.dumps(m) + "\n")
        f.flush()
        while True:
            r = json.loads(f.readline())
            if "return" in r or "error" in r:
                break
    s.close()
    if "error" in r:
        raise RuntimeError(r["error"])


start, result = time.monotonic(), 1
for line in vm.stdout:
    line = line.rstrip()
    word, _, rest = line.partition(" ")
    if word != "HOST":
        if line:
            print(f"{time.monotonic() - start:6.1f}  {line}", flush=True)
    elif rest == "unplug":
        qmp("device_del", id="stick")
    elif rest == "plug":
        time.sleep(1)  # let the old one go
        qmp("device_add", **STICK)
    elif rest.startswith("expect "):
        want = rest.removeprefix("expect ")
        time.sleep(1)
        with open("/tmp/serial.out", errors="replace") as f:
            if want not in f.read().split():
                print(f"FAILED: {want!r} never reached the stick", flush=True)
                break
        print(f"          ok: {want!r} reached the stick", flush=True)
    elif rest == "passed":
        result = 0
        break
    elif rest.startswith("note "):
        print("         ", rest, flush=True)
    else:
        print("FAILED:", rest, flush=True)
        break
vm.kill()
print("PASSED" if result == 0 else "FAILED", flush=True)
os._exit(result)
