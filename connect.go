package main

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
)

// ConnectNewNetwork creates a temporary WLAN profile for the network (in the
// current user's temp folder), adds it with netsh, then asks Windows to
// connect. The temporary XML file is removed when the call ends.
//
// Supported: Open and WPA/WPA2/WPA3-Personal networks. A saved profile is
// reused by the caller, so this is only for networks not saved yet.
func ConnectNewNetwork(ssid, password, security, ifName string) error {
	return addAndConnect(buildProfileXML(ssid, password, security, false), ssid, ifName)
}

// ConnectHiddenNetwork connects to a hidden network by name. An empty
// password builds an open profile; any other password builds a
// WPA2-Personal profile. The profile is marked as non-broadcast.
func ConnectHiddenNetwork(ssid, password, ifName string) error {
	security := "WPA2-Personal"
	if password == "" {
		security = "Open"
	}
	return addAndConnect(buildProfileXML(ssid, password, security, true), ssid, ifName)
}

// addAndConnect writes the profile XML to a temp file, adds it with netsh,
// asks Windows to connect, and removes the temp file.
func addAndConnect(profileXML, ssid, ifName string) error {
	dir, err := os.MkdirTemp("", "freewifi-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	path := filepath.Join(dir, "profile.xml")
	if err := os.WriteFile(path, []byte(profileXML), 0o600); err != nil {
		return err
	}

	if _, err := runNetsh("wlan", "add", "profile", "filename="+path, "user=current"); err != nil {
		return err
	}

	args := []string{"wlan", "connect", "name=" + ssid, "ssid=" + ssid}
	if ifName != "" {
		args = append(args, "interface="+ifName)
	}
	_, err = runNetsh(args...)
	return err
}

// buildProfileXML creates the Windows WLAN profile XML for one network.
// When hidden is true, the profile gets the nonBroadcast flag so Windows
// also connects when the network does not broadcast its name.
func buildProfileXML(ssid, password, security string, hidden bool) string {
	sec := strings.ToLower(security)
	auth, enc := "WPA2PSK", "AES"
	switch {
	case sec == "" || strings.Contains(sec, "open"):
		auth, enc = "open", "none"
	case strings.Contains(sec, "wpa3") && !strings.Contains(sec, "wpa2"):
		auth, enc = "WPA3SAE", "AES"
	}

	name := xmlEscape(ssid)
	sharedKey := ""
	if auth != "open" {
		sharedKey = `
      <sharedKey>
        <keyType>passPhrase</keyType>
        <protected>false</protected>
        <keyMaterial>` + xmlEscape(password) + `</keyMaterial>
      </sharedKey>`
	}

	nonBroadcast := ""
	if hidden {
		nonBroadcast = "\n    <nonBroadcast>true</nonBroadcast>"
	}

	return `<?xml version="1.0" encoding="UTF-8"?>
<WLANProfile xmlns="http://www.microsoft.com/networking/WLAN/profile/v1">
  <name>` + name + `</name>
  <SSIDConfig>
    <SSID>
      <name>` + name + `</name>
    </SSID>` + nonBroadcast + `
  </SSIDConfig>
  <connectionType>ESS</connectionType>
  <connectionMode>manual</connectionMode>
  <MSM>
    <security>
      <authEncryption>
        <authentication>` + auth + `</authentication>
        <encryption>` + enc + `</encryption>
        <useOneX>false</useOneX>
      </authEncryption>` + sharedKey + `
    </security>
  </MSM>
</WLANProfile>
`
}

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
