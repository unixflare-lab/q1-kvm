// Package q1usbnet connects the computer on the USB port to the Ethernet
// network of the Q1. A bridge takes the name eth0, so everything else keeps
// working with eth0; the Ethernet port becomes lan0. The computer gets its
// address from the router, as if the cable were plugged into it.
package q1usbnet

import (
	"crypto/sha256"
	"net"
)

const (
	Bridge = "eth0"
	Port   = "lan0"
	Gadget = "usb0"
)

// Addresses returns the MAC addresses of the two ends of the USB link. They
// depend only on the address of the Ethernet port, so the computer sees the
// same adapter after every start.
func Addresses(port net.HardwareAddr) (host, device net.HardwareAddr) {
	derive := func(end string) net.HardwareAddr {
		sum := sha256.Sum256(append([]byte("q1-usb-network "+end+" "), port...))
		sum[0] = sum[0]&^0x01 | 0x02 // unicast, locally administered
		return net.HardwareAddr(sum[:6])
	}
	return derive("host"), derive("device")
}
