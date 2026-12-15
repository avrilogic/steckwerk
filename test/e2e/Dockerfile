# syntax=docker/dockerfile:1

# A virtual machine with a real kernel 5.10 (like the Raspberry Pi's) and
# emulated USB devices. It plays both parts, Pi and VM. See run.py.

FROM debian:bullseye-slim AS rootfs
# bullseye has moved to the archive.
RUN rm -f /etc/apt/sources.list.d/* \
 && printf "deb http://archive.debian.org/debian bullseye main\ndeb http://archive.debian.org/debian-security bullseye-security main\n" > /etc/apt/sources.list \
 && apt-get -o Acquire::Check-Valid-Until=false update && apt-get install -y --no-install-recommends \
      linux-image-amd64 systemd systemd-sysv udev kmod iproute2 iptables python3 \
 && printf 'usbip-host\nvhci-hcd\ncdc-acm\nftdi_sio\n' > /etc/modules-load.d/steckwerk.conf \
 && printf 'virtio_blk\nvirtio_pci\next4\n' >> /etc/initramfs-tools/modules && update-initramfs -u \
 && echo '/dev/vda / ext4 defaults 0 1' > /etc/fstab && echo e2e > /etc/hostname \
 && systemctl mask getty@tty1 serial-getty@ttyS0 systemd-timesyncd apt-daily.timer apt-daily-upgrade.timer
COPY e2e.service /etc/systemd/system/
COPY guest.py /usr/local/bin/
RUN systemctl enable e2e

FROM debian:bookworm-slim AS disk
RUN apt-get update && apt-get install -y --no-install-recommends e2fsprogs
COPY --from=rootfs / /rootfs/
RUN mkdir -p /out && mv /rootfs/boot/vmlinuz-* /out/vmlinuz && mv /rootfs/boot/initrd.img-* /out/initrd \
 && truncate -s 1500M /out/disk.img && mke2fs -q -t ext4 -d /rootfs /out/disk.img

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends qemu-system-x86 python3
COPY --from=disk /out/ /vm/
COPY run.py /run.py
CMD ["python3", "/run.py"]
