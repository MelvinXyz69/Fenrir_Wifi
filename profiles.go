package main

import (
	"sort"
	"strings"
)

// WiFiProfile is a Wi-Fi profile saved on this Windows PC.
type WiFiProfile struct {
	Name        string
	Security    string
	Cipher      string
	Password    string
	HasPassword bool
}

// ScanProfiles lists the Wi-Fi profiles saved on this PC and reads their
// stored keys with netsh ("key=clear"). This only reads profiles that are
// already saved on this computer.
func ScanProfiles() ([]WiFiProfile, error) {
	out, err := runNetsh("wlan", "show", "profiles")
	if err != nil {
		return nil, err
	}

	names := parseProfileNames(out)
	profiles := make([]WiFiProfile, 0, len(names))
	for _, name := range names {
		p := WiFiProfile{Name: name}
		p.Security, p.Cipher, p.Password, p.HasPassword = profileDetail(name, false)
		// Some profile names (for example names that start with '#') are not
		// found without quotes. Retry with the documented quoted form.
		if p.Security == "" {
			p.Security, p.Cipher, p.Password, p.HasPassword = profileDetail(name, true)
		}
		profiles = append(profiles, p)
	}

	sort.SliceStable(profiles, func(i, j int) bool {
		return strings.ToLower(profiles[i].Name) < strings.ToLower(profiles[j].Name)
	})
	return profiles, nil
}

// profileDetail reads one profile. When quoted is true, the profile name is
// passed in the documented name="Profile" form.
func profileDetail(name string, quoted bool) (security, cipher, password string, hasPassword bool) {
	arg := "name=" + name
	if quoted {
		arg = `name="` + name + `"`
	}
	detail, err := runNetsh("wlan", "show", "profile", arg, "key=clear")
	if err != nil {
		return "", "", "", false
	}
	return parseProfileDetail(detail)
}

// parseProfileNames reads profile names from "netsh wlan show profiles".
func parseProfileNames(out string) []string {
	var names []string
	seen := map[string]bool{}
	for _, raw := range strings.Split(out, "\n") {
		trim := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		idx := strings.Index(trim, ":")
		if idx < 0 {
			continue
		}
		key := strings.TrimSpace(trim[:idx])
		val := strings.TrimSpace(trim[idx+1:])
		low := strings.ToLower(key)
		if !strings.Contains(low, "profile") || strings.Contains(low, "interface") {
			continue
		}
		if val == "" || strings.EqualFold(val, "<none>") {
			continue
		}
		if !seen[val] {
			seen[val] = true
			names = append(names, val)
		}
	}
	return names
}

// parseProfileDetail reads security and the stored key from
// "netsh wlan show profile name=<name> key=clear".
func parseProfileDetail(out string) (security, cipher, password string, hasPassword bool) {
	for _, raw := range strings.Split(out, "\n") {
		trim := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		idx := strings.Index(trim, ":")
		if idx < 0 {
			continue
		}
		key := strings.TrimSpace(trim[:idx])
		val := strings.TrimSpace(trim[idx+1:])
		switch key {
		case "Authentication":
			if security == "" {
				security = val
			}
		case "Cipher":
			if cipher == "" {
				cipher = val
			}
		case "Key Content":
			if val != "" {
				password = val
				hasPassword = true
			}
		}
	}
	return security, cipher, password, hasPassword
}
