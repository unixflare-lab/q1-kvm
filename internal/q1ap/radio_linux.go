//go:build linux

package q1ap

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/insomniacslk/dhcp/dhcpv4"
	"github.com/insomniacslk/dhcp/dhcpv4/server4"
	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netlink/nl"
	"golang.org/x/sys/unix"
)

const (
	apInterface      = "ap0"
	stationInterface = "wlan0"
	runDir           = "/run/q1-ap"
	marker           = "/run/q1-ap-active" // read by the LED script

	nl80211NewInterface = 7
	nl80211DelInterface = 8
	nl80211AttrIfindex  = 3
	nl80211AttrIfname   = 4
	nl80211AttrIftype   = 5
	nl80211IftypeAP     = 3
)

var supplicant = "/usr/sbin/wpa_supplicant"

// createInterface adds an access point interface next to the station on the
// same radio, so saved networks can still connect.
func createInterface() error {
	station, err := net.InterfaceByName(stationInterface)
	if err != nil {
		return err
	}
	return nl80211(nl80211NewInterface,
		nl.NewRtAttr(nl80211AttrIfindex, nl.Uint32Attr(uint32(station.Index))),
		nl.NewRtAttr(nl80211AttrIfname, nl.ZeroTerminated(apInterface)),
		nl.NewRtAttr(nl80211AttrIftype, nl.Uint32Attr(nl80211IftypeAP)))
}

// removeInterface uses nl80211 because the kernel refuses to delete Wi-Fi
// interfaces the way it deletes other links.
func removeInterface() error {
	iface, err := net.InterfaceByName(apInterface)
	if err != nil {
		if _, statErr := os.Stat("/sys/class/net/" + apInterface); os.IsNotExist(statErr) {
			return nil
		}
		return err
	}
	return nl80211(nl80211DelInterface, nl.NewRtAttr(nl80211AttrIfindex, nl.Uint32Attr(uint32(iface.Index))))
}

func nl80211(command uint8, attributes ...*nl.RtAttr) error {
	family, err := netlink.GenlFamilyGet("nl80211")
	if err != nil {
		return err
	}
	req := nl.NewNetlinkRequest(int(family.ID), unix.NLM_F_ACK)
	req.AddData(&nl.Genlmsg{Command: command})
	for _, a := range attributes {
		req.AddData(a)
	}
	_, err = req.Execute(unix.NETLINK_GENERIC, 0)
	return err
}

func supplicantConfig(ssid, psk string) string {
	security := "key_mgmt=SAE\n\tieee80211w=2\n\tsae_password=\"" + DefaultPassword + "\""
	if psk != "" {
		security = "key_mgmt=WPA-PSK\n\tpsk=" + psk
	}
	security += "\n\tproto=RSN\n\tpairwise=CCMP\n\tgroup=CCMP"
	return fmt.Sprintf("ctrl_interface=%s/ctrl\nnetwork={\n\tssid=%x\n\tmode=2\n\tfrequency=2437\n\t%s\n}\n", runDir, ssid, security)
}

// running is one access point with its services.
type running struct {
	byDefault bool // uses the default password
	cmd       *exec.Cmd
	exit      chan struct{}
	close     []func()
}

func (r *running) failed() bool {
	select {
	case <-r.exit:
		return true
	default:
		return false
	}
}

func (r *running) stop() {
	_ = os.Remove(marker)
	for i := len(r.close) - 1; i >= 0; i-- {
		r.close[i]()
	}
}

func start(ctx context.Context, ssid, psk string) (r *running, err error) {
	r = &running{byDefault: psk == "", exit: make(chan struct{})}
	defer func() {
		if err != nil {
			r.stop()
		}
	}()
	if err = removeInterface(); err != nil {
		return r, fmt.Errorf("remove old interface: %w", err)
	}
	if err = createInterface(); err != nil {
		return r, fmt.Errorf("create interface: %w", err)
	}
	r.close = append(r.close, func() {
		if err := removeInterface(); err != nil {
			logger.Warn().Err(err).Msg("failed to remove the access point interface")
		}
	})
	if err = os.MkdirAll(runDir, 0o700); err != nil {
		return r, err
	}
	conf := filepath.Join(runDir, "ap.conf")
	if err = os.WriteFile(conf, []byte(supplicantConfig(ssid, psk)), 0o600); err != nil {
		return r, err
	}
	r.cmd = exec.Command(supplicant, "-Dnl80211", "-i", apInterface, "-c", conf)
	r.cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	if err = r.cmd.Start(); err != nil {
		return r, err
	}
	go func() { _ = r.cmd.Wait(); close(r.exit) }()
	r.close = append(r.close, func() {
		_ = r.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-r.exit:
		case <-time.After(5 * time.Second):
			_ = r.cmd.Process.Kill()
			<-r.exit
		}
	})
	link, err := netlink.LinkByName(apInterface)
	if err != nil {
		return r, err
	}
	if err = netlink.AddrAdd(link, &netlink.Addr{IPNet: &net.IPNet{IP: Address.AsSlice(), Mask: net.CIDRMask(prefixBits, 32)}}); err != nil {
		return r, fmt.Errorf("set address: %w", err)
	}
	// The carrier appears once the network is on the air.
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		carrier, _ := os.ReadFile("/sys/class/net/" + apInterface + "/carrier")
		if strings.TrimSpace(string(carrier)) == "1" {
			break
		}
		if r.failed() || ctx.Err() != nil || time.Now().After(deadline) {
			return r, errors.New("access point did not start")
		}
	}
	pool := &leases{}
	dhcp, err := server4.NewServer(apInterface, &net.UDPAddr{IP: net.IPv4zero, Port: dhcpv4.ServerPort}, func(conn net.PacketConn, peer net.Addr, m *dhcpv4.DHCPv4) {
		if out := pool.reply(m, time.Now()); out != nil {
			_, _ = conn.WriteTo(out.ToBytes(), peer)
		}
	})
	if err != nil {
		return r, fmt.Errorf("start DHCP: %w", err)
	}
	go func() { _ = dhcp.Serve() }()
	r.close = append(r.close, func() { _ = dhcp.Close() })
	dns, err := net.ListenPacket("udp4", netip.AddrPortFrom(Address, 53).String())
	if err != nil {
		return r, fmt.Errorf("start DNS: %w", err)
	}
	go serveDNS(dns)
	r.close = append(r.close, func() { _ = dns.Close() })
	return r, os.WriteFile(marker, nil, 0o644)
}

// online reports whether Ethernet or the Wi-Fi station has an address.
func online() bool {
	for _, name := range []string{"eth0", stationInterface} {
		iface, err := net.InterfaceByName(name)
		if err != nil || iface.Flags&net.FlagRunning == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ip, ok := a.(*net.IPNet); ok && ip.IP.IsGlobalUnicast() {
				return true
			}
		}
	}
	return false
}
