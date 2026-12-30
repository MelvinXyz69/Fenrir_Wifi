package main

import (
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// RouterDevice is one device in the router admin page's device list.
type RouterDevice struct {
	Name      string
	IP        string
	MAC       string
	Band      string // "2.4 GHz", "5 GHz", "Ethernet", or ""
	Standard  string // "11ac", "11ax", "11bgn", or ""
	Online    bool
	Time      string // connected time, e.g. "11h45m"
	Signal    int    // dBm
	HasSignal bool
	RxRate    int // Mbps
	TxRate    int // Mbps
	HasRates  bool
}

// RouterBand is the router traffic counter for one Wi-Fi radio.
type RouterBand struct {
	Index     int
	Name      string
	SentBytes uint64 // router to devices (download)
	RecvBytes uint64 // devices to router (upload)
	DownMbps  float64
	UpMbps    float64
}

// RouterAccount is one router web admin account (for example "admin").
type RouterAccount struct {
	Name        string
	HasPassFlag bool // the router reported whether the password is still the default
	DefaultPass bool // password has not been changed from the factory value
	SignedIn    bool // the last login log entry for this account is a login
	LastAt      string
	LastIP      string
}

// RouterLogin is one login or logout event from the router user log.
type RouterLogin struct {
	Time     string // "2026-12-30 22:33:33"
	Action   string // "login" or "logout"
	User     string
	Terminal string // "WEB"
	IP       string
}

// RouterData is the result of one router admin session.
type RouterData struct {
	Gateway  string
	Devices  []RouterDevice
	Bands    []RouterBand
	Accounts []RouterAccount
	Logins   []RouterLogin // newest first
	At       time.Time
}

type packetCounter struct {
	sent uint64
	recv uint64
}

// routerClient is a small HTTPS client for the router admin page. It keeps
// cookies for one session.
type routerClient struct {
	base string
	hc   *http.Client
}

func newRouterClient(gateway string) *routerClient {
	jar, _ := cookiejar.New(nil)
	tr := &http.Transport{
		// The router admin page uses a self-signed certificate on the local
		// network, so the certificate cannot be checked against a CA.
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}
	return &routerClient{
		base: "https://" + gateway,
		hc:   &http.Client{Jar: jar, Transport: tr, Timeout: 10 * time.Second},
	}
}

func (c *routerClient) post(path string, form url.Values) (string, error) {
	resp, err := c.hc.PostForm(c.base+path, form)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (c *routerClient) get(path string) (string, error) {
	resp, err := c.hc.Get(c.base + path)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// login opens a router admin session and returns the session token.
func (c *routerClient) login(user, pass string) (string, error) {
	if _, err := c.hc.Get(c.base + "/"); err != nil {
		return "", err
	}
	tokBody, err := c.post("/asp/GetRandCount.asp", url.Values{})
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(strings.TrimPrefix(tokBody, "\ufeff"))
	if token == "" {
		return "", errors.New("the router gave no login token")
	}
	form := url.Values{}
	form.Set("UserName", user)
	form.Set("PassWord", base64.StdEncoding.EncodeToString([]byte(pass)))
	form.Set("Language", "english")
	form.Set("x.X_HW_Token", token)
	if _, err := c.post("/login.cgi", form); err != nil {
		return "", err
	}
	return token, nil
}

// FetchRouter logs in to the router admin page and reads the device list,
// the per-station radio info, and the per-band traffic counters. It reads
// the counters twice, 2 seconds apart, to show the live rate.
func FetchRouter(gateway, user, pass string) (RouterData, error) {
	out := RouterData{Gateway: gateway}
	c := newRouterClient(gateway)
	token, err := c.login(user, pass)
	if err != nil {
		return out, fmt.Errorf("cannot reach the router at %s: %v", gateway, err)
	}
	tokForm := url.Values{"x.X_HW_Token": {token}}

	devBody, err := c.post("/html/bbsp/common/GetLanUserDevInfo.asp", tokForm)
	if err != nil {
		return out, fmt.Errorf("cannot read the router device list: %v", err)
	}
	if !strings.Contains(devBody, "USERDevice(") {
		return out, errors.New("router login failed. Check the username and password")
	}
	devices := parseRouterDevices(devBody)

	if assocBody, err := c.post("/html/amp/wlaninfo/getassociateddeviceinfo.asp", tokForm); err == nil {
		mergeAssociated(devices, parseAssociatedDevices(assocBody))
	}

	firstBody, err := c.post("/html/amp/wlaninfo/wlaninfo.asp", tokForm)
	if err != nil {
		return out, fmt.Errorf("cannot read the router traffic counters: %v", err)
	}
	first := parsePacketInfo(firstBody)
	start := time.Now()
	time.Sleep(2 * time.Second)
	second := first
	if b, err := c.post("/html/amp/wlaninfo/wlaninfo.asp", tokForm); err == nil {
		second = parsePacketInfo(b)
	}
	secs := time.Since(start).Seconds()

	sort.SliceStable(devices, func(i, j int) bool {
		if devices[i].Online != devices[j].Online {
			return devices[i].Online
		}
		return ipv4Less(devices[i].IP, devices[j].IP)
	})

	var idxs []int
	for idx := range first {
		idxs = append(idxs, idx)
	}
	sort.Ints(idxs)
	bands := make([]RouterBand, 0, len(idxs))
	for _, idx := range idxs {
		band := RouterBand{
			Index:     idx,
			Name:      bandFromWLANIndex(idx),
			SentBytes: first[idx].sent,
			RecvBytes: first[idx].recv,
		}
		if next, ok := second[idx]; ok && secs > 0 && next.sent >= first[idx].sent && next.recv >= first[idx].recv {
			band.DownMbps = float64(next.sent-first[idx].sent) * 8 / secs / 1e6
			band.UpMbps = float64(next.recv-first[idx].recv) * 8 / secs / 1e6
		}
		bands = append(bands, band)
	}

	// The router web accounts and the login log are extra: a router with
	// another page layout still shows the devices and the traffic.
	var accounts []RouterAccount
	if body, err := c.get("/html/ssmp/accoutcfg/account.asp"); err == nil {
		accounts = parseRouterAccounts(body)
	}
	if body, err := c.get("/html/ssmp/userlog/normallogview.asp"); err == nil {
		logins := parseLoginLog(body)
		applyAccountLogins(accounts, logins)
		out.Logins = recentLogins(logins, 8)
	}

	out.Devices = devices
	out.Bands = bands
	out.Accounts = accounts
	out.At = time.Now()
	return out, nil
}

// ---------- parsers ----------

// jsCallLists returns the argument lists of every call to name(...) in s.
func jsCallLists(s, name string) [][]string {
	var out [][]string
	needle := name + "("
	pos := 0
	for {
		i := strings.Index(s[pos:], needle)
		if i < 0 {
			break
		}
		i += pos + len(needle)
		args, end, ok := parseCallArgs(s, i)
		if !ok {
			break
		}
		out = append(out, args)
		pos = end + 1
	}
	return out
}

// parseCallArgs reads the arguments of a JavaScript call. start is the index
// just after the opening "(". It decodes the "\xNN" escapes that the router
// pages use for dots, colons and dashes.
func parseCallArgs(s string, start int) ([]string, int, bool) {
	var args []string
	var cur strings.Builder
	has := false
	inStr := false
	depth := 0
	for i := start; i < len(s); i++ {
		ch := s[i]
		if inStr {
			switch {
			case ch == '\\' && i+3 < len(s) && s[i+1] == 'x':
				if v, err := strconv.ParseUint(s[i+2:i+4], 16, 8); err == nil {
					cur.WriteByte(byte(v))
					i += 3
					continue
				}
				cur.WriteByte(ch)
			case ch == '\\' && i+1 < len(s):
				cur.WriteByte(s[i+1])
				i++
			case ch == '"':
				inStr = false
			default:
				cur.WriteByte(ch)
			}
			has = true
			continue
		}
		switch ch {
		case '"':
			inStr = true
			has = true
		case '(':
			depth++
			cur.WriteByte(ch)
			has = true
		case ')':
			if depth == 0 {
				if has {
					args = append(args, strings.TrimSpace(cur.String()))
				}
				return args, i, true
			}
			depth--
			cur.WriteByte(ch)
		case ',':
			if depth == 0 {
				args = append(args, strings.TrimSpace(cur.String()))
				cur.Reset()
				has = false
			} else {
				cur.WriteByte(ch)
			}
		case ' ', '\t', '\r', '\n':
			// Skip spaces outside strings.
		default:
			cur.WriteByte(ch)
			has = true
		}
	}
	return nil, 0, false
}

func parseRouterDevices(body string) []RouterDevice {
	var out []RouterDevice
	seen := map[string]bool{} // the page can list the same device twice
	for _, a := range jsCallLists(body, "USERDevice") {
		if len(a) < 10 || !strings.Contains(a[0], "X_HW_UserDev") {
			continue
		}
		key := strings.ToLower(a[1]) + "|" + strings.ToLower(a[2])
		if seen[key] {
			continue
		}
		seen[key] = true
		name := strings.TrimSpace(a[9])
		if name == "--" {
			name = ""
		}
		d := RouterDevice{
			Name:   name,
			IP:     a[1],
			MAC:    strings.ToLower(a[2]),
			Band:   bandFromPort(a[3]),
			Online: strings.EqualFold(a[6], "Online"),
		}
		if d.Online {
			d.Time = fmtConnTime(a[8])
		}
		out = append(out, d)
	}
	return out
}

func parseAssociatedDevices(body string) []RouterDevice {
	var out []RouterDevice
	for _, a := range jsCallLists(body, "stAssociatedDevice") {
		if len(a) < 15 || !strings.Contains(a[0], "AssociatedDevice") {
			continue
		}
		idx := wlanIndex(a[0])
		if idx == 0 {
			continue
		}
		rx, _ := strconv.Atoi(a[3])
		tx, _ := strconv.Atoi(a[4])
		rssi, err := strconv.Atoi(a[5])
		d := RouterDevice{
			Name:     strings.TrimSpace(a[14]),
			IP:       a[13],
			MAC:      strings.ToLower(a[1]),
			Band:     bandFromWLANIndex(idx),
			Standard: a[9],
			RxRate:   rx,
			TxRate:   tx,
			HasRates: true,
		}
		if err == nil && rssi < 0 {
			d.Signal = rssi
			d.HasSignal = true
		}
		out = append(out, d)
	}
	return out
}

// mergeAssociated adds the radio details from the station table to the
// router's device list. The table is the better source for the band and the
// signal, because the device list only shows the port that gave out the IP.
func mergeAssociated(devices []RouterDevice, assoc []RouterDevice) {
	byMAC := map[string]RouterDevice{}
	byIP := map[string]RouterDevice{}
	for _, a := range assoc {
		if a.MAC != "" {
			byMAC[a.MAC] = a
		}
		if a.IP != "" && a.IP != "--" {
			byIP[a.IP] = a
		}
	}
	for i := range devices {
		a, ok := byMAC[devices[i].MAC]
		if !ok {
			a, ok = byIP[devices[i].IP]
		}
		if !ok {
			continue
		}
		if a.Band != "" {
			devices[i].Band = a.Band
		}
		if a.HasSignal {
			devices[i].Signal = a.Signal
			devices[i].HasSignal = true
		}
		if a.HasRates {
			devices[i].RxRate, devices[i].TxRate, devices[i].HasRates = a.RxRate, a.TxRate, true
		}
		if devices[i].Name == "" {
			devices[i].Name = a.Name
		}
		if a.Standard != "" {
			devices[i].Standard = a.Standard
		}
	}
}

// parseRouterAccounts reads the router web accounts from the account page.
// UserInfo holds the account that is logged in now, with a flag that says
// whether its password is still the default. The modify list holds every
// account name.
func parseRouterAccounts(body string) []RouterAccount {
	var out []RouterAccount
	seen := map[string]int{}
	for _, a := range jsCallLists(body, "stNormalUserInfo") {
		if len(a) < 3 || (a[1] != "0" && a[1] != "1") {
			continue // the function definition has no values
		}
		name := strings.TrimSpace(a[0])
		if name == "" {
			continue
		}
		seen[strings.ToLower(name)] = len(out)
		out = append(out, RouterAccount{
			Name:        name,
			HasPassFlag: true,
			DefaultPass: a[1] == "0",
		})
	}
	for _, a := range jsCallLists(body, "stModifyUserInfo") {
		if len(a) < 2 || !strings.Contains(a[0], "X_HW_WebUserInfo") {
			continue
		}
		name := strings.TrimSpace(a[1])
		if name == "" {
			continue
		}
		if _, ok := seen[strings.ToLower(name)]; ok {
			continue
		}
		seen[strings.ToLower(name)] = len(out)
		out = append(out, RouterAccount{Name: name})
	}
	return out
}

// parseLoginLog reads the router user log and keeps only login and logout
// events. The log is one long JavaScript string with \\xNN escapes.
func parseLoginLog(body string) []RouterLogin {
	const marker = `logarea").value='`
	i := strings.Index(body, marker)
	if i < 0 {
		return nil
	}
	rest := body[i+len(marker):]
	j := strings.Index(rest, "';")
	if j < 0 {
		return nil
	}
	text := decodeJSString(rest[:j])
	var out []RouterLogin
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if !strings.Contains(line, "Type:Login") && !strings.Contains(line, "Type:Logout") {
			continue
		}
		ev := RouterLogin{
			Action: "login",
			User:   logField(line, "Username:"),
		}
		if strings.Contains(line, "Type:Logout") {
			ev.Action = "logout"
		}
		if len(line) >= 19 {
			ev.Time = line[:19]
		}
		term := logField(line, "Terminal:")
		if k := strings.IndexByte(term, '('); k >= 0 {
			ev.Terminal = strings.TrimSpace(term[:k])
			ev.IP = strings.TrimRight(strings.TrimSpace(term[k+1:]), ")")
		} else {
			ev.Terminal = term
		}
		out = append(out, ev)
	}
	return out
}

// logField returns the value after key in one comma-separated log line.
func logField(line, key string) string {
	i := strings.Index(line, key)
	if i < 0 {
		return ""
	}
	rest := line[i+len(key):]
	if j := strings.IndexByte(rest, ','); j >= 0 {
		rest = rest[:j]
	}
	return strings.TrimSpace(rest)
}

// decodeJSString decodes a JavaScript string body with \\xNN, \\r, \\n, \\t
// and \\\\ escapes.
func decodeJSString(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch != '\\' || i+1 >= len(s) {
			b.WriteByte(ch)
			continue
		}
		switch s[i+1] {
		case 'x':
			if i+3 < len(s) {
				if v, err := strconv.ParseUint(s[i+2:i+4], 16, 8); err == nil {
					b.WriteByte(byte(v))
					i += 3
					continue
				}
			}
			b.WriteByte(s[i+1])
			i++
		case 'r':
			b.WriteByte('\r')
			i++
		case 'n':
			b.WriteByte('\n')
			i++
		case 't':
			b.WriteByte('\t')
			i++
		default:
			b.WriteByte(s[i+1])
			i++
		}
	}
	return b.String()
}

// applyAccountLogins sets the last login state of each account from the log.
func applyAccountLogins(accounts []RouterAccount, logins []RouterLogin) {
	last := map[string]RouterLogin{}
	for _, ev := range logins {
		if ev.User != "" {
			last[strings.ToLower(ev.User)] = ev
		}
	}
	for i := range accounts {
		ev, ok := last[strings.ToLower(accounts[i].Name)]
		if !ok {
			continue
		}
		accounts[i].SignedIn = ev.Action == "login"
		accounts[i].LastAt = ev.Time
		accounts[i].LastIP = ev.IP
	}
}

// recentLogins returns the newest n events, newest first.
func recentLogins(logins []RouterLogin, n int) []RouterLogin {
	if len(logins) == 0 {
		return nil
	}
	if len(logins) > n {
		logins = logins[len(logins)-n:]
	}
	out := make([]RouterLogin, 0, len(logins))
	for i := len(logins) - 1; i >= 0; i-- {
		out = append(out, logins[i])
	}
	return out
}

func parsePacketInfo(body string) map[int]packetCounter {
	out := map[int]packetCounter{}
	for _, a := range jsCallLists(body, "stPacketInfo") {
		if len(a) < 5 {
			continue
		}
		idx := wlanIndex(a[0])
		if idx == 0 {
			continue
		}
		sent, err1 := strconv.ParseUint(a[1], 10, 64)
		recv, err2 := strconv.ParseUint(a[3], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		out[idx] = packetCounter{sent: sent, recv: recv}
	}
	return out
}

// wlanIndex reads N from a domain like "...WLANConfiguration.5.AssociatedDevice.1".
func wlanIndex(domain string) int {
	const key = "WLANConfiguration."
	i := strings.Index(domain, key)
	if i < 0 {
		return 0
	}
	rest := domain[i+len(key):]
	j := 0
	for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
		j++
	}
	n, _ := strconv.Atoi(rest[:j])
	return n
}

func bandFromWLANIndex(idx int) string {
	switch idx {
	case 0:
		return ""
	case 1:
		return "2.4 GHz"
	case 5:
		return "5 GHz"
	}
	return fmt.Sprintf("WLAN %d", idx)
}

// bandFromPort maps the router port name to a band. It is only a fallback
// when the station table has no row for the device.
func bandFromPort(port string) string {
	switch {
	case strings.HasPrefix(port, "SSID0"), strings.HasPrefix(port, "SSID1"):
		return "2.4 GHz"
	case strings.HasPrefix(port, "SSID5"):
		return "5 GHz"
	case strings.HasPrefix(port, "LAN"), strings.HasPrefix(port, "ETH"):
		return "Ethernet"
	}
	return ""
}

// fmtConnTime turns the router's "H:MM" or "H:MM:SS" value into short text.
func fmtConnTime(t string) string {
	parts := strings.Split(strings.TrimSpace(t), ":")
	if len(parts) < 2 {
		return ""
	}
	n := make([]int, len(parts))
	for i, p := range parts {
		v, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil {
			return ""
		}
		n[i] = v
	}
	switch len(parts) {
	case 2:
		h, m := n[0], n[1]
		switch {
		case h == 0 && m == 0:
			return ""
		case h == 0:
			return fmt.Sprintf("%dm", m)
		}
		return fmt.Sprintf("%dh%02dm", h, m)
	default:
		h, m, s := n[0], n[1], n[2]
		switch {
		case h == 0 && m == 0 && s == 0:
			return ""
		case h == 0 && m == 0:
			return fmt.Sprintf("%ds", s)
		case h == 0:
			return fmt.Sprintf("%dm%02ds", m, s)
		}
		return fmt.Sprintf("%dh%02dm", h, m)
	}
}

func ipv4Less(a, b string) bool {
	ia, ib := net.ParseIP(a).To4(), net.ParseIP(b).To4()
	if ia == nil || ib == nil {
		return a < b
	}
	return string(ia) < string(ib)
}
