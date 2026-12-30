package usbgadget

import (
	"slices"
	"testing"
)

const testHostAddress, testDeviceAddress = "02:00:5e:00:53:01", "02:00:5e:00:53:02"

func ethernetTestGadget(devices Devices, kind string) *UsbGadget {
	devices.Ethernet = EthernetDevice{Kind: kind, HostAddress: testHostAddress, DeviceAddress: testDeviceAddress}
	return NewUsbGadgetForUDC("test", "/nonexistent", &devices, nil, nil)
}

func linkedFunctions(u *UsbGadget) (names []string) {
	for _, item := range u.getOrderedConfigItems() {
		if u.isGadgetConfigItemEnabled(item.key) && item.item.configPath != nil && item.item.configAttrs == nil {
			names = append(names, item.item.device)
		}
	}
	return names
}

func TestEthernetFunction(t *testing.T) {
	without := linkedFunctions(ethernetTestGadget(defaultUsbGadgetDevices, ""))
	for kind, name := range map[string]string{EthernetRNDIS: "rndis.usb0", EthernetECM: "ecm.usb0"} {
		u := ethernetTestGadget(defaultUsbGadgetDevices, kind)
		// Last, so that the other functions keep their interfaces and endpoints.
		if got := linkedFunctions(u); !slices.Equal(got, append(slices.Clone(without), name)) {
			t.Errorf("%s: functions %v", kind, got)
		}
		u.loadEthernetConfig()
		attrs := u.configMap["ethernet_"+kind].attrs
		if attrs["host_addr"] != testHostAddress || attrs["dev_addr"] != testDeviceAddress {
			t.Errorf("%s: attributes %v", kind, attrs)
		}
		if got := u.configMap["base"].attrs["bcdDevice"]; (got == rndisDeviceRevision) != (kind == EthernetRNDIS) {
			t.Errorf("%s: bcdDevice %s", kind, got)
		}
	}
	if len(ethernetECMConfig.attrs)+len(ethernetRNDISConfig.attrs) != 0 || defaultGadgetConfig["base"].attrs["bDeviceClass"] != "" {
		t.Error("the shared default configuration changed")
	}
}

// The transmit FIFOs of the RV1106 behind IN endpoints 7 to 9 are too small for
// bulk data. The first IN endpoint of a network adapter is the bulk one.
func TestEthernetBulkEndpointHasFIFO(t *testing.T) {
	u := ethernetTestGadget(defaultUsbGadgetDevices, EthernetECM)
	if got := u.inEndpointsBefore(ethernetOrder) + 1; got > 6 {
		t.Errorf("bulk IN endpoint %d", got)
	}
}
