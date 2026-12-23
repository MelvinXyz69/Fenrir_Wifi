package main

import (
	"fmt"
	"sort"
	"strings"
)

// bandAP is one nearby access point used for channel planning.
type bandAP struct {
	SSID    string
	Channel int
	Signal  int
}

// ChannelUse is how much nearby traffic sits on one channel.
type ChannelUse struct {
	Channel   int
	Score     int
	TopName   string
	TopSignal int
	Count     int
}

// ChannelAdvice is the channel suggestion for one radio band.
type ChannelAdvice struct {
	Band       string
	Suggested  int
	Alternates []int
	HasNearby  bool
	Used       []ChannelUse // busiest nearby channels first
}

var candidates24 = []int{1, 6, 11}
var candidates5 = []int{36, 40, 44, 48, 149, 153, 157, 161, 165}

// channelAdvice looks at nearby access points and picks the least busy
// channel for a router on 2.4 GHz and on 5 GHz. This PC's own access points
// are left out, because their signal is not interference for a channel change.
func channelAdvice(nets []Network, iface InterfaceInfo) []ChannelAdvice {
	var aps24, aps5 []bandAP
	for _, n := range nets {
		name := n.SSID
		if name == "" {
			name = "(hidden)"
		}
		for _, ap := range n.APs {
			if ap.Channel <= 0 {
				continue
			}
			if iface.BSSID != "" && strings.EqualFold(ap.BSSID, iface.BSSID) {
				continue
			}
			if iface.Connected && n.SSID != "" && strings.EqualFold(n.SSID, iface.SSID) {
				continue
			}
			band := ap.Band
			if band == "" {
				band = bandFromChannel(ap.Channel)
			}
			entry := bandAP{SSID: name, Channel: ap.Channel, Signal: clamp(ap.Signal, 1, 100)}
			switch {
			case strings.HasPrefix(band, "2.4"):
				aps24 = append(aps24, entry)
			case strings.HasPrefix(band, "5"):
				aps5 = append(aps5, entry)
			}
		}
	}
	return []ChannelAdvice{advice24(aps24), advice5(aps5)}
}

// advice24 scores only the three non-overlapping channels 1, 6 and 11.
// A router on channel c overlaps every access point within 4 channels.
func advice24(aps []bandAP) ChannelAdvice {
	a := ChannelAdvice{Band: "2.4 GHz", Suggested: 6, Alternates: []int{1, 11}}
	if len(aps) == 0 {
		return a
	}
	a.HasNearby = true
	scores := map[int]int{}
	for _, c := range candidates24 {
		for _, ap := range aps {
			if absInt(ap.Channel-c) <= 4 {
				scores[c] += ap.Signal
			}
		}
	}
	best := sortedByScore(candidates24, scores)
	a.Suggested = best[0]
	a.Alternates = best[1:]
	a.Used = channelUses(aps)
	return a
}

// advice5 scores standard 5 GHz channels. An 80 MHz wide channel uses a block
// of four channels, so access points in the same block add to one score.
func advice5(aps []bandAP) ChannelAdvice {
	a := ChannelAdvice{Band: "5 GHz", Suggested: 36, Alternates: []int{40, 44}}
	if len(aps) == 0 {
		return a
	}
	a.HasNearby = true
	scores := map[int]int{}
	for _, c := range candidates5 {
		g := channelBlock(c)
		for _, ap := range aps {
			if channelBlock(ap.Channel) == g {
				scores[c] += ap.Signal
			}
		}
	}
	best := sortedByScore(candidates5, scores)
	a.Suggested = best[0]
	if len(best) > 3 {
		a.Alternates = best[1:3]
	} else {
		a.Alternates = best[1:]
	}
	a.Used = channelUses(aps)
	return a
}

// sortedByScore orders channels from the least busy to the busiest. Equal
// scores keep the lower channel first.
func sortedByScore(cands []int, scores map[int]int) []int {
	out := append([]int(nil), cands...)
	sort.SliceStable(out, func(i, j int) bool { return scores[out[i]] < scores[out[j]] })
	return out
}

// channelBlock groups 5 GHz channels that share one 80 MHz wide channel.
func channelBlock(ch int) int {
	if ch < 36 {
		return 0
	}
	return (ch - 36) / 4
}

// channelUses groups nearby access points by their channel, busiest first.
func channelUses(aps []bandAP) []ChannelUse {
	type acc struct {
		score, count, topSignal int
		topName                 string
	}
	byCh := map[int]*acc{}
	for _, ap := range aps {
		ac := byCh[ap.Channel]
		if ac == nil {
			ac = &acc{}
			byCh[ap.Channel] = ac
		}
		ac.score += ap.Signal
		ac.count++
		if ap.Signal > ac.topSignal {
			ac.topSignal = ap.Signal
			ac.topName = ap.SSID
		}
	}
	used := make([]ChannelUse, 0, len(byCh))
	for ch, ac := range byCh {
		used = append(used, ChannelUse{Channel: ch, Score: ac.score, TopName: ac.topName, TopSignal: ac.topSignal, Count: ac.count})
	}
	sort.Slice(used, func(i, j int) bool {
		if used[i].Score != used[j].Score {
			return used[i].Score > used[j].Score
		}
		return used[i].Channel < used[j].Channel
	})
	return used
}

// channelUseText is a short list of the busiest channels nearby.
func channelUseText(used []ChannelUse) string {
	if len(used) == 0 {
		return "none"
	}
	const show = 2
	var parts []string
	for i, u := range used {
		if i >= show {
			parts = append(parts, fmt.Sprintf("+%d more", len(used)-show))
			break
		}
		s := fmt.Sprintf("ch %d (%s %d%%)", u.Channel, u.TopName, u.TopSignal)
		if u.Count > 1 {
			s += fmt.Sprintf(" +%d", u.Count-1)
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, ", ")
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
