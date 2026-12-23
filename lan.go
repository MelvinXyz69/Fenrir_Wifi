package main

import (
	"encoding/binary"
	"net"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

// LANDevice is one device seen in this PC's ARP table.
type LANDevice struct {
	IP   string
	MAC  string
	Kind string // "router", "this PC", or "device"
}

// LANInfo describes this PC's local network segment and the devices on it.
type LANInfo struct {
	Interface string
	LocalIP   string
	LocalMAC  string
	Mask      string
	Gateway   string
	Devices   []LANDevice
}

// ScanLAN reads this PC's IP, mask, gateway, and the ARP table for the
// Wi-Fi adapter. It sends no probe packets.
func ScanLAN(ifName string) LANInfo {
	info := LANInfo{Interface: ifName}

	if ifi, err := net.InterfaceByName(ifName); err == nil {
		if len(ifi.HardwareAddr) > 0 {
			info.LocalMAC = strings.ReplaceAll(strings.ToLower(ifi.HardwareAddr.String()), ":", "-")
		}
		if addrs, err := ifi.Addrs(); err == nil {
			for _, a := range addrs {
				ipn, ok := a.(*net.IPNet)
				if !ok {
					continue
				}
				v4 := ipn.IP.To4()
				if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() {
					continue
				}
				info.LocalIP = v4.String()
				info.Mask = net.IP(ipn.Mask).String()
				break
			}
		}
	}
	if info.LocalIP == "" {
		// No adapter name match: use the outbound address and a /24 mask.
		if ip := outboundIP(); ip != "" {
			info.LocalIP = ip
			info.Mask = "255.255.255.0"
		}
	}
	if info.LocalIP == "" {
		return info
	}

	info.Gateway = gatewayFromIPConfig(ifName)
	if info.Gateway == "" {
		info.Gateway = gatewayFromARP(info.LocalIP)
	}
	info.Devices = withLocalDevice(arpDevices(info.LocalIP, info.Gateway), info.LocalIP, info.LocalMAC)
	return info
}

// SweepLAN tries common TCP ports on each host in this PC's local subnet to
// fill the ARP table, then lists the devices it sees. Use it only on your own
// network.
func SweepLAN(ifName string) LANInfo {
	info := ScanLAN(ifName)
	if info.LocalIP == "" {
		return info
	}
	hosts := subnetHosts(info.LocalIP, info.Mask)
	if len(hosts) == 0 {
		return info
	}

	ports := []string{"80", "443", "445", "139", "22", "53", "8080"}
	sem := make(chan struct{}, 64)
	var wg sync.WaitGroup
	for _, ip := range hosts {
		wg.Add(1)
		go func(ip string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			for _, p := range ports {
				c, err := net.DialTimeout("tcp4", net.JoinHostPort(ip, p), 130*time.Millisecond)
				if err == nil {
					c.Close()
					return
				}
			}
		}(ip)
	}
	wg.Wait()
	info.Devices = withLocalDevice(arpDevices(info.LocalIP, info.Gateway), info.LocalIP, info.LocalMAC)
	return info
}

// withLocalDevice adds this PC to the list when the ARP table does not list
// its own address, and sorts the list by IP address.
func withLocalDevice(devs []LANDevice, localIP, localMAC string) []LANDevice {
	for i := range devs {
		if devs[i].IP == localIP {
			devs[i].Kind = "this PC"
			if localMAC != "" {
				devs[i].MAC = localMAC
			}
			sortDevices(devs)
			return devs
		}
	}
	if localIP == "" {
		return devs
	}
	devs = append(devs, LANDevice{IP: localIP, MAC: localMAC, Kind: "this PC"})
	sortDevices(devs)
	return devs
}

func sortDevices(devs []LANDevice) {
	sort.Slice(devs, func(i, j int) bool {
		a, b := net.ParseIP(devs[i].IP).To4(), net.ParseIP(devs[j].IP).To4()
		return binary.BigEndian.Uint32(a) < binary.BigEndian.Uint32(b)
	})
}

func outboundIP() string {
	conn, err := net.Dial("udp4", "8.8.8.8:80")
	if err != nil {
		return ""
	}
	defer conn.Close()
	if la, ok := conn.LocalAddr().(*net.UDPAddr); ok {
		return la.IP.String()
	}
	return ""
}

// subnetHosts lists every usable host address in the subnet, capped at 1022.
func subnetHosts(localIP, maskStr string) []string {
	ip := net.ParseIP(localIP).To4()
	if ip == nil {
		return nil
	}
	mask := net.ParseIP(maskStr).To4()
	if mask == nil {
		mask = net.IPv4(255, 255, 255, 0).To4()
	}
	addr := binary.BigEndian.Uint32(ip)
	m := binary.BigEndian.Uint32(mask)
	network := addr & m
	broadcast := network | ^m
	var hosts []string
	for x := network + 1; x < broadcast && len(hosts) < 1022; x++ {
		b := make(net.IP, 4)
		binary.BigEndian.PutUint32(b, x)
		hosts = append(hosts, b.String())
	}
	return hosts
}

func maskPrefix(maskStr string) int {
	m := net.ParseIP(maskStr).To4()
	if m == nil {
		return 0
	}
	ones, _ := net.IPv4Mask(m[0], m[1], m[2], m[3]).Size()
	return ones
}

// gatewayFromIPConfig reads the IPv4 default gateway for the adapter from
// "ipconfig" output (English Windows labels).
func gatewayFromIPConfig(ifName string) string {
	out, err := exec.Command("ipconfig").Output()
	if err != nil {
		return ""
	}
	inSection := false
	collecting := false
	for _, raw := range strings.Split(string(out), "\n") {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			collecting = false
			continue
		}
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") && strings.HasSuffix(trimmed, ":") {
			inSection = ifName != "" && strings.Contains(trimmed, ifName)
			collecting = false
			continue
		}
		if !inSection {
			continue
		}
		if idx := strings.Index(trimmed, " : "); idx >= 0 {
			key := strings.TrimSpace(trimmed[:idx])
			val := strings.TrimSpace(trimmed[idx+3:])
			collecting = key == "Default Gateway"
			if collecting {
				if ip := net.ParseIP(val); ip != nil && ip.To4() != nil {
					return ip.String()
				}
			}
			continue
		}
		if collecting {
			if ip := net.ParseIP(trimmed); ip != nil && ip.To4() != nil {
				return ip.String()
			}
		}
	}
	return ""
}

func gatewayFromARP(localIP string) string {
	for _, d := range arpDevices(localIP, "") {
		if d.IP != localIP && strings.HasSuffix(d.IP, ".1") {
			return d.IP
		}
	}
	return ""
}

func arpDevices(localIP, gateway string) []LANDevice {
	out, err := exec.Command("arp", "-a").Output()
	if err != nil {
		return nil
	}
	return parseARP(string(out), localIP, gateway)
}

// parseARP reads the dynamic neighbors of the interface that owns localIP.
func parseARP(out, localIP, gateway string) []LANDevice {
	var devs []LANDevice
	seen := map[string]bool{}
	current := ""
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if strings.HasPrefix(line, "Interface:") {
			fields := strings.Fields(strings.TrimPrefix(line, "Interface:"))
			if len(fields) > 0 {
				current = fields[0]
			}
			continue
		}
		if current == "" || !strings.EqualFold(current, localIP) {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		ip, mac, typ := fields[0], strings.ToLower(fields[1]), strings.ToLower(fields[2])
		if typ != "dynamic" || seen[ip] {
			continue
		}
		v4 := net.ParseIP(ip)
		if v4 == nil || v4.To4() == nil || v4.IsMulticast() || v4.IsUnspecified() {
			continue
		}
		if mac == "ff-ff-ff-ff-ff-ff" || strings.HasPrefix(mac, "01-00-5e-") {
			continue
		}
		kind := "device"
		switch {
		case ip == localIP:
			kind = "this PC"
		case gateway != "" && ip == gateway:
			kind = "router"
		}
		seen[ip] = true
		devs = append(devs, LANDevice{IP: ip, MAC: mac, Kind: kind})
	}
	sortDevices(devs)
	return devs
}

// OpenBrowser opens rawURL in this PC's default web browser.
func OpenBrowser(rawURL string) error {
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", rawURL).Start()
}
