package q1usbnet

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// PortAddress returns the MAC address of the Ethernet port, with or without
// the bridge.
func PortAddress() (net.HardwareAddr, error) {
	link, err := port()
	if err != nil {
		return nil, err
	}
	return link.Attrs().HardwareAddr, nil
}

func port() (netlink.Link, error) {
	link, err := netlink.LinkByName(Port)
	if errors.As(err, &netlink.LinkNotFoundError{}) {
		return netlink.LinkByName(Bridge)
	}
	return link, err
}

// Network passes the Ethernet network on to the computer.
type Network struct {
	limiter *limiter
	governor
	usb int // index of the USB adapter that has the limiter
}

// Start puts the Ethernet port behind the bridge. Call it before anything
// configures eth0. A restarted app finds the bridge and keeps it. After an
// error the Ethernet port is eth0 again. Without the limiter there is no
// network either: a download would then stop the KVM.
func Start(computer net.HardwareAddr) (*Network, error) {
	l, err := newLimiter(computer)
	if err != nil {
		return nil, err
	}
	n := &Network{limiter: l, governor: *newGovernor()}
	if err := l.setRate(n.rate); err != nil {
		l.close()
		return nil, fmt.Errorf("set the rate: %w", err)
	}
	if err := n.setup(); err != nil {
		l.close()
		return nil, err
	}
	return n, nil
}

func (n *Network) setup() error {
	lan, err := port()
	if err != nil {
		return fmt.Errorf("no Ethernet port: %w", err)
	}
	if lan.Attrs().Name == Port {
		if existing, err := netlink.LinkByName(Bridge); err == nil {
			if existing.Type() == "bridge" && lan.Attrs().MasterIndex == existing.Attrs().Index {
				return n.limiter.attach(lan, n.limiter.lan)
			}
			return fmt.Errorf("%s and %s exist without a bridge", Port, Bridge)
		}
	}
	if err := n.create(lan); err != nil {
		return errors.Join(err, restore(lan))
	}
	return nil
}

func (n *Network) create(lan netlink.Link) error {
	// The kernel renames only an interface that is down.
	if err := netlink.LinkSetDown(lan); err != nil {
		return fmt.Errorf("stop the Ethernet port: %w", err)
	}
	if err := netlink.LinkSetName(lan, Port); err != nil {
		return fmt.Errorf("rename the Ethernet port: %w", err)
	}
	if err := n.limiter.attach(lan, n.limiter.lan); err != nil {
		return err
	}
	attrs := netlink.NewLinkAttrs()
	attrs.Name = Bridge
	// The router must keep seeing the address of the Ethernet port.
	attrs.HardwareAddr = lan.Attrs().HardwareAddr
	// Snooping would drop multicast (mDNS, IPv6 neighbors) in a network
	// without an IGMP querier.
	snooping := false
	if err := netlink.LinkAdd(&netlink.Bridge{LinkAttrs: attrs, MulticastSnooping: &snooping}); err != nil {
		return fmt.Errorf("create the bridge: %w", err)
	}
	bridge, err := netlink.LinkByName(Bridge)
	if err != nil {
		return err
	}
	if err := attach(lan, Port, bridge); err != nil {
		return err
	}
	if err := netlink.LinkSetUp(bridge); err != nil {
		return fmt.Errorf("start the bridge: %w", err)
	}
	// The LEDs of the Ethernet port follow the port, not the bridge.
	leds, _ := filepath.Glob("/sys/class/leds/eth:*/device_name")
	for _, led := range leds {
		_ = os.WriteFile(led, []byte(Port), 0o644)
	}
	return nil
}

func restore(lan netlink.Link) error {
	if bridge, err := netlink.LinkByName(Bridge); err == nil && bridge.Type() == "bridge" {
		if err := netlink.LinkDel(bridge); err != nil {
			return err
		}
	}
	_ = netlink.LinkSetDown(lan)
	_ = netlink.LinkSetXdpFdWithFlags(lan, -1, unix.XDP_FLAGS_SKB_MODE)
	_ = setIPv6(Port, true)
	return errors.Join(netlink.LinkSetName(lan, Bridge), netlink.LinkSetUp(lan))
}

// attach makes link a port of the bridge. A port has no address of its own.
func attach(link netlink.Link, name string, bridge netlink.Link) error {
	if err := setIPv6(name, false); err != nil {
		return err
	}
	if err := netlink.LinkSetMaster(link, bridge); err != nil {
		return fmt.Errorf("add %s to the bridge: %w", name, err)
	}
	if err := netlink.LinkSetUp(link); err != nil {
		return fmt.Errorf("start %s: %w", name, err)
	}
	return nil
}

func setIPv6(name string, enabled bool) error {
	value := "1"
	if enabled {
		value = "0"
	}
	err := os.WriteFile("/proc/sys/net/ipv6/conf/"+name+"/disable_ipv6", []byte(value), 0o644)
	if errors.Is(err, os.ErrNotExist) {
		return nil // a kernel without IPv6
	}
	return err
}

// Connected reports whether the computer uses the USB adapter.
func Connected() bool { return hasCarrier(Gadget) }

// Reading carrier fails while the interface is down.
func hasCarrier(name string) bool {
	b, err := os.ReadFile("/sys/class/net/" + name + "/carrier")
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

// Run keeps the USB adapter in the bridge while the Ethernet port has a link.
// Without a link it stops the adapter: the computer can then use another
// connection, and the bridge loses its carrier, so the Q1 moves to Wi-Fi or
// its own access point as without the bridge. It also adapts the rate.
func (n *Network) Run(ctx context.Context, logger *zerolog.Logger) {
	defer n.limiter.close()
	const interval = 500 * time.Millisecond
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	report := func(err error, last *string, message string) {
		if err == nil {
			*last = ""
		} else if err.Error() != *last {
			*last = err.Error()
			logger.Warn().Err(err).Msg(message)
		}
	}
	var linkErr, rateErr string
	var logged time.Time
	load := readLoad()
	passed, _, _ := n.limiter.counters()
	for tick := 0; ; tick++ {
		if tick%2 == 0 {
			changed, err := n.reconcile()
			report(err, &linkErr, "cannot update the USB network")
			if changed && err == nil {
				logger.Info().Bool("ethernet_link", hasCarrier(Port)).Msg("USB network updated")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		now := readLoad()
		total, dropped, err := n.limiter.counters()
		used := float64(total-passed) * 8 / now.at.Sub(load.at).Seconds()
		idle := now.idleSince(load)
		if err == nil {
			err = n.limiter.setRate(n.step(idle, used))
		}
		report(err, &rateErr, "cannot limit the USB network")
		if used > 2e6 && time.Since(logged) > 10*time.Second {
			logged = time.Now()
			logger.Info().Float64("mbit", math.Round(used/1e5)/10).Float64("limit", math.Round(n.rate/1e5)/10).
				Int("cpu_idle", int(idle*100)).Uint64("dropped", dropped).Msg("USB network in use")
		}
		load, passed = now, total
	}
}

func readLoad() processorLoad {
	b, _ := os.ReadFile("/proc/stat")
	return parseLoad(string(b), time.Now())
}

func (n *Network) reconcile() (bool, error) {
	usb, err := netlink.LinkByName(Gadget)
	if errors.As(err, &netlink.LinkNotFoundError{}) {
		return false, nil // the gadget is not bound yet
	}
	if err != nil {
		return false, err
	}
	bridge, err := netlink.LinkByName(Bridge)
	if err != nil {
		return false, err
	}
	up := usb.Attrs().Flags&net.FlagUp != 0
	attached := usb.Attrs().MasterIndex == bridge.Attrs().Index
	if hasCarrier(Port) {
		if n.usb != usb.Attrs().Index {
			if err := n.limiter.attach(usb, n.limiter.usb); err != nil {
				return false, err
			}
			n.usb = usb.Attrs().Index
		}
		if up && attached {
			return false, nil
		}
		return true, attach(usb, Gadget, bridge)
	}
	if !up {
		return false, nil
	}
	return true, netlink.LinkSetDown(usb)
}
