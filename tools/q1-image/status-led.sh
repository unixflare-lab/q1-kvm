#!/bin/sh
set -eu
PATH=/bin:/sbin:/usr/bin:/usr/sbin
export PATH

configure_port_led() {
    led=/sys/class/leds/eth:$1
    [ -w "$led/trigger" ] || return 1
    echo netdev >"$led/trigger" || return 1
    # With the USB network eth0 is a bridge and the port is lan0.
    port=eth0
    [ ! -d /sys/class/net/lan0 ] || port=lan0
    echo "$port" >"$led/device_name" || return 1
    echo "$2" >"$led/link" || return 1
    echo "$3" >"$led/rx" || return 1
    echo "$3" >"$led/tx" || return 1
}

disable_port_led() {
    led=/sys/class/leds/eth:$1
    [ -w "$led/trigger" ] && [ -w "$led/brightness" ] || return 1
    echo none >"$led/trigger" || return 1
    echo 0 >"$led/brightness" || return 1
}

read_mode() {
    mode=normal
    if [ -r /run/q1-led-mode ]; then
        IFS= read -r mode </run/q1-led-mode 2>/dev/null || :
        case "$mode" in
            normal|status-only|off) ;;
            *) mode=normal;;
        esac
    fi
}

# The Q1 device tree has no status LED class devices. The case LED is wired to
# three active-low GPIOs: red 66, green 67 and blue 68.
setup_status_led() {
    for gpio in 66 67 68; do
        dir=/sys/class/gpio/gpio$gpio
        [ ! -d "$dir" ] || continue
        echo "$gpio" >/sys/class/gpio/export || return 1
        echo high >"$dir/direction" || return 1
    done
}

set_colors() {
    for led in red:66 green:67 blue:68; do
        level=1
        case " $1 " in *" ${led%:*} "*) level=0;; esac
        echo "$level" >"/sys/class/gpio/gpio${led#*:}/value" || return 1
    done
}

# Sets colors, on and off times in seconds, and one word per blink for about 5 s.
# The image shell has no arithmetic.
select_pattern() {
    on=0; off=0; blinks=''
    quick='1 2 3 4 5 6 7 8'
    case "$1" in
        off) colors='';;
        boot) colors=red;;
        offline) colors=red; on=0.3; off=0.3; blinks=$quick;;
        address) colors='red green';;
        wifi-search) colors=blue; on=0.15; off=0.35; blinks="$quick 9 10";;
        ble-wait) colors=blue; on=0.15; off=0.15; blinks="$quick $quick";;
        ble-pair) colors='green blue'; on=0.15; off=0.15; blinks="$quick $quick";;
        ble-accepted) colors=blue;;
        access-point) colors='green blue'; on=1; off=1; blinks='1 2 3';;
        ethernet) colors=green;;
        wifi) colors=blue;;
        ethernet-active) colors=green; on=1.2; off=0.15; blinks='1 2 3 4';;
        wifi-active) colors=blue; on=1.2; off=0.15; blinks='1 2 3 4';;
        *) return 1;;
    esac
}

# Show the selected pattern for about 5 s. A mode change ends blinking early.
show_pattern() {
    if [ -z "$blinks" ]; then
        set_colors "$colors" || :
        sleep 5
        return
    fi
    shown_mode=$mode
    for _ in $blinks; do
        set_colors "$colors" || { sleep 5; return; }
        sleep "$on"
        set_colors '' || { sleep 5; return; }
        sleep "$off"
        read_mode
        [ "$mode" = "$shown_mode" ] || return 0
    done
}

# The Wi-Fi driver reports a carrier from boot until the first disconnect. Only
# operstate shows whether wpa_supplicant joined a network.
has_link() {
    operstate=/sys/class/net/$1/operstate
    [ -r "$operstate" ] && IFS= read -r link <"$operstate" && [ "$link" = up ]
}

has_address() {
    ip addr show dev "$1" scope global 2>/dev/null |
        awk '($1 == "inet" || $1 == "inet6") && !/ tentative| dadfailed/ {found=1} END {exit !found}'
}

state() {
    if [ ! -e /run/jetkvm-ready ]; then echo boot; return; fi
    marker=/run/q1-ble-state
    if [ -f "$marker" ] && { ! flock -s -n 9; } 2>/dev/null 9<"$marker"; then
        case "$(cat "$marker")" in
            1) echo ble-wait; return;;
            P) echo ble-pair; return;;
            2|3|4) echo ble-accepted; return;;
        esac
    fi
    linked=0
    for iface in eth0 wlan0; do
        has_link "$iface" 2>/dev/null || continue
        linked=1
        has_address "$iface" || continue
        if [ "$iface" = eth0 ]; then transport=ethernet; else transport=wifi; fi
        marker=/run/jetkvm-control-active
        if [ -f "$marker" ] && { ! flock -s -n 9; } 2>/dev/null 9<"$marker"; then
            echo "$transport-active"
        else
            echo "$transport"
        fi
        return
    done
    if [ -e /run/q1-ap-active ]; then echo access-point; return; fi
    if [ "$linked" = 1 ]; then echo address; return; fi
    if [ -S /run/wpa_supplicant/wlan0 ]; then
        if wpa_cli -p /run/wpa_supplicant -i wlan0 status 2>/dev/null |
                grep -Eq '^wpa_state=(SCANNING|AUTHENTICATING|ASSOCIATING|ASSOCIATED|4WAY_HANDSHAKE|GROUP_HANDSHAKE)$'; then
            echo wifi-search
            return
        fi
    fi
    echo offline
}

case "${1:-monitor}" in
    boot)
        configure_port_led link 1 0 || :
        configure_port_led act 0 1 || :
        setup_status_led && select_pattern boot && set_colors "$colors"
        exit $?;;
    monitor) ;;
    *) exit 2;;
esac
setup_status_led || :
prev_mode=
link_ready=0
act_ready=0
while :; do
    read_mode
    if [ "$mode" != "$prev_mode" ]; then
        prev_mode=$mode
        if [ "$mode" = normal ]; then
            link_ready=0
            act_ready=0
        else
            disable_port_led link || :
            disable_port_led act || :
            link_ready=1
            act_ready=1
        fi
    fi
    if [ "$mode" = normal ]; then
        if [ "$link_ready" = 0 ] && configure_port_led link 1 0; then link_ready=1; fi
        if [ "$act_ready" = 0 ] && configure_port_led act 0 1; then act_ready=1; fi
    fi
    if [ "$mode" = off ]; then select_pattern off; else select_pattern "$(state)"; fi
    show_pattern
done
