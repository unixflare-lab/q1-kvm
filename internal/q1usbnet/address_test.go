package q1usbnet

import (
	"bytes"
	"net"
	"testing"
)

func TestAddresses(t *testing.T) {
	port, _ := net.ParseMAC("02:00:5e:00:53:01")
	other, _ := net.ParseMAC("02:00:5e:00:53:02")
	host, device := Addresses(port)
	for _, a := range []net.HardwareAddr{host, device} {
		if len(a) != 6 || a[0]&1 != 0 || a[0]&2 == 0 || bytes.Equal(a, port) {
			t.Errorf("%s is not a unicast, locally administered address of its own", a)
		}
	}
	if bytes.Equal(host, device) {
		t.Error("both ends have the same address")
	}
	if again, _ := Addresses(port); !bytes.Equal(host, again) {
		t.Error("the address changes between starts")
	}
	if foreign, _ := Addresses(other); bytes.Equal(host, foreign) {
		t.Error("two devices give their computers the same address")
	}
}
