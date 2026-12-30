package q1usbnet

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"github.com/vishvananda/netlink"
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

// Setup puts the Ethernet port behind the bridge. Call it before anything
// configures eth0. A restarted app finds the bridge and keeps it. After an
// error the Ethernet port is eth0 again.
func Setup() error {
	lan, err := port()
	if err != nil {
		return fmt.Errorf("no Ethernet port: %w", err)
	}
	if lan.Attrs().Name == Port {
		if existing, err := netlink.LinkByName(Bridge); err == nil {
			if existing.Type() == "bridge" && lan.Attrs().MasterIndex == existing.Attrs().Index {
				return nil
			}
			return fmt.Errorf("%s and %s exist without a bridge", Port, Bridge)
		}
	}
	if err := create(lan); err != nil {
		return errors.Join(err, restore(lan))
	}
	return nil
}

func create(lan netlink.Link) error {
	// The kernel renames only an interface that is down.
	if err := netlink.LinkSetDown(lan); err != nil {
		return fmt.Errorf("stop the Ethernet port: %w", err)
	}
	if err := netlink.LinkSetName(lan, Port); err != nil {
		return fmt.Errorf("rename the Ethernet port: %w", err)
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
// its own access point as without the bridge.
func Run(ctx context.Context, logger *zerolog.Logger) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var lastErr string
	for {
		changed, err := reconcile()
		switch {
		case err != nil && err.Error() != lastErr:
			lastErr = err.Error()
			logger.Warn().Err(err).Msg("cannot update the USB network")
		case err == nil:
			lastErr = ""
			if changed {
				logger.Info().Bool("ethernet_link", hasCarrier(Port)).Msg("USB network updated")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func reconcile() (bool, error) {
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
