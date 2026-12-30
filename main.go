package main

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const refreshEvery = 15 * time.Second

// ---------- messages ----------

type scanDoneMsg struct {
	networks []Network
	iface    InterfaceInfo
	profiles []WiFiProfile
	profErr  error
	audit    *AuditInfo
	at       time.Time
	err      error
}

type sweepDoneMsg struct {
	lan LANInfo
}

type routerDoneMsg struct {
	data RouterData
	err  error
}

type connectDoneMsg struct {
	ssid         string
	err          error
	disconnected bool
}

type tickMsg time.Time

// ---------- model ----------

type tabID int

const (
	tabNetworks tabID = iota
	tabSaved
	tabAudit
	tabSurround
	tabRouter
	tabCount
)

type model struct {
	networks []Network
	iface    InterfaceInfo
	profiles []WiFiProfile
	profErr  error
	audit    *AuditInfo
	sweeping bool

	tab         tabID
	cursor      int // selected row in the Networks tab
	savedCur    int // selected row in the Saved Wi-Fi tab
	surroundCur int // selected row in the Surrounding tab
	auditScroll int // first visible line in the Audit tab
	showPass    bool
	showNetPass bool // reveal saved password for the selected network
	splash      bool // show the welcome page until a key is pressed

	width    int
	height   int
	lastScan time.Time
	err      error
	scanning bool

	promptActive bool
	promptMode   int // promptPassword, promptHiddenSSID or promptHiddenPass
	promptSSID   string
	promptSec    string
	promptInput  string
	promptErr    string
	connecting   bool
	statusMsg    string
	statusMsgAt  time.Time

	speedRunning bool
	speedStage   string
	speedLive    float64
	speedPct     int
	speed        *SpeedResult
	speedCh      chan tea.Msg

	qrActive  bool
	qrSSID    string
	qrSec     string
	qrPass    string
	qrHasPass bool
	qrLines   []string

	routerUser     string
	routerPass     string
	routerLoggedIn bool
	routerLoading  bool
	routerErr      string
	routerData     RouterData
	routerLast     time.Time
	routerScroll   int
}

// Prompt steps.
const (
	promptPassword = iota
	promptHiddenSSID
	promptHiddenPass
	promptRouterUser
	promptRouterPass
)

func newModel() model { return model{width: 120, height: 40, scanning: true, splash: true} }

func (m model) Init() tea.Cmd { return tea.Batch(scanCmd(), tickCmd()) }

func scanCmd() tea.Cmd {
	return func() tea.Msg {
		nets, iface, err := ScanWiFi()
		profiles, profErr := ScanProfiles()
		var audit *AuditInfo
		if err == nil {
			audit = buildAudit(nets, iface, profiles)
		}
		return scanDoneMsg{
			networks: nets,
			iface:    iface,
			profiles: profiles,
			profErr:  profErr,
			audit:    audit,
			at:       time.Now(),
			err:      err,
		}
	}
}

func sweepCmd(ifName string) tea.Cmd {
	return func() tea.Msg {
		return sweepDoneMsg{lan: SweepLAN(ifName)}
	}
}

func tickCmd() tea.Cmd {
	return tea.Tick(refreshEvery, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// routerGateway returns the router address for the current Wi-Fi connection.
func (m model) routerGateway() string {
	if m.audit != nil && m.audit.LAN.Gateway != "" {
		return m.audit.LAN.Gateway
	}
	if m.iface.Connected && m.iface.Name != "" {
		return gatewayFromIPConfig(m.iface.Name)
	}
	return ""
}

// startRouterFetch refreshes the Router tab. It asks for the router admin
// login first when no login is known yet.
func (m *model) startRouterFetch() tea.Cmd {
	if m.routerLoading {
		return nil
	}
	gw := m.routerGateway()
	if gw == "" {
		m.routerErr = "No router gateway found. Connect to Wi-Fi, then press r to scan."
		return nil
	}
	if m.routerUser == "" || m.routerPass == "" {
		m.promptActive = true
		m.promptMode = promptRouterUser
		m.promptInput = m.routerUser
		if m.promptInput == "" {
			m.promptInput = "admin"
		}
		m.promptErr = ""
		return nil
	}
	m.routerLoading = true
	m.routerErr = ""
	return routerFetchCmd(gw, m.routerUser, m.routerPass)
}

func routerFetchCmd(gateway, user, pass string) tea.Cmd {
	return func() tea.Msg {
		data, err := FetchRouter(gateway, user, pass)
		return routerDoneMsg{data: data, err: err}
	}
}

func nextTab(t tabID) tabID { return (t + 1) % tabCount }
func prevTab(t tabID) tabID { return (t + tabCount - 1) % tabCount }

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height

	case tea.KeyMsg:
		if m.splash {
			if msg.String() == "ctrl+c" {
				return m, tea.Quit
			}
			m.splash = false
			return m, nil
		}
		if m.qrActive {
			if msg.String() == "ctrl+c" {
				return m, tea.Quit
			}
			m.qrActive = false
			m.qrLines = nil
			return m, nil
		}
		if m.promptActive {
			return m.handlePromptKey(msg)
		}
		switch msg.String() {
		case "ctrl+c", "q":
			return m, tea.Quit
		case "1":
			m.tab = tabNetworks
		case "2":
			m.tab = tabSaved
		case "3":
			m.tab = tabAudit
		case "4":
			m.tab = tabSurround
		case "5":
			if m.tab != tabRouter {
				m.tab = tabRouter
				// Open the login prompt at once when the tab has no session yet.
				if !m.routerLoggedIn && !m.routerLoading && m.routerErr == "" && m.routerData.At.IsZero() {
					cmd := m.startRouterFetch()
					return m, cmd
				}
			}
		case "tab":
			m.tab = nextTab(m.tab)
		case "shift+tab":
			m.tab = prevTab(m.tab)
		case "r":
			if m.tab == tabRouter {
				cmd := m.startRouterFetch()
				return m, cmd
			}
			if !m.scanning {
				m.scanning = true
				return m, scanCmd()
			}
		case "p":
			switch m.tab {
			case tabSaved:
				m.showPass = !m.showPass
			case tabNetworks, tabSurround:
				m.showNetPass = !m.showNetPass
			}
		case "s":
			canSweep := m.tab == tabAudit || m.selectedConnected()
			if canSweep && !m.sweeping && m.iface.Name != "" {
				m.sweeping = true
				return m, sweepCmd(m.iface.Name)
			}
		case "w":
			if m.tab != tabAudit && m.tab != tabRouter {
				m.openQRShare()
			}
		case "h":
			if m.tab == tabSurround && !m.connecting {
				m.promptActive = true
				m.promptMode = promptHiddenSSID
				m.promptSSID = ""
				m.promptSec = ""
				m.promptInput = ""
				m.promptErr = ""
			}
		case "enter":
			if m.tab == tabSurround && !m.connecting {
				return m.beginConnect()
			}
			if m.tab == tabRouter {
				cmd := m.startRouterFetch()
				return m, cmd
			}
		case "l":
			if m.tab == tabRouter {
				m.promptActive = true
				m.promptMode = promptRouterUser
				m.promptInput = m.routerUser
				if m.promptInput == "" {
					m.promptInput = "admin"
				}
				m.promptErr = ""
			}
		case "d":
			if m.tab == tabSurround && m.iface.Connected && !m.connecting && m.iface.Name != "" {
				m.connecting = true
				m.statusMsg = "Disconnecting…"
				m.statusMsgAt = time.Now()
				return m, disconnectCmd(m.iface.Name)
			}
		case "o":
			if m.tab == tabAudit || m.tab == tabRouter {
				if m.audit == nil || m.audit.LAN.Gateway == "" {
					m.statusMsg = "No router gateway found. Connect to Wi-Fi, then rescan."
					m.statusMsgAt = time.Now()
				} else {
					adminURL := "https://" + m.audit.LAN.Gateway + "/"
					m.statusMsgAt = time.Now()
					if err := OpenBrowser(adminURL); err != nil {
						m.statusMsg = "Could not open the browser: " + err.Error()
					} else {
						m.statusMsg = "Opened router admin page in your browser: " + adminURL
					}
				}
			}
		case "t":
			if m.tab == tabAudit {
				if m.speedRunning {
					m.statusMsg = "Speed test is already running…"
					m.statusMsgAt = time.Now()
					break
				}
				m.speedCh, _ = startSpeedTest()
				m.speedRunning = true
				m.speedStage = "latency"
				m.speedLive = 0
				m.speedPct = 0
				m.auditScroll = 0
				m.statusMsg = "Testing internet speed…"
				m.statusMsgAt = time.Now()
				return m, waitSpeedCmd(m.speedCh)
			}
		case "up", "k":
			switch m.tab {
			case tabAudit:
				if m.auditScroll > 0 {
					m.auditScroll--
				}
			case tabRouter:
				if m.routerScroll > 0 {
					m.routerScroll--
				}
			default:
				m.moveCursor(-1)
			}
		case "down", "j":
			switch m.tab {
			case tabAudit:
				m.auditScroll++
			case tabRouter:
				m.routerScroll++
			default:
				m.moveCursor(1)
			}
		case "g", "home":
			switch m.tab {
			case tabAudit:
				m.auditScroll = 0
			case tabRouter:
				m.routerScroll = 0
			default:
				m.setCursor(0)
			}
		case "G", "end":
			switch m.tab {
			case tabAudit:
				m.auditScroll = 1 << 20
			case tabRouter:
				m.routerScroll = 1 << 20
			default:
				m.setCursor(m.tabLen() - 1)
			}
		}

	case scanDoneMsg:
		m.scanning = false
		m.sweeping = false
		m.lastScan = msg.at
		m.err = msg.err
		m.iface = msg.iface
		m.networks = msg.networks
		m.profiles = msg.profiles
		m.profErr = msg.profErr
		m.audit = msg.audit
		if m.cursor >= len(m.networks) {
			m.cursor = len(m.networks) - 1
		}
		if m.cursor < 0 {
			m.cursor = 0
		}
		if m.savedCur >= len(m.profiles) {
			m.savedCur = len(m.profiles) - 1
		}
		if m.savedCur < 0 {
			m.savedCur = 0
		}
		if n := len(m.surroundingEntries()); m.surroundCur >= n {
			m.surroundCur = n - 1
		}
		if m.surroundCur < 0 {
			m.surroundCur = 0
		}

	case connectDoneMsg:
		m.connecting = false
		switch {
		case msg.err != nil:
			m.statusMsg = "Action failed: " + msg.err.Error()
		case msg.disconnected:
			m.statusMsg = "Disconnected. You are no longer connected to Wi-Fi."
		default:
			m.statusMsg = "Connect request sent for " + msg.ssid + ". Checking the connection…"
		}
		m.statusMsgAt = time.Now()
		if !m.scanning {
			m.scanning = true
			return m, scanCmd()
		}

	case sweepDoneMsg:
		m.sweeping = false
		if m.audit != nil {
			m.audit.LAN = msg.lan
		}

	case speedProgressMsg:
		m.speedStage = msg.stage
		m.speedLive = msg.mbps
		m.speedPct = msg.pct
		if m.speedCh != nil {
			return m, waitSpeedCmd(m.speedCh)
		}

	case speedDoneMsg:
		m.speedRunning = false
		m.speedCh = nil
		m.speed = msg.res
		m.statusMsg = ""

	case routerDoneMsg:
		m.routerLoading = false
		m.routerLast = time.Now()
		if msg.err != nil {
			m.routerErr = msg.err.Error()
			if strings.Contains(m.routerErr, "login failed") {
				m.routerLoggedIn = false
			}
		} else {
			m.routerErr = ""
			m.routerData = msg.data
			m.routerLoggedIn = true
			m.routerScroll = 0
		}

	case tickMsg:
		cmds := []tea.Cmd{tickCmd()}
		if !m.scanning {
			m.scanning = true
			cmds = append(cmds, scanCmd())
		}
		if m.tab == tabRouter && m.routerLoggedIn && !m.routerLoading && !m.promptActive && time.Since(m.routerLast) >= refreshEvery {
			if cmd := m.startRouterFetch(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		return m, tea.Batch(cmds...)
	}
	return m, nil
}

// selectedConnected reports whether the selected Networks row is the network
// this PC is connected to.
func (m model) selectedConnected() bool {
	switch m.tab {
	case tabNetworks:
		return m.cursor >= 0 && m.cursor < len(m.networks) && m.networks[m.cursor].Connected
	case tabSurround:
		entries := m.surroundingEntries()
		return m.surroundCur >= 0 && m.surroundCur < len(entries) && entries[m.surroundCur].Connected
	}
	return false
}

// savedProfileFor returns the profile saved on this PC that matches ssid.
func (m model) savedProfileFor(ssid string) *WiFiProfile {
	if ssid == "" {
		return nil
	}
	for i := range m.profiles {
		if strings.EqualFold(m.profiles[i].Name, ssid) {
			return &m.profiles[i]
		}
	}
	return nil
}

func (m model) tabLen() int {
	switch m.tab {
	case tabSaved:
		return len(m.profiles)
	case tabAudit:
		return 0
	case tabSurround:
		return len(m.surroundingEntries())
	}
	return len(m.networks)
}

func (m *model) cur() *int {
	switch m.tab {
	case tabSaved:
		return &m.savedCur
	case tabSurround:
		return &m.surroundCur
	}
	return &m.cursor
}

// apEntry is one access point row in the Surrounding tab.
type apEntry struct {
	SSID       string
	Security   string
	Encryption string
	AP         AccessPoint
	Connected  bool
	Saved      bool
	NetIdx     int
}

// surroundingEntries flattens every visible network into one row per access
// point (BSSID), sorted by signal strength.
func (m model) surroundingEntries() []apEntry {
	var out []apEntry
	for ni := range m.networks {
		n := &m.networks[ni]
		saved := m.savedProfileFor(n.SSID) != nil
		for _, ap := range n.APs {
			conn := n.Connected && (m.iface.BSSID == "" || strings.EqualFold(ap.BSSID, m.iface.BSSID))
			out = append(out, apEntry{
				SSID:       n.SSID,
				Security:   n.Security,
				Encryption: n.Encryption,
				AP:         ap,
				Connected:  conn,
				Saved:      saved,
				NetIdx:     ni,
			})
		}
	}

	// If the adapter reports a connected network but no row matched its BSSID,
	// mark the strongest access point of that network as connected.
	found := false
	for i := range out {
		if out[i].Connected {
			found = true
			break
		}
	}
	if m.iface.Connected && !found {
		bestIdx, bestBSSID, bestSignal := -1, "", -1
		for ni := range m.networks {
			if !m.networks[ni].Connected {
				continue
			}
			ap := m.networks[ni].BestAP()
			if ap.Signal > bestSignal {
				bestSignal, bestIdx, bestBSSID = ap.Signal, ni, ap.BSSID
			}
		}
		if bestIdx >= 0 {
			for i := range out {
				if out[i].NetIdx == bestIdx && out[i].AP.BSSID == bestBSSID {
					out[i].Connected = true
					break
				}
			}
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].AP.Signal != out[j].AP.Signal {
			return out[i].AP.Signal > out[j].AP.Signal
		}
		if !strings.EqualFold(out[i].SSID, out[j].SSID) {
			return strings.ToLower(out[i].SSID) < strings.ToLower(out[j].SSID)
		}
		return out[i].AP.Channel < out[j].AP.Channel
	})
	return out
}

func (m *model) moveCursor(d int) {
	c := m.cur()
	n := *c + d
	if n < 0 {
		n = 0
	}
	if last := m.tabLen() - 1; n > last {
		n = last
	}
	if n < 0 {
		n = 0
	}
	*c = n
}

func (m *model) setCursor(n int) {
	c := m.cur()
	if n < 0 {
		n = 0
	}
	if last := m.tabLen() - 1; n > last {
		n = last
	}
	if n < 0 {
		n = 0
	}
	*c = n
}

// ---------- styles ----------

var (
	colAccent = lipgloss.Color("39")
	colGreen  = lipgloss.Color("42")
	colYellow = lipgloss.Color("214")
	colRed    = lipgloss.Color("203")
	colMuted  = lipgloss.Color("244")
	colText   = lipgloss.Color("252")
	colSelBg  = lipgloss.Color("61")
	colBorder = lipgloss.Color("239")

	titleStyle       = lipgloss.NewStyle().Bold(true).Foreground(colAccent)
	badgeStyle       = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("231")).Background(colAccent).Padding(0, 1)
	sectionStyle     = lipgloss.NewStyle().Bold(true).Foreground(colAccent)
	mutedStyle       = lipgloss.NewStyle().Foreground(colMuted)
	headStyle        = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("250"))
	boldStyle        = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("255"))
	textStyle        = lipgloss.NewStyle().Foreground(colText)
	nameStyle        = lipgloss.NewStyle().Foreground(lipgloss.Color("255"))
	greenBold        = lipgloss.NewStyle().Bold(true).Foreground(colGreen)
	redBold          = lipgloss.NewStyle().Bold(true).Foreground(colRed)
	okTagStyle       = lipgloss.NewStyle().Bold(true).Foreground(colGreen)
	selStyle         = lipgloss.NewStyle().Bold(true).Background(colSelBg).Foreground(lipgloss.Color("231"))
	boxStyle         = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colBorder).Padding(0, 1)
	errBoxStyle      = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colRed).Foreground(colRed).Padding(0, 1)
	tabActiveStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("231")).Background(colAccent).Padding(0, 1)
	tabInactiveStyle = lipgloss.NewStyle().Foreground(colMuted).Padding(0, 1)
)

func signalStyle(pct int) lipgloss.Style {
	c := colRed
	switch {
	case pct >= 75:
		c = colGreen
	case pct >= 50:
		c = colYellow
	}
	return lipgloss.NewStyle().Bold(true).Foreground(c)
}

func auditRatingStyle(rating string) lipgloss.Style {
	c := colYellow
	switch rating {
	case "STRONG", "GOOD":
		c = colGreen
	case "WEAK", "AT RISK":
		c = colRed
	}
	return lipgloss.NewStyle().Bold(true).Foreground(c)
}

func findingTag(level string) string {
	switch level {
	case "OK":
		return greenBold.Render("[OK]  ")
	case "WARN":
		return redBold.Render("[WARN]")
	default:
		return mutedStyle.Render("[INFO]")
	}
}

// ---------- layout ----------

const (
	wSignal   = 15 // 10 bar cells + space + "100%"
	wBand     = 13
	wTag      = 9 // "CONNECTED"
	wSecurity = 16
	wBSSID    = 17
	wClients  = 7
	wCipher   = 10
	wPass     = 24
)

type layout struct {
	ssid                                 int
	showSecurity, showBSSID, showClients bool
}

// layoutFor picks the network-table columns that fit in the terminal width.
func layoutFor(width int) layout {
	l := layout{ssid: 26}
	if width >= 89 {
		l.showSecurity = true
	}
	if width >= 108 && l.showSecurity {
		l.showBSSID = true
	}
	if width >= 117 && l.showBSSID {
		l.showClients = true
	}
	if width < 71 {
		l.ssid = max(width-45, 10)
	}
	return l
}

func (l layout) rowWidth() int {
	w := 1 + 1 + l.ssid + 2 + wSignal + 2 + wBand
	if l.showSecurity {
		w += 2 + wSecurity
	}
	if l.showBSSID {
		w += 2 + wBSSID
	}
	if l.showClients {
		w += 2 + wClients
	}
	w += 2 + wTag
	return w
}

type savedLayout struct {
	ssid       int
	showCipher bool
}

func savedLayoutFor(width int) savedLayout {
	l := savedLayout{ssid: 28, showCipher: width >= 86}
	used := 1 + 1 + l.ssid + 2 + wSecurity + 2 + wPass
	if l.showCipher {
		used += 2 + wCipher
	}
	if width < used {
		l.ssid = max(l.ssid-(used-width), 12)
	}
	return l
}

func (l savedLayout) rowWidth() int {
	w := 1 + 1 + l.ssid + 2 + wSecurity + 2 + wPass
	if l.showCipher {
		w += 2 + wCipher
	}
	return w
}

// ---------- view ----------

func (m model) View() string {
	if m.splash {
		return m.splashView()
	}
	if m.qrActive {
		return m.qrView()
	}
	width := m.width
	if width <= 0 {
		width = 110
	}

	var b strings.Builder
	b.WriteString(" " + titleStyle.Render("free_wifi_prototype") + "  " + badgeStyle.Render("PROTOTYPE") + "\n")
	b.WriteString(" " + m.tabBar() + "\n")
	b.WriteString(" " + m.connectionLine() + "\n\n")

	switch m.tab {
	case tabSaved:
		m.savedView(&b, width)
	case tabAudit:
		m.auditView(&b, width)
	case tabSurround:
		m.surroundView(&b, width)
	case tabRouter:
		m.routerView(&b, width)
	default:
		m.networksView(&b, width)
	}

	b.WriteString("\n " + m.helpLine() + "\n")
	return b.String()
}

func (m model) tabBar() string {
	names := []string{
		fmt.Sprintf("[1] Networks (%d)", len(m.networks)),
		fmt.Sprintf("[2] Saved Wi-Fi (%d)", len(m.profiles)),
		"[3] Audit",
		fmt.Sprintf("[4] Surrounding (%d)", len(m.surroundingEntries())),
		"[5] Router",
	}
	var b strings.Builder
	for i, name := range names {
		if tabID(i) == m.tab {
			b.WriteString(tabActiveStyle.Render(name))
		} else {
			b.WriteString(tabInactiveStyle.Render(name))
		}
	}
	return b.String()
}

func (m model) connectionLine() string {
	i := m.iface
	if !i.Connected {
		return mutedStyle.Render("○ Not connected to a Wi-Fi network")
	}

	line := greenBold.Render("● Connected to "+i.SSID) + "  " + boldStyle.Render(fmt.Sprintf("%d%%", i.Signal))
	if i.Rssi != 0 {
		line += " " + mutedStyle.Render(fmt.Sprintf("(%d dBm)", i.Rssi))
	}

	var meta []string
	if i.Band != "" {
		meta = append(meta, i.Band)
	}
	if i.Channel > 0 {
		meta = append(meta, fmt.Sprintf("ch %d", i.Channel))
	}
	if i.Security != "" {
		meta = append(meta, i.Security)
	}
	if i.Radio != "" {
		meta = append(meta, i.Radio)
	}
	if len(meta) > 0 {
		line += "  " + mutedStyle.Render("· "+strings.Join(meta, " · "))
	}
	return line
}

func (m model) scanState() string {
	if m.scanning {
		return "  " + lipgloss.NewStyle().Bold(true).Foreground(colYellow).Render("↻ scanning…")
	}
	if !m.lastScan.IsZero() {
		return "  " + mutedStyle.Render("· last scan "+m.lastScan.Format("15:04:05"))
	}
	return ""
}

// ----- Networks tab -----

func (m model) networksView(b *strings.Builder, width int) {
	l := layoutFor(width)

	if m.err != nil {
		b.WriteString(" " + errBoxStyle.Render("Scan failed: "+truncate(m.err.Error(), max(width-8, 30))) + "\n")
		b.WriteString(" " + mutedStyle.Render("Check that Wi-Fi is on, then press r to scan again.") + "\n")
		return
	}

	connected := 0
	for _, n := range m.networks {
		if n.Connected {
			connected++
		}
	}
	left := fmt.Sprintf("%d network(s) visible", len(m.networks))
	if connected > 0 {
		left += fmt.Sprintf(" · %d connected", connected)
	}
	b.WriteString(" " + mutedStyle.Render(left) + m.scanState() + "\n")
	if m.statusMsg != "" && (m.connecting || time.Since(m.statusMsgAt) < 20*time.Second) {
		b.WriteString(" " + boldStyle.Render(truncate(m.statusMsg, max(width-4, 30))) + "\n")
	}
	b.WriteString("\n")

	sepW := l.rowWidth()
	if sepW > width-2 {
		sepW = width - 2
	}
	if sepW < 20 {
		sepW = 20
	}
	b.WriteString(" " + m.headerRow(l) + "\n")
	b.WriteString(" " + mutedStyle.Render(strings.Repeat("─", sepW)) + "\n")

	if len(m.networks) == 0 {
		b.WriteString("\n " + mutedStyle.Render("No Wi-Fi networks visible. Press r to scan again.") + "\n")
		return
	}

	maxRows := max(m.height-19, 2)
	if maxRows > len(m.networks) {
		maxRows = len(m.networks)
	}
	start := 0
	if m.cursor >= maxRows {
		start = m.cursor - maxRows + 1
	}
	end := start + maxRows
	if end > len(m.networks) {
		end = len(m.networks)
	}
	for i := start; i < end; i++ {
		b.WriteString(" " + m.renderRow(l, m.networks[i], i == m.cursor) + "\n")
	}
	if start > 0 || end < len(m.networks) {
		b.WriteString(" " + mutedStyle.Render(fmt.Sprintf("showing %d–%d of %d", start+1, end, len(m.networks))) + "\n")
	}
	b.WriteString("\n " + m.netDetailBox() + "\n")
}

func (m model) headerRow(l layout) string {
	var b strings.Builder
	b.WriteString(pad("", 1) + " " + pad("SSID", l.ssid) + "  " + pad("SIGNAL", wSignal) + "  " + pad("BAND · CH", wBand))
	if l.showSecurity {
		b.WriteString("  " + pad("SECURITY", wSecurity))
	}
	if l.showBSSID {
		b.WriteString("  " + pad("BSSID", wBSSID))
	}
	if l.showClients {
		b.WriteString("  " + pad("CLIENTS", wClients))
	}
	b.WriteString("  " + pad("STATUS", wTag))
	return headStyle.Render(b.String())
}

func (m model) renderRow(l layout, n Network, selected bool) string {
	ap := n.BestAP()

	name := n.SSID
	if name == "" {
		name = "(hidden)"
	}

	sigText := signalBar(ap.Signal) + fmt.Sprintf(" %3d%%", clamp(ap.Signal, 0, 100))
	tagText := ""
	if n.Connected {
		tagText = "CONNECTED"
	}

	var b strings.Builder
	if selected {
		b.WriteString("› " + pad(name, l.ssid) + "  " + pad(sigText, wSignal) + "  " + pad(bandLabel(ap), wBand))
		if l.showSecurity {
			b.WriteString("  " + pad(securityLabel(n), wSecurity))
		}
		if l.showBSSID {
			b.WriteString("  " + pad(ap.BSSID, wBSSID))
		}
		if l.showClients {
			b.WriteString("  " + pad(stationsLabel(ap), wClients))
		}
		b.WriteString("  " + pad(tagText, wTag))
		plain := b.String()
		if w := lipgloss.Width(plain); w < l.rowWidth() {
			plain += strings.Repeat(" ", l.rowWidth()-w)
		}
		return selStyle.Render(plain)
	}

	sig := signalStyle(ap.Signal)
	b.WriteString("  " + nameStyle.Render(pad(name, l.ssid)) + "  ")
	b.WriteString(sig.Render(pad(sigText, wSignal)) + "  ")
	b.WriteString(mutedStyle.Render(pad(bandLabel(ap), wBand)))
	if l.showSecurity {
		b.WriteString("  " + textStyle.Render(pad(securityLabel(n), wSecurity)))
	}
	if l.showBSSID {
		b.WriteString("  " + mutedStyle.Render(pad(ap.BSSID, wBSSID)))
	}
	if l.showClients {
		b.WriteString("  " + textStyle.Render(pad(stationsLabel(ap), wClients)))
	}
	b.WriteString("  " + okTagStyle.Render(pad(tagText, wTag)))
	return b.String()
}

func (m model) netDetailBox() string {
	if len(m.networks) == 0 || m.cursor < 0 || m.cursor >= len(m.networks) {
		return ""
	}
	n := m.networks[m.cursor]
	ap := n.BestAP()

	contentW := m.boxWidth()

	name := n.SSID
	if name == "" {
		name = "(hidden network)"
	}
	sec := n.Security
	if sec == "" {
		sec = "Unknown security"
	}
	if n.Encryption != "" {
		sec += " / " + n.Encryption
	}
	status := ""
	if n.Connected {
		status = "   ● CONNECTED"
	}
	head := boldStyle.Render(truncate(name+"   "+sec+status, contentW))

	metaText := "Best AP " + ap.BSSID
	if ap.Radio != "" {
		metaText += " · " + ap.Radio
	}
	if bc := bandLabel(ap); bc != "" && bc != "—" {
		metaText += " · " + bc
	}
	sig := signalStyle(ap.Signal).Render("Signal " + signalBar(ap.Signal) + fmt.Sprintf(" %d%%", clamp(ap.Signal, 0, 100)))
	line2 := sig + mutedStyle.Render("  ·  "+truncate(metaText, max(contentW-27, 8)))

	passLine := m.passwordLine(n.SSID, contentW)
	clientLine := clientLine(ap)

	// Devices on this PC's local network: only for the connected network.
	var devLine string
	if n.Connected {
		devLine = m.localDevicesLine(contentW)
	} else {
		devLine = mutedStyle.Render("Local devices  only for the network this PC is connected to")
	}

	line3Text := fmt.Sprintf("Access points seen: %d", len(n.APs))
	if n.SSID == "" {
		line3Text += "   ·   hidden SSID (name not broadcast)"
	}
	line3 := mutedStyle.Render(truncate(line3Text, contentW))

	body := lipgloss.JoinVertical(lipgloss.Left, head, line2, passLine, clientLine, devLine, line3)
	return boxStyle.Render(body)
}

// passwordLine builds the password line for a network name. Only profiles
// saved on this PC can provide a key.
func (m model) passwordLine(ssid string, contentW int) string {
	if ssid == "" {
		return mutedStyle.Render("Password  not available (hidden network name)")
	}
	prof := m.savedProfileFor(ssid)
	switch {
	case prof == nil:
		return mutedStyle.Render("Password  not saved on this PC")
	case !prof.HasPassword:
		return mutedStyle.Render("Password  not stored (open network)")
	case m.showNetPass:
		return mutedStyle.Render("Password  ") + greenBold.Render(truncate(prof.Password, max(contentW-10, 8)))
	default:
		return mutedStyle.Render("Password  " + strings.Repeat("•", 8) + "   press p to reveal")
	}
}

// clientLine builds the connected-clients line from the access point's BSS
// load data.
func clientLine(ap AccessPoint) string {
	if ap.HasStations {
		return mutedStyle.Render("Connected clients  ") + boldStyle.Render(strconv.Itoa(ap.Stations)) + mutedStyle.Render(" client(s) reported by the access point")
	}
	return mutedStyle.Render("Connected clients  not reported by this access point")
}

// ----- Surrounding tab -----

func (m model) surroundView(b *strings.Builder, width int) {
	l := layoutFor(width)

	if m.err != nil {
		b.WriteString(" " + errBoxStyle.Render("Scan failed: "+truncate(m.err.Error(), max(width-8, 30))) + "\n")
		b.WriteString(" " + mutedStyle.Render("Check that Wi-Fi is on, then press r to scan again.") + "\n")
		return
	}

	entries := m.surroundingEntries()
	savedRows, riskyNets := 0, 0
	for _, e := range entries {
		if e.Saved {
			savedRows++
		}
	}
	for _, n := range m.networks {
		s := strings.ToLower(n.Security)
		if s == "" || strings.Contains(s, "open") || strings.Contains(s, "wep") {
			riskyNets++
		}
	}
	summary := fmt.Sprintf("%d access point(s) from %d network(s) · %d row(s) saved on this PC · %d open or WEP network(s)", len(entries), len(m.networks), savedRows, riskyNets)
	b.WriteString(" " + mutedStyle.Render(summary) + m.scanState() + "\n")
	if m.statusMsg != "" && (m.connecting || time.Since(m.statusMsgAt) < 20*time.Second) {
		b.WriteString(" " + boldStyle.Render(truncate(m.statusMsg, max(width-4, 30))) + "\n")
	}
	b.WriteString("\n")

	sepW := l.rowWidth()
	if sepW > width-2 {
		sepW = width - 2
	}
	if sepW < 20 {
		sepW = 20
	}
	b.WriteString(" " + m.surroundHeader(l) + "\n")
	b.WriteString(" " + mutedStyle.Render(strings.Repeat("─", sepW)) + "\n")

	if len(entries) == 0 {
		b.WriteString("\n " + mutedStyle.Render("No surrounding Wi-Fi access points visible. Press r to scan again.") + "\n")
		return
	}

	cur := clamp(m.surroundCur, 0, len(entries)-1)
	maxRows := max(m.height-19, 2)
	if maxRows > len(entries) {
		maxRows = len(entries)
	}
	start := 0
	if cur >= maxRows {
		start = cur - maxRows + 1
	}
	end := start + maxRows
	if end > len(entries) {
		end = len(entries)
	}
	for i := start; i < end; i++ {
		b.WriteString(" " + m.surroundRow(l, entries[i], i == cur) + "\n")
	}
	if start > 0 || end < len(entries) {
		b.WriteString(" " + mutedStyle.Render(fmt.Sprintf("showing %d–%d of %d", start+1, end, len(entries))) + "\n")
	}
	if m.promptActive {
		b.WriteString("\n " + m.promptBox() + "\n")
	} else {
		b.WriteString("\n " + m.surroundDetailBox(entries, cur) + "\n")
	}
}

func (m model) surroundHeader(l layout) string {
	var b strings.Builder
	b.WriteString(pad("", 1) + " " + pad("SSID", l.ssid) + "  " + pad("SIGNAL", wSignal) + "  " + pad("BAND · CH", wBand))
	if l.showSecurity {
		b.WriteString("  " + pad("SECURITY", wSecurity))
	}
	if l.showBSSID {
		b.WriteString("  " + pad("BSSID", wBSSID))
	}
	if l.showClients {
		b.WriteString("  " + pad("CLIENTS", wClients))
	}
	b.WriteString("  " + pad("STATUS", wTag))
	return headStyle.Render(b.String())
}

func (m model) surroundRow(l layout, e apEntry, selected bool) string {
	name := e.SSID
	if name == "" {
		name = "(hidden)"
	}
	sec := e.Security
	if sec == "" {
		sec = "—"
	}
	sigText := signalBar(e.AP.Signal) + fmt.Sprintf(" %3d%%", clamp(e.AP.Signal, 0, 100))
	tagText := ""
	switch {
	case e.Connected:
		tagText = "CONNECTED"
	case e.Saved:
		tagText = "SAVED"
	}

	var b strings.Builder
	if selected {
		b.WriteString("› " + pad(name, l.ssid) + "  " + pad(sigText, wSignal) + "  " + pad(bandLabel(e.AP), wBand))
		if l.showSecurity {
			b.WriteString("  " + pad(sec, wSecurity))
		}
		if l.showBSSID {
			b.WriteString("  " + pad(e.AP.BSSID, wBSSID))
		}
		if l.showClients {
			b.WriteString("  " + pad(stationsLabel(e.AP), wClients))
		}
		b.WriteString("  " + pad(tagText, wTag))
		plain := b.String()
		if w := lipgloss.Width(plain); w < l.rowWidth() {
			plain += strings.Repeat(" ", l.rowWidth()-w)
		}
		return selStyle.Render(plain)
	}

	sig := signalStyle(e.AP.Signal)
	b.WriteString("  " + nameStyle.Render(pad(name, l.ssid)) + "  ")
	b.WriteString(sig.Render(pad(sigText, wSignal)) + "  ")
	b.WriteString(mutedStyle.Render(pad(bandLabel(e.AP), wBand)))
	if l.showSecurity {
		b.WriteString("  " + textStyle.Render(pad(sec, wSecurity)))
	}
	if l.showBSSID {
		b.WriteString("  " + mutedStyle.Render(pad(e.AP.BSSID, wBSSID)))
	}
	if l.showClients {
		b.WriteString("  " + textStyle.Render(pad(stationsLabel(e.AP), wClients)))
	}
	tagStyle := okTagStyle
	if tagText == "SAVED" {
		tagStyle = lipgloss.NewStyle().Bold(true).Foreground(colAccent)
	}
	b.WriteString("  " + tagStyle.Render(pad(tagText, wTag)))
	return b.String()
}

func (m model) surroundDetailBox(entries []apEntry, cur int) string {
	if len(entries) == 0 || cur < 0 || cur >= len(entries) {
		return ""
	}
	e := entries[cur]
	ap := e.AP
	contentW := m.boxWidth()

	name := e.SSID
	if name == "" {
		name = "(hidden network)"
	}
	sec := e.Security
	if sec == "" {
		sec = "Unknown security"
	}
	if e.Encryption != "" {
		sec += " / " + e.Encryption
	}
	status := ""
	if e.Connected {
		status = "   ● CONNECTED"
	}
	head := boldStyle.Render(truncate(name+"   "+sec+status, contentW))

	metaText := "AP " + ap.BSSID
	if ap.Radio != "" {
		metaText += " · " + ap.Radio
	}
	if bc := bandLabel(ap); bc != "" && bc != "—" {
		metaText += " · " + bc
	}
	sig := signalStyle(ap.Signal).Render("Signal " + signalBar(ap.Signal) + fmt.Sprintf(" %d%%", clamp(ap.Signal, 0, 100)))
	line2 := sig + mutedStyle.Render("  ·  "+truncate(metaText, max(contentW-27, 8)))

	passLine := m.passwordLine(e.SSID, contentW)
	clients := clientLine(ap)

	var devLine string
	if e.Connected {
		devLine = m.localDevicesLine(contentW)
	} else {
		devLine = mutedStyle.Render("Local devices  only for the network this PC is connected to")
	}

	infoText := fmt.Sprintf("Access points with this name: %d", len(m.networks[e.NetIdx].APs))
	if e.Saved {
		infoText += "   ·   saved on this PC"
	}
	if e.SSID == "" {
		infoText += "   ·   hidden SSID"
	}
	infoLine := mutedStyle.Render(truncate(infoText, contentW))

	body := lipgloss.JoinVertical(lipgloss.Left, head, line2, passLine, clients, devLine, infoLine)
	return boxStyle.Render(body)
}

// localDevicesLine summarizes the devices seen on this PC's network segment.
func (m model) localDevicesLine(contentW int) string {
	if m.sweeping {
		return lipgloss.NewStyle().Bold(true).Foreground(colYellow).Render("↻ sweeping your subnet for devices…")
	}
	a := m.audit
	if a == nil || a.LAN.LocalIP == "" {
		return mutedStyle.Render("Local devices  not available yet · press s to sweep")
	}
	if len(a.LAN.Devices) == 0 {
		return mutedStyle.Render("Local devices  none seen yet · press s to sweep your subnet")
	}
	var parts []string
	for i, d := range a.LAN.Devices {
		if i >= 4 {
			parts = append(parts, fmt.Sprintf("+%d more", len(a.LAN.Devices)-4))
			break
		}
		parts = append(parts, d.IP+" "+d.Kind)
	}
	summary := fmt.Sprintf("%d seen: %s  ·  s sweep", len(a.LAN.Devices), strings.Join(parts, " · "))
	return mutedStyle.Render("Local devices  ") + textStyle.Render(truncate(summary, max(contentW-15, 20)))
}

// ----- Saved Wi-Fi tab -----

func (m model) savedView(b *strings.Builder, width int) {
	if m.profErr != nil {
		b.WriteString(" " + errBoxStyle.Render("Saved Wi-Fi scan failed: "+truncate(m.profErr.Error(), max(width-8, 30))) + "\n")
		b.WriteString(" " + mutedStyle.Render("Press r to scan again.") + "\n")
		return
	}

	line := mutedStyle.Render(fmt.Sprintf("%d saved profile(s) on this PC", len(m.profiles)))
	if m.showPass {
		line += "  " + lipgloss.NewStyle().Bold(true).Foreground(colYellow).Render("· PASSWORDS SHOWN")
	} else {
		line += "  " + mutedStyle.Render("· passwords hidden")
	}
	b.WriteString(" " + line + m.scanState() + "\n")
	if m.statusMsg != "" && (m.connecting || time.Since(m.statusMsgAt) < 20*time.Second) {
		b.WriteString(" " + boldStyle.Render(truncate(m.statusMsg, max(width-4, 30))) + "\n")
	}
	b.WriteString("\n")

	sl := savedLayoutFor(width)
	sepW := sl.rowWidth()
	if sepW > width-2 {
		sepW = width - 2
	}
	if sepW < 20 {
		sepW = 20
	}
	b.WriteString(" " + savedHeader(sl) + "\n")
	b.WriteString(" " + mutedStyle.Render(strings.Repeat("─", sepW)) + "\n")

	if len(m.profiles) == 0 {
		b.WriteString("\n " + mutedStyle.Render("No saved Wi-Fi profiles found on this PC. Press r to scan again.") + "\n")
		return
	}

	maxRows := max(m.height-16, 3)
	if maxRows > len(m.profiles) {
		maxRows = len(m.profiles)
	}
	start := 0
	if m.savedCur >= maxRows {
		start = m.savedCur - maxRows + 1
	}
	end := start + maxRows
	if end > len(m.profiles) {
		end = len(m.profiles)
	}
	for i := start; i < end; i++ {
		b.WriteString(" " + m.savedRow(sl, m.profiles[i], i == m.savedCur) + "\n")
	}
	if start > 0 || end < len(m.profiles) {
		b.WriteString(" " + mutedStyle.Render(fmt.Sprintf("showing %d–%d of %d", start+1, end, len(m.profiles))) + "\n")
	}
	b.WriteString("\n " + m.savedDetailBox() + "\n")
}

func savedHeader(l savedLayout) string {
	var b strings.Builder
	b.WriteString(pad("", 1) + " " + pad("SSID", l.ssid) + "  " + pad("SECURITY", wSecurity))
	if l.showCipher {
		b.WriteString("  " + pad("CIPHER", wCipher))
	}
	b.WriteString("  " + pad("PASSWORD", wPass))
	return headStyle.Render(b.String())
}

func (m model) savedRow(l savedLayout, p WiFiProfile, selected bool) string {
	sec := p.Security
	if sec == "" {
		sec = "—"
	}
	cipher := p.Cipher
	if cipher == "" {
		cipher = "—"
	}
	pass := "—"
	if p.HasPassword {
		if m.showPass {
			pass = p.Password
		} else {
			pass = strings.Repeat("•", 8)
		}
	}

	if selected {
		var b strings.Builder
		b.WriteString("› " + pad(p.Name, l.ssid) + "  " + pad(sec, wSecurity))
		if l.showCipher {
			b.WriteString("  " + pad(cipher, wCipher))
		}
		b.WriteString("  " + pad(pass, wPass))
		plain := b.String()
		if w := lipgloss.Width(plain); w < l.rowWidth() {
			plain += strings.Repeat(" ", l.rowWidth()-w)
		}
		return selStyle.Render(plain)
	}

	var b strings.Builder
	b.WriteString("  " + nameStyle.Render(pad(p.Name, l.ssid)) + "  " + textStyle.Render(pad(sec, wSecurity)))
	if l.showCipher {
		b.WriteString("  " + mutedStyle.Render(pad(cipher, wCipher)))
	}
	if p.HasPassword && m.showPass {
		b.WriteString("  " + greenBold.Render(pad(pass, wPass)))
	} else {
		b.WriteString("  " + mutedStyle.Render(pad(pass, wPass)))
	}
	return b.String()
}

func (m model) savedDetailBox() string {
	if len(m.profiles) == 0 || m.savedCur < 0 || m.savedCur >= len(m.profiles) {
		return ""
	}
	p := m.profiles[m.savedCur]
	contentW := m.boxWidth()

	headText := p.Name
	if p.Security != "" {
		headText += "   " + p.Security
	}
	if p.Cipher != "" {
		headText += " / " + p.Cipher
	}
	head := boldStyle.Render(truncate(headText, contentW))

	var line2 string
	switch {
	case !p.HasPassword:
		line2 = mutedStyle.Render("Password: not stored (open network or key not saved)")
	case m.showPass:
		line2 = mutedStyle.Render("Password  ") + greenBold.Render(truncate(p.Password, max(contentW-10, 8)))
	default:
		line2 = mutedStyle.Render("Password  " + strings.Repeat("•", 8) + "   press p to reveal")
	}
	line3 := mutedStyle.Render(truncate("Saved Wi-Fi profile on this computer (read with netsh key=clear)", contentW))
	return boxStyle.Render(lipgloss.JoinVertical(lipgloss.Left, head, line2, line3))
}

// ----- Audit tab -----

func (m model) auditView(b *strings.Builder, width int) {
	lines := m.auditLines(width)
	visible := m.height - 6
	if visible < 5 {
		visible = 5
	}
	maxScroll := max(len(lines)-visible, 0)
	scroll := m.auditScroll
	if scroll > maxScroll {
		scroll = maxScroll
	}
	end := min(scroll+visible, len(lines))
	for _, ln := range lines[scroll:end] {
		b.WriteString(" " + ln + "\n")
	}
	if len(lines) > visible {
		b.WriteString(" " + mutedStyle.Render(fmt.Sprintf("lines %d–%d of %d · ↑/↓ to scroll", scroll+1, end, len(lines))) + "\n")
	}
}

func (m model) auditLines(width int) []string {
	var lines []string
	appendBox := func(boxLines ...string) {
		box := boxStyle.Render(lipgloss.JoinVertical(lipgloss.Left, boxLines...))
		lines = append(lines, strings.Split(box, "\n")...)
	}

	if m.err != nil {
		lines = append(lines, errBoxStyle.Render("Scan failed: "+truncate(m.err.Error(), max(width-8, 30))))
		lines = append(lines, mutedStyle.Render("Check that Wi-Fi is on, then press r to scan again."))
		return lines
	}

	a := m.audit
	if a == nil || !a.Iface.Connected {
		lines = append(lines, mutedStyle.Render("○ Not connected to a Wi-Fi network. Join your Wi-Fi, then the audit can check it."))
		if a != nil {
			n := a.Nearby
			lines = append(lines, "")
			appendBox(
				sectionStyle.Render("NEARBY NETWORKS"),
				textStyle.Render(fmt.Sprintf("Visible %d   ·   Open %d   ·   WEP %d   ·   WPA %d   ·   WPA2 %d   ·   WPA3 %d", n.Total, n.Open, n.WEP, n.WPA, n.WPA2, n.WPA3)),
			)
		}
		if sp := m.speedBoxLines(m.boxWidth()); len(sp) > 0 {
			appendBox(sp...)
		}
		return lines
	}

	contentW := m.boxWidth()

	// Overall rating line.
	lines = append(lines,
		boldStyle.Render("Your Wi-Fi audit")+"   "+mutedStyle.Render("Overall:")+" "+auditRatingStyle(a.Rating).Render(a.Rating)+m.scanState(),
	)
	if m.statusMsg != "" && (m.connecting || time.Since(m.statusMsgAt) < 20*time.Second) {
		lines = append(lines, boldStyle.Render(truncate(m.statusMsg, contentW)))
	}
	if sp := m.speedBoxLines(contentW); len(sp) > 0 {
		appendBox(sp...)
	}

	// Connection and encryption box.
	sec := a.Security
	if sec == "" {
		sec = "Unknown security"
	}
	if a.Cipher != "" {
		sec += " / " + a.Cipher
	}
	connBox := []string{
		sectionStyle.Render("CONNECTION & ENCRYPTION"),
		boldStyle.Render(truncate(a.Iface.SSID+"   "+sec, contentW)),
	}
	sigText := "Signal  " + signalBar(a.Iface.Signal) + fmt.Sprintf(" %d%%", clamp(a.Iface.Signal, 0, 100))
	if a.Iface.Rssi != 0 {
		sigText += fmt.Sprintf("  (%d dBm)", a.Iface.Rssi)
	}
	var meta []string
	if a.Iface.Band != "" {
		meta = append(meta, a.Iface.Band)
	}
	if a.Iface.Channel > 0 {
		meta = append(meta, fmt.Sprintf("ch %d", a.Iface.Channel))
	}
	if a.Iface.Radio != "" {
		meta = append(meta, a.Iface.Radio)
	}
	sigLine := signalStyle(a.Iface.Signal).Render(sigText)
	if len(meta) > 0 {
		sigLine += mutedStyle.Render("  ·  " + truncate(strings.Join(meta, " · "), max(contentW-30, 10)))
	}
	connBox = append(connBox, sigLine)
	if a.APClientsOK {
		connBox = append(connBox, mutedStyle.Render(fmt.Sprintf("Your access point reports %d connected client(s)", a.APClients)))
	}
	appendBox(connBox...)

	// Password strength box.
	pwBox := []string{sectionStyle.Render("PASSWORD STRENGTH  ·  saved profile on this PC")}
	switch {
	case a.PW != nil:
		pw := a.PW
		head := auditRatingStyle(pw.Rating).Render(strings.ToUpper(pw.Rating)) +
			"  " + boldStyle.Render(fmt.Sprintf("%d characters", pw.Length)) +
			mutedStyle.Render(fmt.Sprintf("  ·  about %.0f bits  ·  password stays hidden", pw.Bits))
		noteText := "Good length and character mix."
		if len(pw.Notes) > 0 {
			noteText = strings.Join(pw.Notes, " ")
		}
		bar := signalStyle(pw.Score).Render(signalBar(pw.Score)) + mutedStyle.Render(fmt.Sprintf(" %d/100", pw.Score))
		pwBox = append(pwBox, head, bar+"   "+mutedStyle.Render(truncate(noteText, max(contentW-20, 20))))
	case a.ProfileOK && !a.HasPassword:
		pwBox = append(pwBox, mutedStyle.Render("No password is stored for this profile (open network)."))
	default:
		pwBox = append(pwBox, mutedStyle.Render("No saved profile matches this network, so the password was not checked."))
	}
	appendBox(pwBox...)

	// Nearby networks box.
	n := a.Nearby
	nearBox := []string{
		sectionStyle.Render("NEARBY NETWORKS"),
		textStyle.Render(fmt.Sprintf("Visible %d   ·   Open %d   ·   WEP %d   ·   WPA %d   ·   WPA2 %d   ·   WPA3 %d", n.Total, n.Open, n.WEP, n.WPA, n.WPA2, n.WPA3)),
	}
	if len(n.Risky) > 0 {
		nearBox = append(nearBox, mutedStyle.Render("Risky nearby (not yours): ")+textStyle.Render(truncate(strings.Join(n.Risky, " · "), max(contentW-27, 10))))
	} else {
		nearBox = append(nearBox, mutedStyle.Render("No open or WEP networks visible nearby."))
	}
	appendBox(nearBox...)

	// Channel picker box.
	if len(a.Channels) > 0 {
		chBox := []string{sectionStyle.Render("CHANNEL PICKER  ·  least busy channel for your router")}
		for _, adv := range a.Channels {
			row := boldStyle.Render(pad(adv.Band, 7)) + mutedStyle.Render(" suggested ") + greenBold.Render(fmt.Sprintf("ch %d", adv.Suggested))
			if len(adv.Alternates) > 0 {
				alts := make([]string, 0, len(adv.Alternates))
				for _, c := range adv.Alternates {
					alts = append(alts, strconv.Itoa(c))
				}
				row += mutedStyle.Render("  ·  also OK: ") + textStyle.Render(strings.Join(alts, ", "))
			}
			chBox = append(chBox, row)
			if adv.HasNearby {
				chBox = append(chBox, mutedStyle.Render("   nearby: ")+textStyle.Render(truncate(channelUseText(adv.Used), max(contentW-13, 16))))
			} else {
				chBox = append(chBox, mutedStyle.Render("   no other access points seen on this band"))
			}
		}
		chBox = append(chBox, mutedStyle.Render(truncate("Own access points left out. 2.4 GHz: use 1, 6 or 11. Set in router page (o).", max(contentW-2, 20))))
		appendBox(chBox...)
	}

	// Local devices box.
	devBox := []string{sectionStyle.Render(fmt.Sprintf("DEVICES ON YOUR LOCAL NETWORK  ·  this PC %s/%d", a.LAN.LocalIP, maskPrefix(a.LAN.Mask)))}
	if a.LAN.Gateway != "" {
		devBox = append(devBox, mutedStyle.Render("Gateway: ")+textStyle.Render(a.LAN.Gateway)+mutedStyle.Render("  ·  router admin: ")+textStyle.Render("https://"+a.LAN.Gateway)+mutedStyle.Render("  ·  press o to open"))
	}
	const maxDevs = 4
	for i, d := range a.LAN.Devices {
		if i >= maxDevs {
			break
		}
		style := textStyle
		switch d.Kind {
		case "router":
			style = boldStyle
		case "this PC":
			style = greenBold
		}
		devBox = append(devBox, style.Render(fmt.Sprintf("%-15s  %-17s  %s", d.IP, d.MAC, d.Kind)))
	}
	if len(a.LAN.Devices) > maxDevs {
		devBox = append(devBox, mutedStyle.Render(fmt.Sprintf("… and %d more device(s)", len(a.LAN.Devices)-maxDevs)))
	}
	status := fmt.Sprintf("Devices seen: %d   ·   press s to sweep your subnet for more", len(a.LAN.Devices))
	if m.sweeping {
		status = "↻ sweeping your subnet…"
	}
	devBox = append(devBox, mutedStyle.Render(status))
	appendBox(devBox...)

	// Findings box.
	findBox := []string{sectionStyle.Render("FINDINGS")}
	const maxFindings = 6
	for i, f := range a.Findings {
		if i >= maxFindings {
			break
		}
		findBox = append(findBox, findingTag(f.Level)+" "+textStyle.Render(truncate(f.Text, max(contentW-8, 20))))
	}
	appendBox(findBox...)

	return lines
}

// ----- Router tab -----

const (
	wDevIP   = 15
	wDevBand = 9
	wDevSig  = 9
	wDevRate = 11
	wDevStat = 14
)

func (m model) routerView(b *strings.Builder, width int) {
	if m.promptActive {
		b.WriteString(" " + m.promptBox() + "\n\n")
	}

	gw := m.routerGateway()
	if gw == "" {
		gw = "—"
	}
	state := "not logged in"
	if m.routerLoggedIn {
		state = "logged in as " + m.routerUser
	}
	switch {
	case m.routerLoading:
		state += " · ↻ loading…"
	case !m.routerLast.IsZero():
		state += " · updated " + m.routerLast.Format("15:04:05")
	}
	b.WriteString(" " + mutedStyle.Render(truncate("Router "+gw+" · "+state, max(width-4, 30))) + "\n")
	if m.routerErr != "" {
		b.WriteString(" " + redBold.Render(truncate(m.routerErr, max(width-4, 30))) + "\n")
	}
	b.WriteString("\n")

	if m.routerData.At.IsZero() {
		if m.routerLoading {
			b.WriteString(" " + lipgloss.NewStyle().Bold(true).Foreground(colYellow).Render("↻ reading the router device list and traffic counters…") + "\n")
			return
		}
		b.WriteString(" " + mutedStyle.Render("Log in to your own router to see every device on it, the admin accounts and the traffic for each Wi-Fi band.") + "\n")
		b.WriteString(" " + mutedStyle.Render("Press l to log in. The app uses the same login as the router web page.") + "\n")
		b.WriteString(" " + mutedStyle.Render("PLDT ONT default login: user admin, password 1234. Change it in the router settings.") + "\n")
		b.WriteString(" " + mutedStyle.Render("The login stays in memory only. Press o to open the router page in your browser.") + "\n")
		return
	}

	devs := m.routerData.Devices
	online, unnamed := 0, 0
	for _, d := range devs {
		if d.Online {
			online++
			if d.Name == "" {
				unnamed++
			}
		}
	}
	b.WriteString(" " + mutedStyle.Render(fmt.Sprintf("%d device(s) on the router · %d online · %d unnamed online", len(devs), online, unnamed)) + "\n\n")

	nameW := clamp(width-68, 12, 22)
	rowW := nameW + 66
	sepW := clamp(rowW, 20, max(width-2, 20))
	hdr := pad("", 1) + " " + pad("DEVICE", nameW) + "  " + pad("IP", wDevIP) + "  " + pad("BAND", wDevBand) + "  " + pad("SIGNAL", wDevSig) + "  " + pad("RX/TX", wDevRate) + "  " + pad("STATUS", wDevStat)
	b.WriteString(" " + headStyle.Render(hdr) + "\n")
	b.WriteString(" " + mutedStyle.Render(strings.Repeat("─", sepW)) + "\n")

	if len(devs) == 0 {
		b.WriteString("\n " + mutedStyle.Render("The router reports no devices.") + "\n")
	} else {
		maxRows := max(m.height-38, 3)
		if maxRows > len(devs) {
			maxRows = len(devs)
		}
		scroll := clamp(m.routerScroll, 0, max(len(devs)-maxRows, 0))
		end := scroll + maxRows
		if end > len(devs) {
			end = len(devs)
		}
		for i := scroll; i < end; i++ {
			b.WriteString(" " + routerRow(devs[i], nameW) + "\n")
		}
		if scroll > 0 || end < len(devs) {
			b.WriteString(" " + mutedStyle.Render(fmt.Sprintf("showing %d–%d of %d", scroll+1, end, len(devs))) + "\n")
		}
		b.WriteString(" " + mutedStyle.Render("RX/TX = Wi-Fi rate to and from the router in Mbps") + "\n")
	}

	if unnamed > 0 {
		b.WriteString(" " + lipgloss.NewStyle().Bold(true).Foreground(colYellow).Render(fmt.Sprintf("%d unnamed device(s) are online. If you do not know one, change the Wi-Fi password in the router settings.", unnamed)) + "\n")
	}
	if isDefaultRouterPass(m.routerPass) {
		b.WriteString(" " + lipgloss.NewStyle().Bold(true).Foreground(colYellow).Render("The router uses a default admin password. Change it in the router settings.") + "\n")
	}

	if len(m.routerData.Accounts) > 0 {
		box := []string{sectionStyle.Render("ROUTER ACCOUNTS · web admin login")}
		for _, a := range m.routerData.Accounts {
			note := mutedStyle.Render("password status unknown")
			if a.HasPassFlag {
				if a.DefaultPass {
					note = lipgloss.NewStyle().Bold(true).Foreground(colYellow).Render("default password")
				} else {
					note = greenBold.Render("password changed")
				}
			}
			row := boldStyle.Render(pad(a.Name, 10)) + ",  " + note
			if a.LastAt != "" {
				when := a.LastAt
				if len(when) > 19 {
					when = when[:19]
				}
				from := ""
				if a.LastIP != "" {
					from = " from " + a.LastIP
				}
				if a.SignedIn {
					row += mutedStyle.Render("  ·  ") + greenBold.Render("last login "+when+from)
				} else {
					row += mutedStyle.Render("  ·  last logout " + when + from)
				}
			}
			box = append(box, row)
		}
		box = append(box, mutedStyle.Render(truncate("These are the accounts that can log in to the router web panel. The app checks the default password only for the account that is logged in now.", m.boxWidth())))
		b.WriteString("\n " + boxStyle.Render(lipgloss.JoinVertical(lipgloss.Left, box...)) + "\n")
	}

	if len(m.routerData.Logins) > 0 {
		box := []string{sectionStyle.Render("RECENT ADMIN LOGINS · router user log")}
		for _, ev := range m.routerData.Logins {
			when := ev.Time
			if len(when) > 16 {
				when = when[:16]
			}
			act := mutedStyle.Render(pad("logout", 6))
			if ev.Action == "login" {
				act = greenBold.Render(pad("login", 6))
			}
			user := ev.User
			if user == "" {
				user = "(unknown)"
			}
			from := strings.TrimSpace(ev.Terminal + " " + ev.IP)
			box = append(box, mutedStyle.Render(pad(when, 16))+"  "+act+"  "+textStyle.Render(pad(user, 10))+"  "+mutedStyle.Render(from))
		}
		box = append(box, mutedStyle.Render(truncate("From the router user log. A login shows the account and the device IP that opened the admin page.", m.boxWidth())))
		b.WriteString("\n " + boxStyle.Render(lipgloss.JoinVertical(lipgloss.Left, box...)) + "\n")
	}

	if len(m.routerData.Bands) > 0 {
		box := []string{sectionStyle.Render("WI-FI TRAFFIC · router totals since it last started")}
		for _, band := range m.routerData.Bands {
			row := boldStyle.Render(pad(band.Name, 7)) +
				mutedStyle.Render(" sent ") + textStyle.Render(pad(fmtBytes(band.SentBytes), 9)) +
				mutedStyle.Render(" recv ") + textStyle.Render(pad(fmtBytes(band.RecvBytes), 9)) +
				mutedStyle.Render(" now ") + textStyle.Render(fmt.Sprintf("↓%.2f ↑%.2f Mbps", band.DownMbps, band.UpMbps))
			box = append(box, row)
		}
		box = append(box, mutedStyle.Render(truncate("sent = router to devices (download) · recv = devices to router (upload) · now = live sample over 2 s", m.boxWidth())))
		b.WriteString("\n " + boxStyle.Render(lipgloss.JoinVertical(lipgloss.Left, box...)) + "\n")
	}
}

func routerRow(d RouterDevice, nameW int) string {
	name := d.Name
	unnamed := name == ""
	if unnamed {
		name = "(unnamed)"
	}
	band := d.Band
	if band == "" {
		band = "—"
	}
	sig := "—"
	if d.HasSignal {
		sig = fmt.Sprintf("%d dBm", d.Signal)
	}
	rate := "—"
	if d.HasRates && (d.RxRate > 0 || d.TxRate > 0) {
		rate = fmt.Sprintf("%d/%d", d.RxRate, d.TxRate)
	}
	status := "offline"
	if d.Online {
		status = "online"
		if d.Time != "" {
			status += " " + d.Time
		}
	}

	var b strings.Builder
	b.WriteString("  ")
	if unnamed {
		b.WriteString(lipgloss.NewStyle().Bold(true).Foreground(colYellow).Render(pad(name, nameW)))
	} else {
		b.WriteString(nameStyle.Render(pad(name, nameW)))
	}
	b.WriteString("  " + textStyle.Render(pad(d.IP, wDevIP)))
	b.WriteString("  " + mutedStyle.Render(pad(band, wDevBand)))
	sigStyle := mutedStyle
	if d.HasSignal {
		c := colGreen
		switch {
		case d.Signal < -70:
			c = colRed
		case d.Signal < -60:
			c = colYellow
		}
		sigStyle = lipgloss.NewStyle().Foreground(c)
	}
	b.WriteString("  " + sigStyle.Render(pad(sig, wDevSig)))
	b.WriteString("  " + mutedStyle.Render(pad(rate, wDevRate)))
	statStyle := mutedStyle
	if d.Online {
		statStyle = greenBold
	}
	b.WriteString("  " + statStyle.Render(pad(status, wDevStat)))
	return b.String()
}

func fmtBytes(n uint64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.2f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// isDefaultRouterPass reports whether the login uses a common factory
// password. The password itself is never shown.
func isDefaultRouterPass(pw string) bool {
	switch strings.ToLower(strings.TrimSpace(pw)) {
	case "", "admin", "1234", "12345", "123456", "password", "admin123", "1234567890":
		return true
	}
	return false
}

// ----- shared -----

func (m model) boxWidth() int {
	contentW := 92
	if m.width > 0 && m.width-6 < contentW {
		contentW = m.width - 6
	}
	if contentW < 30 {
		contentW = 30
	}
	return contentW
}

func (m model) helpLine() string {
	if m.promptActive {
		return boldStyle.Render("enter") + mutedStyle.Render(" connect  ·  ") + boldStyle.Render("esc") + mutedStyle.Render(" cancel  ·  ") + boldStyle.Render("backspace") + mutedStyle.Render(" delete")
	}
	var keys []string
	switch m.tab {
	case tabAudit:
		keys = append(keys,
			boldStyle.Render("↑/↓")+mutedStyle.Render(" or ")+boldStyle.Render("j/k")+mutedStyle.Render(" scroll"),
			boldStyle.Render("s")+mutedStyle.Render(" sweep subnet"),
			boldStyle.Render("t")+mutedStyle.Render(" speed test"),
			boldStyle.Render("o")+mutedStyle.Render(" open router"),
		)
	case tabRouter:
		keys = append(keys,
			boldStyle.Render("l")+mutedStyle.Render(" log in"),
			boldStyle.Render("r")+mutedStyle.Render(" or ")+boldStyle.Render("enter")+mutedStyle.Render(" refresh"),
			boldStyle.Render("o")+mutedStyle.Render(" router page"),
			boldStyle.Render("↑/↓")+mutedStyle.Render(" scroll"),
		)
	case tabSurround:
		keys = append(keys,
			boldStyle.Render("↑/↓")+mutedStyle.Render(" or ")+boldStyle.Render("j/k")+mutedStyle.Render(" move"),
			boldStyle.Render("enter")+mutedStyle.Render(" connect"),
			boldStyle.Render("h")+mutedStyle.Render(" hidden network"),
			boldStyle.Render("d")+mutedStyle.Render(" disconnect"),
			boldStyle.Render("p")+mutedStyle.Render(" password"),
			boldStyle.Render("w")+mutedStyle.Render(" share QR"),
		)
		if m.selectedConnected() {
			keys = append(keys, boldStyle.Render("s")+mutedStyle.Render(" sweep devices"))
		}
	case tabSaved:
		keys = append(keys,
			boldStyle.Render("↑/↓")+mutedStyle.Render(" or ")+boldStyle.Render("j/k")+mutedStyle.Render(" move"),
			boldStyle.Render("p")+mutedStyle.Render(" show/hide passwords"),
			boldStyle.Render("w")+mutedStyle.Render(" share QR"),
		)
	default:
		keys = append(keys,
			boldStyle.Render("↑/↓")+mutedStyle.Render(" or ")+boldStyle.Render("j/k")+mutedStyle.Render(" move"),
			boldStyle.Render("p")+mutedStyle.Render(" password"),
			boldStyle.Render("w")+mutedStyle.Render(" share QR"),
		)
		if m.selectedConnected() {
			keys = append(keys, boldStyle.Render("s")+mutedStyle.Render(" sweep devices"))
		}
	}
	keys = append(keys,
		boldStyle.Render("1–5")+mutedStyle.Render(" tab"),
		boldStyle.Render("r")+mutedStyle.Render(" rescan"),
		boldStyle.Render("q")+mutedStyle.Render(" quit"),
		mutedStyle.Render("auto 15s"),
	)
	return strings.Join(keys, mutedStyle.Render("  ·  "))
}

// ---------- connect (Surrounding tab) ----------

func connectSavedCmd(ssid, ifName string) tea.Cmd {
	return func() tea.Msg {
		args := []string{"wlan", "connect", "name=" + ssid, "ssid=" + ssid}
		if ifName != "" {
			args = append(args, "interface="+ifName)
		}
		_, err := runNetsh(args...)
		return connectDoneMsg{ssid: ssid, err: err}
	}
}

func connectNewCmd(ssid, password, security, ifName string) tea.Cmd {
	return func() tea.Msg {
		err := ConnectNewNetwork(ssid, password, security, ifName)
		return connectDoneMsg{ssid: ssid, err: err}
	}
}

func disconnectCmd(ifName string) tea.Cmd {
	return func() tea.Msg {
		args := []string{"wlan", "disconnect"}
		if ifName != "" {
			args = append(args, "interface="+ifName)
		}
		_, err := runNetsh(args...)
		return connectDoneMsg{err: err, disconnected: true}
	}
}

func connectHiddenCmd(ssid, password, ifName string) tea.Cmd {
	return func() tea.Msg {
		err := ConnectHiddenNetwork(ssid, password, ifName)
		return connectDoneMsg{ssid: ssid, err: err}
	}
}

// selectedShareProfile returns the saved profile for the selected row on the
// current tab, or nil when the row has no saved profile on this PC.
func (m model) selectedShareProfile() *WiFiProfile {
	switch m.tab {
	case tabSaved:
		if len(m.profiles) == 0 {
			return nil
		}
		return &m.profiles[clamp(m.savedCur, 0, len(m.profiles)-1)]
	case tabSurround:
		entries := m.surroundingEntries()
		if len(entries) == 0 {
			return nil
		}
		return m.savedProfileFor(entries[clamp(m.surroundCur, 0, len(entries)-1)].SSID)
	default:
		if m.cursor < 0 || m.cursor >= len(m.networks) {
			return nil
		}
		return m.savedProfileFor(m.networks[m.cursor].SSID)
	}
}

// openQRShare builds the Wi-Fi QR code for the selected saved profile.
func (m *model) openQRShare() {
	prof := m.selectedShareProfile()
	if prof == nil {
		m.statusMsg = "QR share needs a Wi-Fi profile saved on this PC."
		m.statusMsgAt = time.Now()
		return
	}
	payload := wifiQRPayload(prof.Name, prof.Password, prof.Security)
	mod, err := qrEncode(payload)
	if err != nil {
		m.statusMsg = "Could not build the QR code: " + err.Error()
		m.statusMsgAt = time.Now()
		return
	}
	m.qrActive = true
	m.qrSSID = prof.Name
	m.qrSec = prof.Security
	m.qrPass = prof.Password
	m.qrHasPass = prof.HasPassword && prof.Password != ""
	m.qrLines = renderQR(mod)
}

func (m model) qrView() string {
	var b strings.Builder
	b.WriteString("\n " + titleStyle.Render("SHARE WI-FI · scan with your phone camera") + "\n\n")
	sec := m.qrSec
	if sec == "" {
		sec = "Unknown security"
	}
	b.WriteString(" " + boldStyle.Render(m.qrSSID) + mutedStyle.Render("  ·  "+sec) + "\n")
	if m.qrHasPass {
		b.WriteString(" " + mutedStyle.Render("Password  ") + greenBold.Render(m.qrPass) + "\n\n")
	} else {
		b.WriteString(" " + mutedStyle.Render("Password  none (open network)") + "\n\n")
	}
	for _, ln := range m.qrLines {
		b.WriteString(" " + ln + "\n")
	}
	b.WriteString("\n " + mutedStyle.Render("Point the phone camera at the code to join this Wi-Fi.") + "\n")
	b.WriteString(" " + mutedStyle.Render("Only share your own Wi-Fi.  Press any key to close.") + "\n")
	return b.String()
}

// beginConnect starts a connection to the selected Surrounding-tab network.
func (m model) beginConnect() (tea.Model, tea.Cmd) {
	entries := m.surroundingEntries()
	if len(entries) == 0 {
		return m, nil
	}
	e := entries[clamp(m.surroundCur, 0, len(entries)-1)]
	if e.SSID == "" {
		m.statusMsg = "Hidden network. Press h to type its name, then connect."
		m.statusMsgAt = time.Now()
		return m, nil
	}
	if e.Connected {
		m.statusMsg = "Already connected to " + e.SSID + "."
		m.statusMsgAt = time.Now()
		return m, nil
	}
	if m.savedProfileFor(e.SSID) != nil {
		m.connecting = true
		m.statusMsg = "Connecting to " + e.SSID + " (saved profile)…"
		m.statusMsgAt = time.Now()
		return m, connectSavedCmd(e.SSID, m.iface.Name)
	}
	sec := strings.ToLower(e.Security)
	switch {
	case sec == "" || strings.Contains(sec, "open"):
		m.connecting = true
		m.statusMsg = "Connecting to open network " + e.SSID + "…"
		m.statusMsgAt = time.Now()
		return m, connectNewCmd(e.SSID, "", e.Security, m.iface.Name)
	case strings.Contains(sec, "wep"), strings.Contains(sec, "enterprise"):
		m.statusMsg = "The prototype connects only to Open and WPA/WPA2/WPA3-Personal networks."
		m.statusMsgAt = time.Now()
		return m, nil
	}
	m.promptActive = true
	m.promptSSID = e.SSID
	m.promptSec = e.Security
	m.promptInput = ""
	m.promptErr = ""
	return m, nil
}

// handlePromptKey handles keys while a password or hidden-network prompt is open.
func (m model) handlePromptKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "esc":
		m.promptActive = false
		m.promptMode = promptPassword
		m.promptInput = ""
		m.promptErr = ""
	case "enter":
		switch m.promptMode {
		case promptHiddenSSID:
			if strings.TrimSpace(m.promptInput) == "" {
				m.promptErr = "Type the hidden network name."
				return m, nil
			}
			if len([]rune(m.promptInput)) > 32 {
				m.promptErr = "Network names have at most 32 characters."
				return m, nil
			}
			m.promptSSID = m.promptInput
			m.promptMode = promptHiddenPass
			m.promptInput = ""
			m.promptErr = ""
			return m, nil
		case promptRouterUser:
			u := strings.TrimSpace(m.promptInput)
			if u == "" {
				m.promptErr = "Type the router admin username."
				return m, nil
			}
			m.routerUser = u
			m.promptMode = promptRouterPass
			m.promptInput = ""
			m.promptErr = ""
			return m, nil
		case promptRouterPass:
			if m.promptInput == "" {
				m.promptErr = "Type the router admin password."
				return m, nil
			}
			m.routerPass = m.promptInput
			m.promptActive = false
			m.promptMode = promptPassword
			m.promptInput = ""
			m.promptErr = ""
			cmd := m.startRouterFetch()
			return m, cmd
		case promptHiddenPass:
			pw := m.promptInput
			if pw != "" && len([]rune(pw)) < 8 {
				m.promptErr = "Use at least 8 characters, or leave it empty for an open network."
				return m, nil
			}
			ssid := m.promptSSID
			m.promptActive = false
			m.promptMode = promptPassword
			m.promptInput = ""
			m.promptErr = ""
			m.connecting = true
			m.statusMsg = "Connecting to hidden network " + ssid + "…"
			m.statusMsgAt = time.Now()
			return m, connectHiddenCmd(ssid, pw, m.iface.Name)
		}
		if len([]rune(m.promptInput)) < 8 {
			m.promptErr = "Password must be at least 8 characters."
			return m, nil
		}
		ssid, sec, pw := m.promptSSID, m.promptSec, m.promptInput
		m.promptActive = false
		m.promptInput = ""
		m.promptErr = ""
		m.connecting = true
		m.statusMsg = "Connecting to " + ssid + "…"
		m.statusMsgAt = time.Now()
		return m, connectNewCmd(ssid, pw, sec, m.iface.Name)
	case "backspace", "ctrl+h":
		r := []rune(m.promptInput)
		if len(r) > 0 {
			m.promptInput = string(r[:len(r)-1])
		}
	case " ":
		m.promptInput += " "
		m.promptErr = ""
	default:
		if msg.Type == tea.KeyRunes {
			m.promptInput += string(msg.Runes)
			m.promptErr = ""
		}
	}
	return m, nil
}

func (m model) promptBox() string {
	contentW := m.boxWidth()
	var lines []string
	switch m.promptMode {
	case promptRouterUser:
		gw := m.routerGateway()
		if gw == "" {
			gw = "router"
		}
		lines = append(lines, boldStyle.Render(truncate("Router admin login   (https://"+gw+")", contentW)))
		lines = append(lines, mutedStyle.Render("Username  ")+greenBold.Render(m.promptInput)+mutedStyle.Render("▏"))
		if m.promptErr != "" {
			lines = append(lines, redBold.Render(truncate(m.promptErr, contentW)))
		}
		lines = append(lines, mutedStyle.Render("Enter next · Esc cancel · Backspace delete"))
		lines = append(lines, mutedStyle.Render(truncate("PLDT ONT: user admin. The default password is 1234. Only log in to your own router.", contentW)))
	case promptRouterPass:
		lines = append(lines, boldStyle.Render(truncate("Router admin login   user: "+m.routerUser, contentW)))
		masked := strings.Repeat("•", len([]rune(m.promptInput)))
		lines = append(lines, mutedStyle.Render("Password  ")+greenBold.Render(masked)+mutedStyle.Render("▏"))
		if m.promptErr != "" {
			lines = append(lines, redBold.Render(truncate(m.promptErr, contentW)))
		}
		lines = append(lines, mutedStyle.Render("Enter log in · Esc cancel · Backspace delete · only for your own router"))
		lines = append(lines, mutedStyle.Render(truncate("PLDT ONT: the default password is 1234. Change it after you log in.", contentW)))
	case promptHiddenSSID:
		lines = append(lines, boldStyle.Render(truncate("Connect to a hidden network   (name not broadcast)", contentW)))
		lines = append(lines, mutedStyle.Render("Network name  ")+greenBold.Render(m.promptInput)+mutedStyle.Render("▏"))
		if m.promptErr != "" {
			lines = append(lines, redBold.Render(truncate(m.promptErr, contentW)))
		}
		lines = append(lines, mutedStyle.Render("Enter next · Esc cancel · Backspace delete"))
	case promptHiddenPass:
		lines = append(lines, boldStyle.Render(truncate("Hidden network "+m.promptSSID, contentW)))
		masked := strings.Repeat("•", len([]rune(m.promptInput)))
		lines = append(lines, mutedStyle.Render("Password  ")+greenBold.Render(masked)+mutedStyle.Render("▏")+mutedStyle.Render("  (leave empty for an open network)"))
		if m.promptErr != "" {
			lines = append(lines, redBold.Render(truncate(m.promptErr, contentW)))
		}
		lines = append(lines, mutedStyle.Render("Enter connect · Esc cancel · Backspace delete"))
	default:
		head := boldStyle.Render(truncate("Connect to "+m.promptSSID+"   ("+m.promptSec+")", contentW))
		masked := strings.Repeat("•", len([]rune(m.promptInput)))
		line2 := mutedStyle.Render("Password  ") + greenBold.Render(masked) + mutedStyle.Render("▏")
		lines = append(lines, head, line2)
		if m.promptErr != "" {
			lines = append(lines, redBold.Render(truncate(m.promptErr, contentW)))
		}
		lines = append(lines, mutedStyle.Render("Enter connect · Esc cancel · Backspace delete"))
	}
	return boxStyle.Render(lipgloss.JoinVertical(lipgloss.Left, lines...))
}

// ---------- helpers ----------

func signalBar(pct int) string {
	const cells = 10
	filled := (clamp(pct, 0, 100)*cells + 50) / 100
	return strings.Repeat("█", filled) + strings.Repeat("░", cells-filled)
}

func bandLabel(ap AccessPoint) string {
	switch {
	case ap.Band != "" && ap.Channel > 0:
		return fmt.Sprintf("%s · %d", ap.Band, ap.Channel)
	case ap.Band != "":
		return ap.Band
	case ap.Channel > 0:
		return fmt.Sprintf("ch %d", ap.Channel)
	default:
		return "—"
	}
}

func securityLabel(n Network) string {
	if n.Security == "" {
		return "—"
	}
	return n.Security
}

func stationsLabel(ap AccessPoint) string {
	if !ap.HasStations {
		return "—"
	}
	return strconv.Itoa(ap.Stations)
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// truncate shortens s to w terminal cells and adds "…" when it is cut.
func truncate(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= w {
		return s
	}
	if w == 1 {
		return "…"
	}
	r := []rune(s)
	for len(r) > 0 && lipgloss.Width(string(r))+1 > w {
		r = r[:len(r)-1]
	}
	return string(r) + "…"
}

// pad makes s exactly w terminal cells wide (truncating when needed).
func pad(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = truncate(s, w)
	if d := w - lipgloss.Width(s); d > 0 {
		s += strings.Repeat(" ", d)
	}
	return s
}

// ---------- entry point ----------

func main() {
	once := flag.Bool("once", false, "print one scan (networks, saved profiles, audit) as text and exit; passwords stay masked")
	flag.Parse()

	if *once {
		runOnce()
		return
	}

	p := tea.NewProgram(newModel(), tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "free_wifi_prototype error:", err)
		os.Exit(1)
	}
}

// runOnce prints one scan as plain text. Passwords are never printed here;
// only their length and a short hash are shown so the parser can be checked.
func runOnce() {
	nets, iface, err := ScanWiFi()
	if err != nil {
		fmt.Fprintln(os.Stderr, "network scan failed:", err)
	} else {
		if iface.Connected {
			fmt.Printf("Connected: %s  %d%% (%d dBm)  %s ch %d  %s\n", iface.SSID, iface.Signal, iface.Rssi, iface.Band, iface.Channel, iface.Security)
		} else {
			fmt.Println("Not connected")
		}
		for _, n := range nets {
			ap := n.BestAP()
			name := n.SSID
			if name == "" {
				name = "(hidden)"
			}
			tag := ""
			if n.Connected {
				tag = "  [CONNECTED]"
			}
			fmt.Printf("%-26s %3d%%  %-10s  %-16s  %s  clients=%-3s%s\n",
				name, ap.Signal, bandLabel(ap), n.Security, ap.BSSID, stationsLabel(ap), tag)
		}

		fmt.Println()
		apCount := 0
		for _, n := range nets {
			apCount += len(n.APs)
		}
		fmt.Printf("Surrounding access points: %d (from %d network(s))\n", apCount, len(nets))
		for _, n := range nets {
			name := n.SSID
			if name == "" {
				name = "(hidden)"
			}
			for _, ap := range n.APs {
				fmt.Printf("  %-26s %3d%%  %-10s  %-16s  %s  clients=%-3s\n",
					name, ap.Signal, bandLabel(ap), n.Security, ap.BSSID, stationsLabel(ap))
			}
		}
	}

	fmt.Println()
	profiles, perr := ScanProfiles()
	if perr != nil {
		fmt.Fprintln(os.Stderr, "saved profile scan failed:", perr)
		os.Exit(1)
	}
	fmt.Printf("Saved Wi-Fi profiles on this PC: %d (passwords masked; shown only in the app with p)\n", len(profiles))
	for _, p := range profiles {
		pass := "(none)"
		if p.HasPassword {
			sum := sha256.Sum256([]byte(p.Password))
			pass = fmt.Sprintf("set len=%d sha256=%s…", len(p.Password), hex.EncodeToString(sum[:])[:8])
		}
		fmt.Printf("%-30s %-16s %-8s %s\n", p.Name, p.Security, p.Cipher, pass)
	}

	fmt.Println()
	audit := buildAudit(nets, iface, profiles)
	if audit != nil {
		fmt.Printf("Audit overall: %s\n", audit.Rating)
		for _, f := range audit.Findings {
			fmt.Printf("[%s] %s\n", f.Level, f.Text)
		}
		if audit.PW != nil {
			fmt.Printf("Password strength: %s  len=%d  bits=%.0f  score=%d\n", audit.PW.Rating, audit.PW.Length, audit.PW.Bits, audit.PW.Score)
		}
		if audit.LAN.LocalIP != "" {
			fmt.Printf("LAN: %s/%d  gateway=%s  devices=%d\n", audit.LAN.LocalIP, maskPrefix(audit.LAN.Mask), audit.LAN.Gateway, len(audit.LAN.Devices))
			for _, d := range audit.LAN.Devices {
				fmt.Printf("  %-15s  %-17s  %s\n", d.IP, d.MAC, d.Kind)
			}
		}
		for _, adv := range audit.Channels {
			fmt.Printf("Channel picker: %s  suggested=%d", adv.Band, adv.Suggested)
			if len(adv.Alternates) > 0 {
				fmt.Printf("  alsoOK=%v", adv.Alternates)
			}
			if adv.HasNearby {
				fmt.Printf("  nearby: %s", channelUseText(adv.Used))
			} else {
				fmt.Printf("  nearby: none")
			}
			fmt.Println()
		}
	}
}
