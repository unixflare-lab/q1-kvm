package q1ap

import (
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/insomniacslk/dhcp/dhcpv4"
	"golang.org/x/net/dns/dnsmessage"
)

// Address is the Q1 on its own network. The subnet is uncommon in home routers.
var Address = netip.MustParseAddr("192.168.77.1")

const (
	prefixBits = 24
	poolFirst  = 10
	poolSize   = 50
	leaseTime  = 10 * time.Minute
)

type lease struct {
	mac     string
	expires time.Time
}

// leases hands out addresses. They live in memory: a client asks again.
type leases struct {
	mu   sync.Mutex
	used [poolSize]lease
}

func (l *leases) address(i int) net.IP {
	b := Address.As4()
	b[3] = byte(poolFirst + i)
	return net.IP(b[:])
}

// assign keeps the address of a known client, else takes the one free longest.
func (l *leases) assign(mac string, now time.Time) net.IP {
	l.mu.Lock()
	defer l.mu.Unlock()
	pick := -1
	for i, v := range l.used {
		if v.mac == mac {
			pick = i
			break
		}
		if !now.Before(v.expires) && (pick < 0 || v.expires.Before(l.used[pick].expires)) {
			pick = i
		}
	}
	if pick < 0 {
		return nil
	}
	l.used[pick] = lease{mac: mac, expires: now.Add(leaseTime)}
	return l.address(pick)
}

func (l *leases) release(mac string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range l.used {
		if l.used[i].mac == mac {
			l.used[i] = lease{}
		}
	}
}

// reply answers one DHCP message, or returns nil.
func (l *leases) reply(m *dhcpv4.DHCPv4, now time.Time) *dhcpv4.DHCPv4 {
	server := net.IP(Address.AsSlice())
	if m == nil || m.OpCode != dhcpv4.OpcodeBootRequest || len(m.ClientHWAddr) != 6 {
		return nil
	}
	if id := m.ServerIdentifier(); id != nil && !id.Equal(server) {
		return nil
	}
	mac := m.ClientHWAddr.String()
	kind := dhcpv4.MessageTypeOffer
	switch m.MessageType() {
	case dhcpv4.MessageTypeDiscover:
	case dhcpv4.MessageTypeRequest:
		kind = dhcpv4.MessageTypeAck
	case dhcpv4.MessageTypeRelease:
		l.release(mac)
		return nil
	default:
		return nil
	}
	ip := l.assign(mac, now)
	if ip == nil {
		return nil
	}
	if kind == dhcpv4.MessageTypeAck {
		want := m.RequestedIPAddress()
		if want == nil || want.IsUnspecified() {
			want = m.ClientIPAddr
		}
		// A client that comes from another network has to start over.
		if !want.Equal(ip) {
			nak, err := dhcpv4.NewReplyFromRequest(m, dhcpv4.WithMessageType(dhcpv4.MessageTypeNak), dhcpv4.WithServerIP(server),
				dhcpv4.WithOption(dhcpv4.OptServerIdentifier(server)))
			if err != nil {
				return nil
			}
			return nak
		}
	}
	out, err := dhcpv4.NewReplyFromRequest(m,
		dhcpv4.WithMessageType(kind), dhcpv4.WithYourIP(ip), dhcpv4.WithServerIP(server),
		dhcpv4.WithOption(dhcpv4.OptServerIdentifier(server)),
		dhcpv4.WithOption(dhcpv4.OptSubnetMask(net.CIDRMask(prefixBits, 32))),
		dhcpv4.WithOption(dhcpv4.OptIPAddressLeaseTime(leaseTime)),
		dhcpv4.WithOption(dhcpv4.OptRouter(server)),
		dhcpv4.WithOption(dhcpv4.OptDNS(server)))
	if err != nil {
		return nil
	}
	return out
}

// answerDNS resolves every name to the Q1, so any address typed in the browser
// and the connectivity check of a phone lead to its page.
func answerDNS(query []byte) []byte {
	var p dnsmessage.Parser
	h, err := p.Start(query)
	if err != nil || h.Response || h.OpCode != 0 {
		return nil
	}
	q, err := p.Question()
	if err != nil {
		return nil
	}
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: h.ID, Response: true, Authoritative: true, RecursionDesired: h.RecursionDesired, RecursionAvailable: true})
	b.EnableCompression()
	if b.StartQuestions() != nil || b.Question(q) != nil || b.StartAnswers() != nil {
		return nil
	}
	if q.Type == dnsmessage.TypeA && q.Class == dnsmessage.ClassINET {
		if b.AResource(dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class, TTL: 5}, dnsmessage.AResource{A: Address.As4()}) != nil {
			return nil
		}
	}
	out, err := b.Finish()
	if err != nil {
		return nil
	}
	return out
}

func serveDNS(conn net.PacketConn) {
	buf := make([]byte, 1500)
	for {
		n, peer, err := conn.ReadFrom(buf)
		if err != nil {
			return
		}
		if out := answerDNS(buf[:n]); out != nil {
			_, _ = conn.WriteTo(out, peer)
		}
	}
}
