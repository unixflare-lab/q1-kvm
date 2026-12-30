package kvm

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jetkvm/kvm/internal/usbgadget"
)

func TestQ1UsbNetworkSetting(t *testing.T) {
	useQ1(t)
	t.Cleanup(func() { q1UsbNetwork = usbgadget.EthernetDevice{} })
	if status, err := rpcGetQ1UsbNetwork(); err != nil || status.Enabled || status.Active || status.Adapter != usbgadget.EthernetRNDIS {
		t.Fatalf("a new device must not pass its network on: %+v, %v", status, err)
	}
	if err := rpcSetQ1UsbNetwork(true, "ncm"); err == nil {
		t.Fatal("accepted an adapter the kernel does not have")
	}

	// The running adapter already matches, so saving must not restart the device.
	q1UsbNetwork = usbgadget.EthernetDevice{Kind: usbgadget.EthernetECM, HostAddress: "02:00:5e:00:53:01"}
	if err := rpcSetQ1UsbNetwork(true, usbgadget.EthernetECM); err != nil {
		t.Fatal(err)
	}
	config = nil
	LoadConfig()
	status, err := rpcGetQ1UsbNetwork()
	if err != nil || !status.Enabled || !status.Active || status.Adapter != usbgadget.EthernetECM {
		t.Fatalf("the setting did not survive a restart: %+v, %v", status, err)
	}

	// Changing other USB settings must keep the adapter, but not store it there.
	if effectiveUsbDevices().Ethernet != q1UsbNetwork {
		t.Fatal("the gadget would lose the adapter")
	}
	if stored, _ := json.Marshal(config.UsbDevices); strings.Contains(strings.ToLower(string(stored)), "ethernet") {
		t.Fatalf("the adapter is a part of the USB settings: %s", stored)
	}
}

func TestQ1UsbNetworkExcludesSerialConsole(t *testing.T) {
	useQ1(t)
	config.UsbDevices.SerialConsole = true
	if err := rpcSetQ1UsbNetwork(true, usbgadget.EthernetRNDIS); !errors.Is(err, usbgadget.ErrEthernetWithSerialConsole) {
		t.Fatalf("network beside the serial console: %v", err)
	}
	config.UsbDevices.SerialConsole = false
	config.Q1UsbNetwork.Enabled = true
	if err := rpcSetUsbDeviceState("serialConsole", true); !errors.Is(err, usbgadget.ErrEthernetWithSerialConsole) {
		t.Fatalf("serial console beside the network: %v", err)
	}
	if err := rpcSetUsbDevices(usbgadget.Devices{Keyboard: true, SerialConsole: true}); !errors.Is(err, usbgadget.ErrEthernetWithSerialConsole) {
		t.Fatalf("serial console beside the network: %v", err)
	}
	if config.UsbDevices.SerialConsole {
		t.Fatal("the rejected setting was stored")
	}
}
