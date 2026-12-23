package main

import (
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// AccessPoint is one radio (BSSID) that broadcasts a network.
type AccessPoint struct {
	BSSID       string
	Signal      int
	Radio       string
	Band        string
	Channel     int
	Stations    int
	HasStations bool
}

// Network is one Wi-Fi name (SSID) and all access points that broadcast it.
type Network struct {
	SSID       string
	Security   string
	Encryption string
	APs        []AccessPoint
	Connected  bool
}

// BestAP returns the access point with the strongest signal.
func (n Network) BestAP() AccessPoint {
	var best AccessPoint
	for i, ap := range n.APs {
		if i == 0 || ap.Signal > best.Signal {
			best = ap
		}
	}
	return best
}

// InterfaceInfo is the state of the active Wi-Fi adapter.
type InterfaceInfo struct {
	Name        string
	Description string
	State       string
	Connected   bool
	SSID        string
	BSSID       string
	Band        string
	Channel     int
	Security    string
	Radio       string
	Signal      int
	Rssi        int
}

// ScanWiFi reads the Wi-Fi adapter state and the visible networks from netsh.
func ScanWiFi() ([]Network, InterfaceInfo, error) {
	var iface InterfaceInfo
	if out, err := runNetsh("wlan", "show", "interfaces"); err == nil {
		iface = parseInterfaces(out)
	}

	// Ask Windows to scan now, then wait a moment so "show networks" returns
	// fresh results instead of only the cached ones from its last scan.
	TriggerWLANScan(3 * time.Second)

	out, err := runNetsh("wlan", "show", "networks", "mode=bssid")
	if err != nil {
		return nil, iface, err
	}

	networks := parseNetworks(out)
	for i := range networks {
		if iface.Connected && strings.EqualFold(networks[i].SSID, iface.SSID) {
			networks[i].Connected = true
		}
		for j := range networks[i].APs {
			ap := &networks[i].APs[j]
			if ap.Band == "" {
				ap.Band = bandFromChannel(ap.Channel)
			}
		}
	}

	// Connected network first, then strongest signal, then name.
	sort.SliceStable(networks, func(i, j int) bool {
		if networks[i].Connected != networks[j].Connected {
			return networks[i].Connected
		}
		si, sj := networks[i].BestAP().Signal, networks[j].BestAP().Signal
		if si != sj {
			return si > sj
		}
		return strings.ToLower(networks[i].SSID) < strings.ToLower(networks[j].SSID)
	})

	return networks, iface, nil
}

func runNetsh(args ...string) (string, error) {
	cmd := exec.Command("netsh", args...)
	out, err := cmd.Output()
	if err != nil {
		text := strings.TrimSpace(string(out))
		if text == "" {
			if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
				text = strings.TrimSpace(string(ee.Stderr))
			}
		}
		if text != "" {
			return "", &netshError{msg: text}
		}
		return "", err
	}
	return string(out), nil
}

type netshError struct{ msg string }

func (e *netshError) Error() string { return e.msg }

// parseNetworks parses "netsh wlan show networks mode=bssid" output.
func parseNetworks(out string) []Network {
	var nets []Network
	cur, ap := -1, -1

	for _, raw := range strings.Split(out, "\n") {
		trim := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if trim == "" {
			continue
		}

		// Start of a new SSID block: "SSID 1 : Name".
		if fields := strings.Fields(trim); len(fields) >= 2 && fields[0] == "SSID" {
			if _, err := strconv.Atoi(fields[1]); err == nil {
				if idx := strings.Index(trim, ":"); idx >= 0 {
					nets = append(nets, Network{SSID: strings.TrimSpace(trim[idx+1:])})
					cur = len(nets) - 1
					ap = -1
					continue
				}
			}
		}
		if cur < 0 {
			continue
		}

		idx := strings.Index(trim, ":")
		if idx < 0 {
			continue
		}
		key := strings.TrimSpace(trim[:idx])
		val := strings.TrimSpace(trim[idx+1:])

		// Start of a new access point: "BSSID 1 : aa:bb:cc:dd:ee:ff".
		if kf := strings.Fields(key); len(kf) == 2 && kf[0] == "BSSID" {
			if _, err := strconv.Atoi(kf[1]); err == nil {
				nets[cur].APs = append(nets[cur].APs, AccessPoint{BSSID: strings.ToLower(val)})
				ap = len(nets[cur].APs) - 1
				continue
			}
		}

		switch key {
		case "Authentication":
			if ap < 0 {
				nets[cur].Security = val
			}
		case "Encryption":
			if ap < 0 {
				nets[cur].Encryption = val
			}
		case "Signal":
			if ap >= 0 {
				nets[cur].APs[ap].Signal = parsePercent(val)
			}
		case "Radio type":
			if ap >= 0 {
				nets[cur].APs[ap].Radio = val
			}
		case "Band":
			if ap >= 0 {
				nets[cur].APs[ap].Band = val
			}
		case "Channel":
			if ap >= 0 {
				nets[cur].APs[ap].Channel = atoiSafe(val)
			}
		case "Connected Stations":
			if ap >= 0 {
				nets[cur].APs[ap].Stations = atoiSafe(val)
				nets[cur].APs[ap].HasStations = true
			}
		}
	}
	return nets
}

// parseInterfaces parses "netsh wlan show interfaces" output and returns the
// connected adapter, or the first adapter if none is connected.
func parseInterfaces(out string) InterfaceInfo {
	var list []InterfaceInfo
	cur := -1

	for _, raw := range strings.Split(out, "\n") {
		trim := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if trim == "" {
			continue
		}
		idx := strings.Index(trim, ":")
		if idx < 0 {
			continue
		}
		key := strings.TrimSpace(trim[:idx])
		val := strings.TrimSpace(trim[idx+1:])

		if key == "Name" {
			list = append(list, InterfaceInfo{Name: val})
			cur = len(list) - 1
			continue
		}
		if cur < 0 {
			continue
		}

		p := &list[cur]
		switch key {
		case "Description":
			p.Description = val
		case "State":
			p.State = val
			p.Connected = strings.EqualFold(val, "connected")
		case "SSID":
			p.SSID = val
		case "AP BSSID":
			p.BSSID = val
		case "Band":
			p.Band = val
		case "Channel":
			p.Channel = atoiSafe(val)
		case "Authentication":
			p.Security = val
		case "Radio type":
			p.Radio = val
		case "Signal":
			p.Signal = parsePercent(val)
		case "Rssi":
			p.Rssi = atoiSafe(val)
		}
	}

	for _, it := range list {
		if it.Connected {
			return it
		}
	}
	if len(list) > 0 {
		return list[0]
	}
	return InterfaceInfo{}
}

func parsePercent(s string) int {
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "%"))
	n, _ := strconv.Atoi(s)
	return n
}

func atoiSafe(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

func bandFromChannel(ch int) string {
	switch {
	case ch >= 1 && ch <= 14:
		return "2.4 GHz"
	case ch > 14:
		return "5 GHz"
	default:
		return ""
	}
}
