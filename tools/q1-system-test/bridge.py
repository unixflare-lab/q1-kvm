#!/usr/bin/env python3
"""Test the bridge of the USB network (internal/q1usbnet) in an ARM guest."""
import os
from pathlib import Path
import subprocess
import tempfile

import run as system

REPO = system.HERE.parents[1]
INIT = """#!/bin/busybox sh
/bin/busybox mount -t proc proc /proc
/bin/busybox mount -t sysfs sysfs /sys
{modules}
/bridge.test -test.v -test.run TestBridgeInGuest
/bin/busybox echo "Q1 bridge test exit code $?"
/bin/busybox poweroff -f
"""


def main(work, busybox):
    kernel = system.fetch_kernel(work)
    archive = work / "initrd"
    for name in ("bin", "dev", "proc", "sys", "tmp", "modules"):
        (archive / name).mkdir(parents=True)
    (archive / "bin/busybox").write_bytes(busybox.read_bytes())
    names = system.add_modules(archive, kernel, ("af_packet", "bridge", "veth"))
    (archive / "init").write_text(INIT.format(modules="\n".join("/bin/busybox insmod /modules/" + n for n in names)))
    env = {**os.environ, "GOOS": "linux", "GOARCH": "arm", "GOARM": "7", "CGO_ENABLED": "0"}
    system.run("go", "test", "-c", "-o", archive / "bridge.test", "./internal/q1usbnet", cwd=REPO, env=env)
    for name in ("init", "bin/busybox"):
        (archive / name).chmod(0o755)
    initrd = work / "bridge.cpio.gz"
    with initrd.open("wb") as dst:
        system.run("fakeroot", "--", "sh", "-ec",
                   'cd "$1"; mknod dev/console c 5 1; mknod dev/null c 1 3; '
                   "find . -print0 | cpio --null -o -H newc --owner=0:0 --quiet | gzip -1",
                   "build-initrd", str(archive), stdout=dst)
    guest = ["qemu-system-arm", "-M", "virt,highmem=off", "-cpu", "cortex-a15", "-m", "256M",
             "-nodefaults", "-display", "none", "-monitor", "none", "-serial", "stdio", "-no-reboot",
             "-kernel", str(kernel / "boot/vmlinuz-virt"), "-initrd", str(initrd),
             "-append", "console=ttyAMA0 panic=-1 loglevel=4 q1.test=bridge"]
    output = system.run(*guest, stdin=subprocess.DEVNULL, capture_output=True, timeout=100).stdout.decode(errors="replace")
    print(output)
    if "--- PASS: TestBridgeInGuest" not in output or "Q1 bridge test exit code 0" not in output:
        raise SystemExit("FAIL: the bridge test did not pass in the guest")
    print("PASS: the computer and the router reach each other through the bridge")


if __name__ == "__main__":
    import argparse
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--busybox", type=Path, required=True, help="static ARM BusyBox of the image")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="q1-bridge-") as temp:
        main(Path(temp), args.busybox.resolve(strict=True))
