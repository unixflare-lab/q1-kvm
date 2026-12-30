//go:build linux

package q1usbnet

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// TestBridgeInGuest renames eth0, so it runs only in the virtual machine of
// tools/q1-system-test/bridge.py. Virtual cables stand for the router
// (router - eth0) and the computer (usb0 - pc).
func TestBridgeInGuest(t *testing.T) {
	cmdline, _ := os.ReadFile("/proc/cmdline")
	if !strings.Contains(string(cmdline), "q1.test=bridge") {
		t.Skip("requires a disposable virtual machine")
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	find := func(name string) netlink.Link {
		t.Helper()
		link, err := netlink.LinkByName(name)
		check(err)
		return link
	}
	cable := func(near, far string) {
		attrs := netlink.NewLinkAttrs()
		attrs.Name = near
		check(netlink.LinkAdd(&netlink.Veth{LinkAttrs: attrs, PeerName: far}))
		check(netlink.LinkSetUp(find(near)))
		check(netlink.LinkSetUp(find(far)))
	}
	reconciled := func() {
		t.Helper()
		_, err := reconcile()
		check(err)
		if changed, err := reconcile(); err != nil || changed {
			t.Fatalf("not stable: changed=%t, %v", changed, err)
		}
	}
	carrier := func(name string, want bool) {
		t.Helper()
		for range 40 {
			if hasCarrier(name) == want {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("carrier of %s is not %t", name, want)
	}

	cable("eth0", "router")
	address, err := PortAddress()
	check(err)
	check(Setup())
	check(Setup()) // a restarted app
	bridge, lan := find(Bridge), find(Port)
	if bridge.Type() != "bridge" || !bytes.Equal(bridge.Attrs().HardwareAddr, address) || lan.Attrs().MasterIndex != bridge.Attrs().Index {
		t.Fatalf("eth0 is %s with %s, port in %d", bridge.Type(), bridge.Attrs().HardwareAddr, lan.Attrs().MasterIndex)
	}
	if again, err := PortAddress(); err != nil || !bytes.Equal(again, address) {
		t.Fatalf("port address %s, %v", again, err)
	}
	carrier(Bridge, true)
	reconciled() // the gadget is not bound yet
	if Connected() {
		t.Fatal("connected without an adapter")
	}

	cable("usb0", "pc")
	reconciled()
	carrier(Bridge, true)
	if !Connected() {
		t.Fatal("the adapter is not running")
	}
	check(frame("pc", "router"))
	check(frame("router", "pc"))

	// Unplugged: eth0 must lose its link although the computer is there.
	check(netlink.LinkSetDown(find("router")))
	carrier(Port, false)
	reconciled()
	carrier(Bridge, false)
	carrier("pc", false)
	if Connected() {
		t.Fatal("the computer still has a link")
	}
	check(netlink.LinkSetUp(find("router")))
	carrier(Port, true)
	reconciled()
	carrier(Bridge, true)
	check(frame("pc", "router"))

	// After a failure the Ethernet port is eth0 again.
	check(restore(find(Port)))
	if eth := find("eth0"); eth.Type() != "veth" || !bytes.Equal(eth.Attrs().HardwareAddr, address) {
		t.Fatalf("eth0 is %s with %s", eth.Type(), eth.Attrs().HardwareAddr)
	}
	carrier("eth0", true)
	check(Setup())
	check(frame("router", "router"))
}

// frame sends a broadcast frame into one end and waits for it at the other.
// With both ends the same it only checks that sending works.
func frame(from, to string) error {
	const kind = 0x88b5 // for local experiments
	order := func(v uint16) uint16 { return v<<8 | v>>8 }
	open := func(name string) (int, int, error) {
		iface, err := net.InterfaceByName(name)
		if err != nil {
			return 0, 0, err
		}
		fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_RAW, int(order(kind)))
		if err != nil {
			return 0, 0, err
		}
		_ = unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Usec: 200000})
		return fd, iface.Index, unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: order(kind), Ifindex: iface.Index})
	}
	out, index, err := open(from)
	if err != nil {
		return err
	}
	defer unix.Close(out)
	in, _, err := open(to)
	if err != nil {
		return err
	}
	defer unix.Close(in)
	packet := append([]byte{255, 255, 255, 255, 255, 255, 2, 0, 0x5e, 0, 0x53, 9, kind >> 8, kind & 255}, make([]byte, 46)...)
	copy(packet[14:], from+">"+to)
	for range 10 {
		if err := unix.Sendto(out, packet, 0, &unix.SockaddrLinklayer{Protocol: order(kind), Ifindex: index, Halen: 6}); err != nil {
			return err
		}
		if from == to {
			return nil
		}
		buffer := make([]byte, 2048)
		n, _, err := unix.Recvfrom(in, buffer, 0)
		if err == nil && bytes.Equal(buffer[:n], packet) {
			return nil
		}
		if err != nil && !errors.Is(err, unix.EAGAIN) && !errors.Is(err, unix.EINTR) {
			return err
		}
	}
	return fmt.Errorf("no frame from %s to %s", from, to)
}
