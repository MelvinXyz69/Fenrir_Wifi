package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const (
	speedDownURL   = "https://speed.cloudflare.com/__down?bytes=%d"
	speedUpURL     = "https://speed.cloudflare.com/__up"
	speedDownBytes = 10_000_000 // 10 MB download block
	speedUpBytes   = 5_000_000  // 5 MB upload block
	speedPings     = 5
	speedTimeout   = 35 * time.Second
)

// SpeedResult holds the result of one internet speed test.
type SpeedResult struct {
	LatencyMs    float64
	JitterMs     float64
	DownloadMbps float64
	UploadMbps   float64
	Tested       time.Time
	Err          string
}

// SpeedProgress is one live update sent while a speed test runs.
type SpeedProgress struct {
	Stage string // "latency", "download" or "upload"
	Mbps  float64
	Pct   int
}

type speedProgressMsg struct {
	stage string
	mbps  float64
	pct   int
}

type speedDoneMsg struct {
	res *SpeedResult
}

// startSpeedTest runs the test in the background and sends progress and the
// final result through the returned channel.
func startSpeedTest() (chan tea.Msg, tea.Cmd) {
	ch := make(chan tea.Msg, 64)
	go func() {
		res := RunSpeedTest(func(p SpeedProgress) {
			ch <- speedProgressMsg{stage: p.Stage, mbps: p.Mbps, pct: p.Pct}
		})
		ch <- speedDoneMsg{res: &res}
		close(ch)
	}()
	return ch, waitSpeedCmd(ch)
}

func waitSpeedCmd(ch chan tea.Msg) tea.Cmd {
	return func() tea.Msg {
		msg, ok := <-ch
		if !ok {
			return nil
		}
		return msg
	}
}

// RunSpeedTest measures ping, download speed and upload speed with the
// Cloudflare speed test endpoints. It uses about 15 MB of data.
func RunSpeedTest(onProgress func(SpeedProgress)) SpeedResult {
	res := SpeedResult{Tested: time.Now()}
	report := func(stage string, mbps float64, pct int) {
		if onProgress != nil {
			onProgress(SpeedProgress{Stage: stage, Mbps: mbps, Pct: pct})
		}
	}
	client := &http.Client{Transport: &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DisableCompression:  true,
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 10 * time.Second,
	}}

	// 1. Ping: tiny requests to the same server. The first one opens the
	// connection, so its time is left out.
	report("latency", 0, 0)
	_, _ = speedPing(client)
	pings := make([]float64, 0, speedPings)
	for i := 0; i < speedPings; i++ {
		ms, err := speedPing(client)
		if err != nil {
			res.Err = "ping: " + shortNetErr(err)
			return res
		}
		pings = append(pings, ms)
	}
	var sum float64
	for _, p := range pings {
		sum += p
	}
	res.LatencyMs = round1(sum / float64(len(pings)))
	var jitter float64
	for i := 1; i < len(pings); i++ {
		jitter += math.Abs(pings[i] - pings[i-1])
	}
	if len(pings) > 1 {
		jitter /= float64(len(pings) - 1)
	}
	res.JitterMs = round1(jitter)

	// 2. Download: fetch one fixed block and time it.
	report("download", 0, 0)
	{
		ctx, cancel := context.WithTimeout(context.Background(), speedTimeout)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf(speedDownURL, speedDownBytes), nil)
		if err != nil {
			cancel()
			res.Err = "download: " + err.Error()
			return res
		}
		req.Header.Set("Accept-Encoding", "identity")
		start := time.Now()
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			res.Err = "download: " + shortNetErr(err)
			return res
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			cancel()
			res.Err = "download: server returned " + resp.Status
			return res
		}
		body := &countReader{r: resp.Body}
		stop := make(chan struct{})
		go func() {
			t := time.NewTicker(200 * time.Millisecond)
			defer t.Stop()
			for {
				select {
				case <-stop:
					return
				case <-t.C:
					el := time.Since(start).Seconds()
					if el <= 0 {
						continue
					}
					n := body.count.Load()
					report("download", mbpsOf(float64(n), el), pctOf(n, speedDownBytes))
				}
			}
		}()
		_, copyErr := io.Copy(io.Discard, body)
		el := time.Since(start).Seconds()
		close(stop)
		resp.Body.Close()
		cancel()
		if copyErr != nil {
			res.Err = "download: " + shortNetErr(copyErr)
			return res
		}
		res.DownloadMbps = round1(mbpsOf(float64(body.count.Load()), math.Max(el, 0.001)))
	}

	// 3. Upload: send one fixed block and time it.
	report("upload", 0, 0)
	{
		ctx, cancel := context.WithTimeout(context.Background(), speedTimeout)
		body := &sendReader{remaining: speedUpBytes}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, speedUpURL, body)
		if err != nil {
			cancel()
			res.Err = "upload: " + err.Error()
			return res
		}
		req.ContentLength = speedUpBytes
		req.Header.Set("Content-Type", "application/octet-stream")
		start := time.Now()
		stop := make(chan struct{})
		go func() {
			t := time.NewTicker(200 * time.Millisecond)
			defer t.Stop()
			for {
				select {
				case <-stop:
					return
				case <-t.C:
					el := time.Since(start).Seconds()
					if el <= 0 {
						continue
					}
					n := body.sent.Load()
					report("upload", mbpsOf(float64(n), el), pctOf(n, speedUpBytes))
				}
			}
		}()
		resp, err := client.Do(req)
		el := time.Since(start).Seconds()
		close(stop)
		if err != nil {
			cancel()
			res.Err = "upload: " + shortNetErr(err)
			return res
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		cancel()
		if resp.StatusCode != http.StatusOK {
			res.Err = "upload: server returned " + resp.Status
			return res
		}
		res.UploadMbps = round1(mbpsOf(speedUpBytes, math.Max(el, 0.001)))
	}
	return res
}

// speedPing sends one empty request and returns the round trip in ms.
func speedPing(client *http.Client) (float64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf(speedDownURL, 0), nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("server returned %s", resp.Status)
	}
	return float64(time.Since(start).Microseconds()) / 1000, nil
}

// countReader counts the bytes read from a download body.
type countReader struct {
	r     io.Reader
	count atomic.Int64
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.count.Add(int64(n))
	return n, err
}

// sendReader produces bytes for the upload body and counts what it gave.
type sendReader struct {
	remaining int64
	sent      atomic.Int64
}

func (s *sendReader) Read(p []byte) (int, error) {
	if s.remaining <= 0 {
		return 0, io.EOF
	}
	n := len(p)
	if int64(n) > s.remaining {
		n = int(s.remaining)
	}
	for i := 0; i < n; i++ {
		p[i] = byte(i*31 + 7)
	}
	s.remaining -= int64(n)
	s.sent.Add(int64(n))
	return n, nil
}

func mbpsOf(bytes float64, seconds float64) float64 {
	return bytes * 8 / seconds / 1_000_000
}

func pctOf(done int64, total int64) int {
	if total <= 0 {
		return 0
	}
	return clamp(int(done*100/total), 0, 100)
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

func shortNetErr(err error) string {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "timed out"
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "timed out"
	}
	return err.Error()
}

// speedVerdict turns the download speed into a short label and advice.
func speedVerdict(mbps float64) (label, note string) {
	switch {
	case mbps >= 100:
		return "FAST", "Smooth 4K streaming, big downloads and many devices."
	case mbps >= 50:
		return "FAST", "Smooth 4K streaming on a few devices."
	case mbps >= 25:
		return "GOOD", "HD streaming and normal work are fine."
	case mbps >= 10:
		return "OK", "Good for web use and one HD stream."
	default:
		return "SLOW", "Pages may load slowly and video may buffer."
	}
}

func speedRatingStyle(label string) lipgloss.Style {
	c := colRed
	switch label {
	case "FAST", "GOOD":
		c = colGreen
	case "OK":
		c = colYellow
	}
	return lipgloss.NewStyle().Bold(true).Foreground(c)
}

func speedMeterStyle(mbps float64) lipgloss.Style {
	c := colRed
	switch {
	case mbps >= 50:
		c = colGreen
	case mbps >= 20:
		c = colYellow
	}
	return lipgloss.NewStyle().Bold(true).Foreground(c)
}

// speedBoxLines returns the lines of the internet speed test box, or nil when
// no test has run yet.
func (m model) speedBoxLines(contentW int) []string {
	if m.speedRunning {
		stage := m.speedStage
		if stage == "" || stage == "latency" {
			stage = "ping"
		}
		head := sectionStyle.Render("INTERNET SPEED  ·  running")
		row := boldStyle.Render("↻ testing " + stage + "…")
		if stage != "ping" {
			row += "  " + greenBold.Render(fmt.Sprintf("%.1f Mbps", m.speedLive)) +
				"  " + lipgloss.NewStyle().Bold(true).Foreground(colAccent).Render(signalBar(m.speedPct)) +
				mutedStyle.Render(fmt.Sprintf(" %d%%", m.speedPct))
		}
		hint := "Tests ping, download (10 MB) and upload (5 MB) through speed.cloudflare.com."
		return []string{head, row, mutedStyle.Render(truncate(hint, max(contentW-2, 20)))}
	}
	r := m.speed
	if r == nil {
		return nil
	}
	h := []string{sectionStyle.Render("INTERNET SPEED  ·  tested " + r.Tested.Format("15:04") + "  ·  speed.cloudflare.com")}
	if r.LatencyMs > 0 {
		h = append(h, mutedStyle.Render("Ping     ")+boldStyle.Render(fmt.Sprintf("%.0f ms", r.LatencyMs))+
			mutedStyle.Render("   ·   jitter ")+textStyle.Render(fmt.Sprintf("%.0f ms", r.JitterMs)))
	}
	if r.DownloadMbps > 0 {
		pct := clamp(int(r.DownloadMbps+0.5), 0, 100)
		h = append(h, mutedStyle.Render("Download ")+greenBold.Render(fmt.Sprintf("%.1f Mbps", r.DownloadMbps))+
			mutedStyle.Render("   ")+speedMeterStyle(r.DownloadMbps).Render(signalBar(pct)))
	}
	if r.UploadMbps > 0 {
		pct := clamp(int(r.UploadMbps+0.5), 0, 100)
		h = append(h, mutedStyle.Render("Upload   ")+boldStyle.Render(fmt.Sprintf("%.1f Mbps", r.UploadMbps))+
			mutedStyle.Render("   ")+speedMeterStyle(r.UploadMbps).Render(signalBar(pct)))
	}
	if r.DownloadMbps > 0 {
		label, note := speedVerdict(r.DownloadMbps)
		h = append(h, speedRatingStyle(label).Render(label)+"  "+textStyle.Render(truncate(note, max(contentW-12, 20))))
	}
	if r.Err != "" {
		h = append(h, redBold.Render(truncate("Test failed: "+r.Err, max(contentW-2, 20))))
	}
	h = append(h, mutedStyle.Render("Speed bars are full at 100 Mbps. Press t to test again."))
	return h
}
