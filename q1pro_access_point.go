package kvm

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync/atomic"

	"github.com/jetkvm/kvm/internal/q1ap"
	"github.com/jetkvm/kvm/internal/q1wifi"
)

// Q1AccessPointConfig stores the key instead of the password. The key belongs
// to one network name, so a configuration from another Q1 needs a new password.
type Q1AccessPointConfig struct {
	Disabled bool   `json:"disabled,omitempty"`
	SSID     string `json:"ssid,omitempty"`
	PSK      string `json:"psk,omitempty"`
}

type Q1AccessPointStatus struct {
	Enabled     bool   `json:"enabled"`
	SSID        string `json:"ssid"`
	PasswordSet bool   `json:"passwordSet"`
	Active      bool   `json:"active"`
	Open        bool   `json:"open"`
	Address     string `json:"address"`
}

var q1AccessPoint atomic.Pointer[q1ap.Manager]

// q1AccessPointSSID ends with the radio address, which tells several Q1 apart.
func q1AccessPointSSID() string {
	name := "JetKVM-Q1"
	if iface, err := net.InterfaceByName("wlan0"); err == nil && len(iface.HardwareAddr) == 6 {
		name += "-" + strings.ToUpper(strings.ReplaceAll(iface.HardwareAddr[4:].String(), ":", ""))
	}
	return name
}

func q1AccessPointKey(c Q1AccessPointConfig, ssid string) string {
	if c.SSID != ssid {
		return ""
	}
	return c.PSK
}

// q1PortalWifi lets the sign-in page of the access point set up Wi-Fi.
type q1PortalWifi struct{}

func (q1PortalWifi) Scan() ([]q1ap.Network, bool, error) {
	station := q1WifiStation.Load()
	if station == nil {
		return nil, true, nil
	}
	found, err := station.Scan(true)
	networks := make([]q1ap.Network, 0, len(found.Networks))
	for _, n := range found.Networks {
		networks = append(networks, q1ap.Network{SSID: n.SSID, Secure: n.Secure, Saved: n.Saved})
	}
	return networks, found.Scanning, err
}

func (w q1PortalWifi) Provision(ssid, password string) (string, error) {
	station := q1WifiStation.Load()
	if station == nil {
		return "", errors.New("the Wi-Fi radio is not ready")
	}
	if password != "" {
		if _, err := q1wifi.Key(ssid, password); err != nil {
			return "", q1ap.ErrInput
		}
	} else if found, err := station.Scan(false); err == nil {
		// Without this, a forgotten password would look for an open network.
		for _, n := range found.Networks {
			if n.SSID == ssid && n.Secure {
				return "", q1ap.ErrInput
			}
		}
	}
	return provisionQ1Wifi(context.Background(), station, ssid, password)
}

func registerQ1AccessPoint() *q1ap.Manager {
	manager := q1ap.New(q1AccessPointSSID, func() q1ap.Config {
		ssid := q1AccessPointSSID()
		configLock.Lock()
		defer configLock.Unlock()
		return q1ap.Config{
			Enabled: !config.Q1AccessPoint.Disabled && !config.LocalLoopbackOnly,
			PSK:     q1AccessPointKey(config.Q1AccessPoint, ssid),
			Claimed: config.LocalAuthMode != "",
		}
	}, q1PortalWifi{}, restartMdns)
	q1AccessPoint.Store(manager)

	status := func() Q1AccessPointStatus {
		ssid := q1AccessPointSSID()
		active, open := manager.Active()
		configLock.Lock()
		defer configLock.Unlock()
		return Q1AccessPointStatus{
			Enabled: !config.Q1AccessPoint.Disabled, SSID: ssid, PasswordSet: q1AccessPointKey(config.Q1AccessPoint, ssid) != "",
			Active: active, Open: open, Address: "http://" + q1ap.Address.String() + "/",
		}
	}
	rpcHandlers["getQ1AccessPoint"] = RPCHandler{Func: func() (Q1AccessPointStatus, error) { return status(), nil }}
	// An empty password keeps the saved one.
	rpcHandlers["setQ1AccessPoint"] = RPCHandler{Func: func(enabled bool, password string) (Q1AccessPointStatus, error) {
		ssid := q1AccessPointSSID()
		if password != "" {
			key, err := q1wifi.Key(ssid, password)
			if err != nil {
				return status(), err
			}
			if len(password) > 63 {
				return status(), errors.New("use at most 63 characters")
			}
			configLock.Lock()
			config.Q1AccessPoint.SSID, config.Q1AccessPoint.PSK = ssid, key
			configLock.Unlock()
		}
		configLock.Lock()
		config.Q1AccessPoint.Disabled = !enabled
		configLock.Unlock()
		if err := SaveConfig(); err != nil {
			return status(), err
		}
		manager.Refresh()
		return status(), nil
	}, Params: []string{"enabled", "password"}}
	return manager
}
