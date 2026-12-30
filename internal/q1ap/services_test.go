package q1ap

import (
	"net"
	"testing"
	"time"

	"github.com/insomniacslk/dhcp/dhcpv4"
	"golang.org/x/net/dns/dnsmessage"
)

func TestDHCP(t *testing.T) {
	now := time.Unix(1000, 0)
	l := &leases{}
	mac := net.HardwareAddr{2, 0, 0, 0, 0, 1}
	discover, err := dhcpv4.NewDiscovery(mac)
	if err != nil {
		t.Fatal(err)
	}
	offer := l.reply(discover, now)
	if offer == nil || offer.MessageType() != dhcpv4.MessageTypeOffer || offer.YourIPAddr.String() != "192.168.77.10" {
		t.Fatalf("offer: %v", offer)
	}
	request, err := dhcpv4.NewRequestFromOffer(offer)
	if err != nil {
		t.Fatal(err)
	}
	ack := l.reply(request, now)
	if ack == nil || ack.MessageType() != dhcpv4.MessageTypeAck || !ack.YourIPAddr.Equal(offer.YourIPAddr) || !ack.DNS()[0].Equal(net.IP(Address.AsSlice())) {
		t.Fatalf("ack: %v", ack)
	}
	stale, err := dhcpv4.NewDiscovery(mac, dhcpv4.WithMessageType(dhcpv4.MessageTypeRequest), dhcpv4.WithOption(dhcpv4.OptRequestedIPAddress(net.IP{10, 0, 0, 5})))
	if err != nil {
		t.Fatal(err)
	}
	if nak := l.reply(stale, now); nak == nil || nak.MessageType() != dhcpv4.MessageTypeNak {
		t.Fatalf("address of another network: %v", nak)
	}
	foreign, _ := dhcpv4.NewDiscovery(mac, dhcpv4.WithMessageType(dhcpv4.MessageTypeRequest), dhcpv4.WithOption(dhcpv4.OptServerIdentifier(net.IP{10, 0, 0, 1})))
	if l.reply(foreign, now) != nil {
		t.Fatal("answered a request to another server")
	}
}

func TestLeasePool(t *testing.T) {
	now := time.Unix(1000, 0)
	l := &leases{}
	seen := map[string]bool{}
	for i := range poolSize {
		seen[l.assign(string(rune('a'+i)), now).String()] = true
	}
	if len(seen) != poolSize || l.assign("late", now) != nil {
		t.Fatal("pool handed out an address twice")
	}
	if l.assign("late", now.Add(leaseTime)) == nil {
		t.Fatal("expired address not reused")
	}
}

func TestDNS(t *testing.T) {
	ask := func(kind dnsmessage.Type) dnsmessage.Message {
		m := dnsmessage.Message{Header: dnsmessage.Header{ID: 7, RecursionDesired: true}, Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName("captive.apple.com."), Type: kind, Class: dnsmessage.ClassINET}}}
		b, err := m.Pack()
		if err != nil {
			t.Fatal(err)
		}
		var r dnsmessage.Message
		if err := r.Unpack(answerDNS(b)); err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := ask(dnsmessage.TypeA)
	if r.ID != 7 || len(r.Answers) != 1 || r.Answers[0].Body.(*dnsmessage.AResource).A != Address.As4() {
		t.Fatalf("A: %+v", r)
	}
	if r := ask(dnsmessage.TypeAAAA); len(r.Answers) != 0 || r.RCode != dnsmessage.RCodeSuccess {
		t.Fatalf("AAAA: %+v", r)
	}
	for _, junk := range [][]byte{nil, {1, 2, 3}, make([]byte, 12)} {
		if answerDNS(junk) != nil {
			t.Fatal("answered junk")
		}
	}
}
