package usbgadget

import (
	"errors"
	"os"
	"path"
	"strings"
)

// Kinds of USB network adapter. Windows has a driver only for RNDIS, macOS only
// for ECM, Linux for both.
const (
	EthernetRNDIS = "rndis"
	EthernetECM   = "ecm"
)

// EthernetDevice is the USB network adapter of the gadget. The kernel gives it
// a network interface (usb0) once the gadget is bound.
type EthernetDevice struct {
	Kind          string // empty: no adapter
	HostAddress   string // MAC address the host uses
	DeviceAddress string // MAC address of usb0
}

// The adapter follows mass storage: both need a bulk IN endpoint, and only the
// endpoints up to 6 have a transmit FIFO that holds a 512-byte bulk packet on
// the RV1106. The notification endpoint gets 7. A serial console would need a
// third bulk IN endpoint, so the two exclude each other.
const ethernetOrder = 3500

var (
	ethernetRNDISConfig = gadgetConfigItem{
		order:       ethernetOrder,
		device:      "rndis.usb0",
		path:        []string{"functions", "rndis.usb0"},
		configPath:  []string{"rndis.usb0"},
		attrs:       gadgetAttributes{},
		inEndpoints: 2,
	}
	ethernetECMConfig = gadgetConfigItem{
		order:       ethernetOrder,
		device:      "ecm.usb0",
		path:        []string{"functions", "ecm.usb0"},
		configPath:  []string{"ecm.usb0"},
		attrs:       gadgetAttributes{},
		inEndpoints: 2,
	}
)

// Windows caches whether a device has Microsoft OS descriptors by vendor ID,
// product ID and bcdDevice, so the gadget with RNDIS has its own bcdDevice.
const rndisDeviceRevision = "0x0102"

func (u *UsbGadget) loadEthernetConfig() {
	e := u.enabledDevices.Ethernet
	for _, key := range []string{"ethernet_rndis", "ethernet_ecm"} {
		if item, ok := u.configMap[key]; ok && e.Kind != "" {
			item.attrs["host_addr"] = e.HostAddress
			item.attrs["dev_addr"] = e.DeviceAddress
		}
	}
	if e.Kind == EthernetRNDIS {
		base := u.configMap["base"].attrs
		base["bcdDevice"] = rndisDeviceRevision
		// Windows groups the two interfaces of RNDIS into one function only
		// for a device of the class "miscellaneous".
		base["bDeviceClass"] = "0xef"
		base["bDeviceSubClass"] = "0x02"
		base["bDeviceProtocol"] = "0x01"
	}
}

// prepareRNDIS writes the Microsoft OS descriptors that make Windows load its
// RNDIS driver without an INF file.
func (u *UsbGadget) prepareRNDIS() error {
	if _, err := os.Stat(gadgetPath); err != nil {
		if err := mountConfigFS(configFSPath); err != nil {
			return err
		}
	}
	dir := path.Join(u.kvmGadgetPath, "functions", ethernetRNDISConfig.device)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for name, value := range map[string]string{"compatible_id": "RNDIS", "sub_compatible_id": "5162001"} {
		file := path.Join(dir, "os_desc", "interface.rndis", name)
		current, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		if strings.TrimRight(string(current), "\x00\n") == value {
			continue
		}
		if err := os.WriteFile(file, []byte(value), 0o644); err != nil {
			return err
		}
	}
	return u.enableMSOSDescriptors()
}

// ErrEthernetWithSerialConsole: see ethernetOrder.
var ErrEthernetWithSerialConsole = errors.New("the USB controller cannot carry the network adapter and the serial console together")
