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
	var n *Network
	reconciled := func() {
		t.Helper()
		_, err := n.reconcile()
		check(err)
		if changed, err := n.reconcile(); err != nil || changed {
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
	computer, _ := net.ParseMAC("02:00:5e:00:53:07")
	n, err = Start(computer)
	check(err)
	n, err = Start(computer) // a restarted app
	check(err)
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

	testLimiter(t, n, computer)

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
	n, err = Start(computer)
	check(err)
	check(frame("router", "router"))
}

// testLimiter floods the bridge in both directions. The governor is not
// running, so the rate stays.
func testLimiter(t *testing.T, n *Network, computer net.HardwareAddr) {
	t.Helper()
	other, _ := net.ParseMAC("02:00:5e:00:53:08")
	// The emulated processor sends only a few Mbit/s.
	const duration = 1500 * time.Millisecond
	for _, c := range []struct {
		from, to    string
		destination net.HardwareAddr
		rate        float64
		limited     bool
		size        int
	}{
		{"router", "pc", computer, 0.6e6, true, 1500},
		{"pc", "router", other, 0.6e6, true, 1500},
		{"router", "pc", computer, 0.2e6, true, 1500},
		{"router", "pc", other, 0.2e6, false, 1500},    // not for the computer
		{"router", "pc", computer, 0.01e6, false, 100}, // small frames always pass
	} {
		if err := n.limiter.setRate(c.rate); err != nil {
			t.Fatal(err)
		}
		before, _, _ := n.limiter.counters()
		start := time.Now()
		sent, received := flood(t, c.from, c.to, c.destination, c.size, duration)
		seconds := time.Since(start).Seconds()
		after, dropped, err := n.limiter.counters()
		if err != nil {
			t.Fatal(err)
		}
		got := float64(received*c.size*8) / seconds
		t.Logf("%s > %s, %4d bytes, rate %4.2f: sent %5.2f, received %5.2f Mbit/s, dropped %d", c.from, c.to, c.size, c.rate/1e6,
			float64(sent*c.size*8)/seconds/1e6, got/1e6, dropped)
		switch {
		case !c.limited && received < sent*9/10:
			t.Errorf("%d of %d frames were lost", sent-received, sent)
		case c.limited && float64(sent*c.size*8)/seconds < 2*c.rate:
			t.Errorf("the flood was too slow for a test")
		case c.limited && (got < c.rate*0.7 || got > c.rate*1.1+(burst+1500)*8/seconds):
			t.Errorf("received %.2f Mbit/s", got/1e6)
		}
		// The kernel sends a few frames of its own.
		counted := int(after-before) > received*c.size/2
		if counted != (c.to == "router" || bytes.Equal(c.destination, computer)) {
			t.Errorf("counted: %t", counted)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func flood(t *testing.T, from, to string, destination net.HardwareAddr, size int, duration time.Duration) (sent, received int) {
	t.Helper()
	const kind = 0x88b5
	protocol := uint16(kind&0xff<<8 | kind>>8)
	socket := func(name string) (int, *unix.SockaddrLinklayer) {
		iface, err := net.InterfaceByName(name)
		if err != nil {
			t.Fatal(err)
		}
		fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_RAW, int(protocol))
		if err != nil {
			t.Fatal(err)
		}
		address := &unix.SockaddrLinklayer{Protocol: protocol, Ifindex: iface.Index, Halen: 6}
		if err := unix.Bind(fd, address); err != nil {
			t.Fatal(err)
		}
		_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUFFORCE, 16<<20)
		return fd, address
	}
	out, address := socket(from)
	defer unix.Close(out)
	in, _ := socket(to)
	defer unix.Close(in)
	if link, err := netlink.LinkByName(to); err == nil {
		_ = netlink.SetPromiscOn(link)
	}
	packet := make([]byte, size)
	copy(packet, destination)
	copy(packet[6:], []byte{2, 0, 0x5e, 0, 0x53, 9, kind >> 8, kind & 0xff})
	buffer := make([]byte, 2048)
	drain := func() {
		for {
			n, _, err := unix.Recvfrom(in, buffer, unix.MSG_DONTWAIT)
			if err != nil {
				return
			}
			if bytes.Equal(buffer[:n], packet) {
				received++
			}
		}
	}
	for end := time.Now().Add(duration); time.Now().Before(end); {
		for range 20 {
			if err := unix.Sendto(out, packet, 0, address); err == nil {
				sent++
			}
		}
		drain()
	}
	time.Sleep(50 * time.Millisecond)
	drain()
	return sent, received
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
