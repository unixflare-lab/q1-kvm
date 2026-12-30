#!/bin/sh
# Exercise the board script with real veth carriers and private LED and GPIO fixtures.
set -eu
base=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir "$work/leds" "$work/gpio"
bwrap --unshare-user --uid 0 --gid 0 --unshare-pid --unshare-net --cap-add CAP_NET_ADMIN --cap-add CAP_SYS_ADMIN \
    --die-with-parent --ro-bind / / --dev /dev --proc /proc --tmpfs /sys --tmpfs /run --tmpfs /tmp \
    --bind "$work/leds" /run/leds --bind "$work/gpio" /run/gpio --ro-bind "$base/status-led.sh" /run/status-led -- /bin/sh -eu <<'TEST'
mount -t sysfs -o ro,nosuid,nodev,noexec sysfs /sys
mount --bind /run/leds /sys/class/leds
mount --bind /run/gpio /sys/class/gpio
ip link add eth0 type veth peer name ethpeer
ip link add wlan0 type veth peer name wifipeer
ip link set eth0 up
ip link set wlan0 up
led=/sys/class/leds
for gpio in 66 67 68; do mkdir "/sys/class/gpio/gpio$gpio"; echo 1 >"/sys/class/gpio/gpio$gpio/value"; done
cat >/run/expect.py <<'PY'
# Sample the active-low GPIOs and compare the lit colors and blink timing.
import sys, time
label, colors, on, off = sys.argv[1], sys.argv[2].split(), int(sys.argv[3]), int(sys.argv[4])
pins = {'red': 66, 'green': 67, 'blue': 68}
def lit():
    return {c for c, n in pins.items() if open(f'/sys/class/gpio/gpio{n}/value').read().strip() == '0'}
def matches():
    span, high, edges, last = max(1.0, 3 * (on + off) / 1000), 0, 0, None
    samples, end = 0, time.monotonic() + span
    while time.monotonic() < end:
        now = lit()
        # Colors change one at a time, so tolerate a short partial state.
        if now not in (set(), set(colors)):
            time.sleep(0.005)
            now = lit()
            if now not in (set(), set(colors)):
                return False
        state = bool(now)
        edges += last is not None and state != last
        last, samples, high = state, samples + 1, high + state
        time.sleep(0.004)
    duty = high / samples
    if not on:
        return edges == 0 and duty == (1 if colors else 0)
    want = 2 * span * 1000 / (on + off)
    return abs(duty - on / (on + off)) < 0.12 and want * 0.6 <= edges <= want + 2
deadline = time.monotonic() + 25
while time.monotonic() < deadline:
    if matches():
        print('PASS', label, flush=True)
        sys.exit(0)
sys.exit(f'Timed out: {label}')
PY
expect() { python3 /run/expect.py "$@"; }
sh /run/status-led boot
expect boot red 0 0
sh /run/status-led &
monitor=$!
trap 'kill "$monitor" 2>/dev/null || true' EXIT
touch /run/jetkvm-ready
expect no-carrier red 300 300

# GPIO LEDs may appear after the early boot invocation.
for name in eth:link eth:act; do
    mkdir "$led/$name"
    for attr in trigger device_name link tx rx; do echo 0 >"$led/$name/$attr"; done
done
ip link set ethpeer up
expect ethernet-address-pending 'red green' 0 0
for name in link act; do
    dir="$led/eth:$name"
    [ "$(cat "$dir/trigger")" = netdev ] && [ "$(cat "$dir/device_name")" = eth0 ]
    if [ "$name" = link ]; then carrier=1; activity=0; else carrier=0; activity=1; fi
    [ "$(cat "$dir/link")" = "$carrier" ] && [ "$(cat "$dir/tx")" = "$activity" ] && [ "$(cat "$dir/rx")" = "$activity" ]
done
echo 'PASS RJ45 netdev link and independent RX/TX configuration'
ip addr add 192.0.2.8/24 dev eth0
expect ethernet green 0 0

mkdir /run/wpa_supplicant
echo SCANNING >/run/wpa-test-state
python3 - <<'PY' &
import socket
from pathlib import Path
s=socket.socket(socket.AF_UNIX,socket.SOCK_DGRAM)
s.bind('/run/wpa_supplicant/wlan0')
while True:
    request,peer=s.recvfrom(4096)
    if request == b'STATUS':
        s.sendto(('wpa_state='+Path('/run/wpa-test-state').read_text().strip()+'\n').encode(),peer)
    else:
        s.sendto(b'OK\n',peer)
PY
supplicant=$!
trap 'kill "$monitor" "$supplicant" 2>/dev/null || true' EXIT
ip link set wifipeer up
ip addr add 198.51.100.4/24 dev wlan0
expect ethernet-preferred green 0 0

exec 8>/run/jetkvm-control-active
flock -x 8
expect ethernet-control-session green 1200 150
ip link set ethpeer down
expect wifi-control-session blue 1200 150
flock -u 8
exec 8>&-
expect wifi-stale-session-marker blue 0 0
ip addr del 198.51.100.4/24 dev wlan0
expect wifi-address-pending 'red green' 0 0
ip link set wifipeer down
expect supplicant-scanning blue 150 350
echo DISCONNECTED >/run/wpa-test-state
expect no-associated-network red 300 300
: >/run/q1-ap-active
expect own-access-point 'green blue' 1000 1000
rm /run/q1-ap-active
ip link set ethpeer up
expect ethernet-reconnect green 0 0
exec 7>/run/q1-ble-state
flock -x 7
echo 1 >/run/q1-ble-state
expect ble-authorization blue 150 150
echo P >/run/q1-ble-state
expect ble-pairing-confirmation 'green blue' 150 150
echo 2 >/run/q1-ble-state
expect ble-authorized blue 0 0
flock -u 7
exec 7>&-
expect after-ble-closed green 0 0

echo status-only >/run/q1-led-mode
sleep 6
[ "$(cat "$led/eth:link/trigger")" = none ] && [ "$(cat "$led/eth:link/brightness")" = 0 ]
[ "$(cat "$led/eth:act/trigger")" = none ] && [ "$(cat "$led/eth:act/brightness")" = 0 ]
echo 'PASS status-only disables RJ45 Ethernet LEDs'

echo off >/run/q1-led-mode
expect stealth-off '' 0 0

echo normal >/run/q1-led-mode
expect restored-normal green 0 0
[ "$(cat "$led/eth:link/trigger")" = netdev ] && [ "$(cat "$led/eth:act/trigger")" = netdev ]
echo 'PASS restored RJ45 netdev LEDs after normal mode'
TEST
