package main

import (
	"fmt"
	"math"
	"strings"
)

// NearbyStats counts the visible networks by security type.
type NearbyStats struct {
	Total int
	Open  int
	WEP   int
	WPA   int
	WPA2  int
	WPA3  int
	Risky []string
}

// Finding is one result line in the audit.
type Finding struct {
	Level string // "OK", "INFO", or "WARN"
	Text  string
}

// PasswordAudit is a strength estimate for a saved password. The password
// itself is never stored in this struct.
type PasswordAudit struct {
	Rating string // Weak, Fair, Good, Strong
	Score  int    // 0-100
	Bits   float64
	Length int
	Notes  []string
}

// AuditInfo is the result of checking this PC's own Wi-Fi setup.
type AuditInfo struct {
	Iface       InterfaceInfo
	Security    string
	Cipher      string
	PW          *PasswordAudit
	ProfileOK   bool
	HasPassword bool
	Nearby      NearbyStats
	Channels    []ChannelAdvice
	APClients   int
	APClientsOK bool
	LAN         LANInfo
	Rating      string
	Findings    []Finding
}

// buildAudit combines the current connection, the saved profile for it, the
// nearby-network scan, and the local network table into one audit.
func buildAudit(nets []Network, iface InterfaceInfo, profiles []WiFiProfile) *AuditInfo {
	a := &AuditInfo{Iface: iface}
	a.Nearby = nearbyStats(nets)
	a.Channels = channelAdvice(nets, iface)
	if !iface.Connected {
		a.LAN = ScanLAN(iface.Name)
		return a
	}

	var conn *Network
	for i := range nets {
		if nets[i].Connected {
			conn = &nets[i]
			break
		}
	}

	a.Security = iface.Security
	if conn != nil {
		if conn.Security != "" {
			a.Security = conn.Security
		}
		a.Cipher = conn.Encryption
		ap := conn.BestAP()
		a.APClients, a.APClientsOK = ap.Stations, ap.HasStations
	}

	// Find the saved profile for the connected network.
	var prof *WiFiProfile
	for i := range profiles {
		if strings.EqualFold(profiles[i].Name, iface.SSID) {
			prof = &profiles[i]
			break
		}
	}
	if prof != nil {
		a.ProfileOK = true
		a.HasPassword = prof.HasPassword
		if prof.HasPassword {
			pw := AuditPassword(prof.Password)
			a.PW = &pw
		}
		if a.Cipher == "" {
			a.Cipher = prof.Cipher
		}
		if a.Security == "" {
			a.Security = prof.Security
		}
	}

	a.LAN = ScanLAN(iface.Name)
	a.buildFindings()
	return a
}

func (a *AuditInfo) buildFindings() {
	sec := strings.ToLower(a.Security)
	cipher := strings.ToLower(a.Cipher)

	weakEnc := sec == "" || strings.Contains(sec, "open") || strings.Contains(sec, "wep") ||
		(strings.Contains(sec, "wpa") && !strings.Contains(sec, "wpa2") && !strings.Contains(sec, "wpa3"))

	secLabel := a.Security
	if secLabel == "" {
		secLabel = "Unknown"
	}
	switch {
	case strings.Contains(sec, "wpa3"):
		a.Findings = append(a.Findings, Finding{"OK", "Encryption is " + secLabel + " (strongest Wi-Fi security)."})
	case strings.Contains(sec, "wpa2"):
		a.Findings = append(a.Findings, Finding{"OK", "Encryption is " + secLabel + " (good). WPA3 is newer."})
	case strings.Contains(sec, "wep"):
		a.Findings = append(a.Findings, Finding{"WARN", "WEP is broken. Set the router to WPA2 or WPA3."})
	case strings.Contains(sec, "wpa"):
		a.Findings = append(a.Findings, Finding{"WARN", "WPA (first version) is old. Set the router to WPA2 or WPA3."})
	case strings.Contains(sec, "open") || sec == "":
		a.Findings = append(a.Findings, Finding{"WARN", "This network is open. Traffic is not encrypted."})
	default:
		a.Findings = append(a.Findings, Finding{"INFO", "Security type: " + secLabel + "."})
	}
	if strings.Contains(cipher, "tkip") {
		a.Findings = append(a.Findings, Finding{"WARN", "TKIP cipher is weak. Choose AES/CCMP or GCMP in the router settings."})
	}

	// Password strength finding.
	switch {
	case a.PW != nil:
		lvl := "OK"
		if a.PW.Rating == "Weak" {
			lvl = "WARN"
		} else if a.PW.Rating == "Fair" {
			lvl = "INFO"
		}
		text := fmt.Sprintf("Saved password strength: %s (%d characters, about %.0f bits).", strings.ToUpper(a.PW.Rating), a.PW.Length, a.PW.Bits)
		if len(a.PW.Notes) > 0 {
			text += " " + a.PW.Notes[0]
		}
		a.Findings = append(a.Findings, Finding{lvl, text})
	case a.ProfileOK && !a.HasPassword:
		a.Findings = append(a.Findings, Finding{"INFO", "No password is stored for this profile (open network)."})
	case !a.ProfileOK:
		a.Findings = append(a.Findings, Finding{"INFO", "No saved profile matches this network, so the password was not checked."})
	}

	if a.APClientsOK {
		a.Findings = append(a.Findings, Finding{"INFO", fmt.Sprintf("Your access point reports %d connected client(s).", a.APClients)})
	}
	if a.Nearby.Open > 0 {
		a.Findings = append(a.Findings, Finding{"INFO", fmt.Sprintf("%d open network(s) visible nearby. They are not yours; avoid them for private work.", a.Nearby.Open)})
	}
	if a.LAN.LocalIP != "" {
		a.Findings = append(a.Findings, Finding{"INFO", fmt.Sprintf("%d device(s) seen on your local network so far.", len(a.LAN.Devices))})
	}

	// Overall rating.
	switch {
	case weakEnc:
		a.Rating = "AT RISK"
	case a.PW != nil:
		a.Rating = strings.ToUpper(a.PW.Rating)
	case strings.Contains(cipher, "tkip"):
		a.Rating = "FAIR"
	default:
		a.Rating = "GOOD"
	}
}

func nearbyStats(nets []Network) NearbyStats {
	st := NearbyStats{Total: len(nets)}
	for _, n := range nets {
		s := strings.ToLower(n.Security)
		name := n.SSID
		if name == "" {
			name = "(hidden)"
		}
		switch {
		case s == "" || strings.Contains(s, "open"):
			st.Open++
			if len(st.Risky) < 4 {
				st.Risky = append(st.Risky, fmt.Sprintf("%s (Open, %d%%)", name, n.BestAP().Signal))
			}
		case strings.Contains(s, "wep"):
			st.WEP++
			if len(st.Risky) < 4 {
				st.Risky = append(st.Risky, fmt.Sprintf("%s (WEP, %d%%)", name, n.BestAP().Signal))
			}
		case strings.Contains(s, "wpa3"):
			st.WPA3++
		case strings.Contains(s, "wpa2"):
			st.WPA2++
		case strings.Contains(s, "wpa"):
			st.WPA++
		}
	}
	return st
}

var commonPasswords = []string{
	"password", "123456", "12345678", "123456789", "1234567890", "qwerty",
	"abc123", "111111", "123123", "admin", "letmein", "welcome", "iloveyou",
	"monkey", "dragon", "football", "000000", "654321", "qwerty123", "1q2w3e4r",
	"passw0rd", "p@ssword", "sunshine", "princess", "trustno1", "wifi",
}

// AuditPassword rates the strength of a saved password. It uses length,
// character mix, entropy, and common weak patterns. It does not crack or
// guess passwords.
func AuditPassword(pw string) PasswordAudit {
	runes := []rune(pw)
	a := PasswordAudit{Length: len(runes)}
	if a.Length == 0 {
		a.Rating = "Weak"
		a.Notes = append(a.Notes, "No password is stored for this profile.")
		return a
	}

	var low, up, dig, sym bool
	for _, r := range runes {
		switch {
		case r >= 'a' && r <= 'z':
			low = true
		case r >= 'A' && r <= 'Z':
			up = true
		case r >= '0' && r <= '9':
			dig = true
		default:
			sym = true
		}
	}

	pool, classes := 0, 0
	if low {
		pool += 26
		classes++
	}
	if up {
		pool += 26
		classes++
	}
	if dig {
		pool += 10
		classes++
	}
	if sym {
		pool += 33
		classes++
	}
	if pool == 0 {
		pool = 1
	}
	a.Bits = float64(a.Length) * math.Log2(float64(pool))

	score := 0.0
	switch {
	case a.Bits >= 75:
		score = 100
	case a.Bits >= 60:
		score = 82
	case a.Bits >= 45:
		score = 66
	case a.Bits >= 30:
		score = 45
	default:
		score = math.Min(35, a.Bits+10)
	}

	lower := strings.ToLower(pw)
	hasCommon := false
	for _, c := range commonPasswords {
		if len(c) >= 5 && strings.Contains(lower, c) {
			hasCommon = true
			break
		}
	}
	if hasCommon {
		score = math.Min(score, 20)
		a.Notes = append(a.Notes, "Contains a very common word or number pattern.")
	}
	if dig && !low && !up && !sym {
		score = math.Min(score, 35)
		a.Notes = append(a.Notes, "Numbers only. Mix in letters and symbols.")
	}
	switch {
	case a.Length < 8:
		score = math.Min(score, 20)
		a.Notes = append(a.Notes, "Shorter than 8 characters. Use at least 12.")
	case a.Length < 12:
		score = math.Min(score, 65)
		if !hasCommon {
			a.Notes = append(a.Notes, "Use 12 or more characters for a stronger password.")
		}
	}
	if classes < 3 && a.Length < 16 {
		score = math.Min(score, 60)
		a.Notes = append(a.Notes, "Use three or more kinds of characters: lowercase, uppercase, numbers, symbols.")
	}
	if isRepeated(runes) || hasSequence(lower) {
		score = math.Min(score, 25)
		a.Notes = append(a.Notes, "Avoid repeated or sequential characters like 'aaaa' or '1234'.")
	}
	if a.Length >= 12 && classes >= 3 && !hasCommon && score >= 55 {
		a.Notes = append(a.Notes, "Good length and character mix.")
	}

	a.Score = int(math.Round(score))
	switch {
	case a.Score < 30:
		a.Rating = "Weak"
	case a.Score < 55:
		a.Rating = "Fair"
	case a.Score < 75:
		a.Rating = "Good"
	default:
		a.Rating = "Strong"
	}
	return a
}

func isRepeated(runes []rune) bool {
	if len(runes) < 4 {
		return false
	}
	for _, r := range runes[1:] {
		if r != runes[0] {
			return false
		}
	}
	return true
}

// hasSequence reports four or more consecutive ascending or descending ASCII
// characters, such as "1234" or "abcd".
func hasSequence(lower string) bool {
	for i := 0; i+3 < len(lower); i++ {
		c0, c1, c2, c3 := lower[i], lower[i+1], lower[i+2], lower[i+3]
		if c1 == c0+1 && c2 == c1+1 && c3 == c2+1 {
			return true
		}
		if c1 == c0-1 && c2 == c1-1 && c3 == c2-1 {
			return true
		}
	}
	return false
}
