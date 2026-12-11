//go:build linux && !android

// Reads the default network from NetworkManager over D-Bus: its metered flag and, for Wi-Fi, the network's name.
package toolupdate

import (
	"github.com/godbus/dbus/v5"
)

const nm = "org.freedesktop.NetworkManager"

func currentNetwork() Network {
	n := Network{Source: "networkmanager", Metered: true}
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		n.Source = "unknown"
		return n
	}
	defer conn.Close()
	root := conn.Object(nm, "/org/freedesktop/NetworkManager")
	var metered uint32
	if v, err := root.GetProperty(nm + ".Metered"); err == nil {
		metered, _ = v.Value().(uint32)
	}
	// NMMetered: 1 yes, 2 no, 3 guess-yes, 4 guess-no.
	n.Metered = metered != 2 && metered != 4
	pv, err := root.GetProperty(nm + ".PrimaryConnection")
	if err != nil {
		return n
	}
	primary, _ := pv.Value().(dbus.ObjectPath)
	if primary == "" || primary == "/" {
		return n
	}
	n.Online = true
	ac := conn.Object(nm, primary)
	if v, err := ac.GetProperty(nm + ".Connection.Active.Type"); err == nil {
		n.WiFi = v.Value() == "802-11-wireless"
	}
	if v, err := ac.GetProperty(nm + ".Connection.Active.Devices"); err == nil {
		if devs, _ := v.Value().([]dbus.ObjectPath); len(devs) > 0 {
			if iv, err := conn.Object(nm, devs[0]).GetProperty(nm + ".Device.Interface"); err == nil {
				n.Device, _ = iv.Value().(string)
			}
		}
	}
	if n.WiFi {
		if v, err := ac.GetProperty(nm + ".Connection.Active.SpecificObject"); err == nil {
			if ap, _ := v.Value().(dbus.ObjectPath); ap != "" && ap != "/" {
				if sv, err := conn.Object(nm, ap).GetProperty(nm + ".AccessPoint.Ssid"); err == nil {
					if b, ok := sv.Value().([]byte); ok {
						n.SSID = string(b)
					}
				}
			}
		}
	}
	return n
}

func networkFromState(string) Network { return currentNetwork() }
