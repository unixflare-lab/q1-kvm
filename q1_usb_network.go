package kvm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/jetkvm/kvm/internal/q1usbnet"
	"github.com/jetkvm/kvm/internal/usbgadget"
)

// Q1UsbNetworkConfig passes the Ethernet network on to the computer on the USB
// port.
type Q1UsbNetworkConfig struct {
	Enabled bool `json:"enabled,omitempty"`
	// Adapter is a kind of usbgadget.EthernetDevice, empty means RNDIS.
	Adapter string `json:"adapter,omitempty"`
}

type Q1UsbNetworkStatus struct {
	Enabled bool   `json:"enabled"`
	Adapter string `json:"adapter"`
	// Active is false while the setting could not take effect.
	Active    bool `json:"active"`
	Connected bool `json:"connected"`
	Ethernet  bool `json:"ethernet"`
	// SerialConsole blocks the setting, see ErrEthernetWithSerialConsole.
	SerialConsole bool `json:"serialConsole"`
}

// q1UsbNetwork is the adapter the gadget has since the start. The setting takes
// effect with a restart: it changes the interface that carries the user's own
// connection and the functions of the USB gadget.
var q1UsbNetwork usbgadget.EthernetDevice

func (c Q1UsbNetworkConfig) adapter() string {
	if c.Adapter == usbgadget.EthernetECM {
		return usbgadget.EthernetECM
	}
	return usbgadget.EthernetRNDIS
}

// startQ1UsbNetwork runs before the USB gadget and the network start. Without
// the bridge the gadget gets no adapter, so the device stays reachable.
func startQ1UsbNetwork(ctx context.Context) error {
	setting := config.Q1UsbNetwork
	if !setting.Enabled {
		return nil
	}
	if serialConsoleEnabled() {
		return usbgadget.ErrEthernetWithSerialConsole
	}
	// One missing function would keep the whole gadget from starting.
	if _, err := os.Stat("/sys/module/usb_f_" + setting.adapter()); err != nil {
		return fmt.Errorf("the kernel module of the USB adapter is not loaded: %w", err)
	}
	port, err := q1usbnet.PortAddress()
	if err != nil {
		return err
	}
	host, device := q1usbnet.Addresses(port)
	network, err := q1usbnet.Start(host)
	if err != nil {
		return err
	}
	q1UsbNetwork = usbgadget.EthernetDevice{
		Kind: setting.adapter(), HostAddress: host.String(), DeviceAddress: device.String(),
	}
	go network.Run(ctx, networkLogger)
	return nil
}

func rpcGetQ1UsbNetwork() (Q1UsbNetworkStatus, error) {
	setting := config.Q1UsbNetwork
	status := Q1UsbNetworkStatus{Enabled: setting.Enabled, Adapter: setting.adapter(), Active: q1UsbNetwork.Kind != "", SerialConsole: serialConsoleEnabled()}
	if status.Active {
		status.Connected = q1usbnet.Connected()
	}
	if networkManager != nil {
		if state, err := networkManager.GetInterfaceState(NetIfName); err == nil {
			status.Ethernet = state.Up
		}
	}
	return status, nil
}

// rpcSetQ1UsbNetwork saves the setting and restarts the device to apply it.
func rpcSetQ1UsbNetwork(enabled bool, adapter string) error {
	if !isQ1() {
		return errors.New("only the Q1 has a USB network")
	}
	if adapter != usbgadget.EthernetRNDIS && adapter != usbgadget.EthernetECM {
		return fmt.Errorf("invalid USB network adapter: %q", adapter)
	}
	if enabled && serialConsoleEnabled() {
		return usbgadget.ErrEthernetWithSerialConsole
	}
	previous := config.Q1UsbNetwork
	config.Q1UsbNetwork = Q1UsbNetworkConfig{Enabled: enabled, Adapter: adapter}
	if err := SaveConfig(); err != nil {
		config.Q1UsbNetwork = previous
		return err
	}
	wanted := ""
	if enabled {
		wanted = adapter
	}
	if wanted == q1UsbNetwork.Kind {
		return nil
	}
	// Answer first: the browser learns about the restart from an event.
	go func() {
		time.Sleep(200 * time.Millisecond)
		if err := hwReboot(true, nil, 0); err != nil {
			networkLogger.Error().Err(err).Msg("cannot restart to apply the USB network setting")
		}
	}()
	return nil
}

// checkQ1SerialConsole rejects USB settings that do not fit beside the USB
// network adapter, active now or after the next start.
func checkQ1SerialConsole(serialConsole bool) error {
	if serialConsole && (config.Q1UsbNetwork.Enabled || q1UsbNetwork.Kind != "") {
		return usbgadget.ErrEthernetWithSerialConsole
	}
	return nil
}
