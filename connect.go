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
	profileXML := buildProfileXML(ssid, password, security)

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
func buildProfileXML(ssid, password, security string) string {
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

	return `<?xml version="1.0" encoding="UTF-8"?>
<WLANProfile xmlns="http://www.microsoft.com/networking/WLAN/profile/v1">
  <name>` + name + `</name>
  <SSIDConfig>
    <SSID>
      <name>` + name + `</name>
    </SSID>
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
