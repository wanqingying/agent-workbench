package main

import (
	"context"
	"fmt"
	"golang.org/x/sys/windows"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"time"
)

type session struct {
	policy
	g                            group
	hosts                        []string
	ids                          map[string]bool
	bytes, sampled, slot, urgent int64
	loaded                       bool
}

func (s *session) observe(c controller, d store, t int64) {
	var data struct {
		DownloadTotal, UploadTotal int64
		Connections                []struct {
			ID       string
			Chains   []string
			Metadata struct {
				Host, Network   string
				DestinationPort any
			}
		}
	}
	c.get("/connections", &data)
	ids := map[string]bool{}
	hits := map[string]int64{}
	for _, v := range data.Connections {
		m := v.Metadata
		h := strings.ToLower(m.Host)
		if m.Network != "tcp" || fmt.Sprint(m.DestinationPort) != "443" || !slices.Contains(v.Chains, custom) || slices.Contains(v.Chains, "DIRECT") || !allowed(h) {
			continue
		}
		ids[v.ID] = true
		inc := int64(0)
		if !s.ids[v.ID] {
			inc = 1
		}
		hits[h] += inc
	}
	for h, n := range hits {
		d.query(`INSERT INTO visits VALUES(?,?,?,?) ON CONFLICT(sub,bucket,host) DO UPDATE SET hits=hits+excluded.hits`, s.g.Sub, t/(5*minute), h, n)
	}
	bytes := data.DownloadTotal + data.UploadTotal
	s.loaded = s.sampled > 0 && bytes-s.bytes > 2097152*(t-s.sampled)/1000
	s.bytes = bytes
	s.ids = ids
	s.sampled = t
}
func (s *session) scope(t int64, alarm bool) int {
	slot := t / (5 * minute)
	switch {
	case s.slot == 0 || slot/24 > s.slot/24:
		return len(s.g.Nodes)
	case alarm && t-s.urgent >= 2*minute:
		return -1
	case slot/6 > s.slot/6:
		return 6
	case slot > s.slot:
		return 3
	}
	return 0
}
func (s *session) round(c controller, d store, size int, pause func(time.Duration)) bool {
	t := now()
	g := s.g
	urgent := size < 0
	if urgent {
		size = 2
		s.urgent = t
	} else {
		slot := t / (5 * minute)
		if s.slot == 0 || slot/24 > s.slot/24 {
			s.hosts = d.targets(g.Sub, t)
			s.leader = ""
		}
		s.slot = slot
	}
	ranked, _ := d.rank(g, s.hosts, t)
	nodes := s.candidates(g.Current, ranked, size, t)
	failed := map[string]int{}
	for _, node := range nodes {
		failed[node] = 0
	}
	for _, node := range nodes {
		var rows []sample
		for _, host := range s.hosts {
			start := time.Now()
			if start.UnixMilli()-s.sampled >= 30000 {
				if !same(c.live(), g) {
					return false
				}
				s.observe(c, d, start.UnixMilli())
			}
			ms := c.probe(node, host)
			rows = append(rows, sample{node, host, start.UnixMilli(), ms})
			if ms == 0 {
				failed[node]++
			}
			wait := max(0, time.Duration(500+rand.IntN(501))*time.Millisecond-time.Since(start))
			if s.loaded {
				wait += 1500 * time.Millisecond
			}
			pause(wait)
		}
		d.save(g.Sub, rows)
	}
	if !same(c.live(), g) {
		return false
	}
	ranked, scores := d.rank(g, s.hosts, now())
	next := s.decide(g.Current, ranked, scores, failed, now(), urgent)
	if next != "" {
		c.selectNode(g, next)
		s.switched = now()
		s.leader = ""
		s.g.Current = next
		reason := "score"
		if failed[g.Current] >= 2 {
			s.cool[g.Current] = s.switched + 15*minute
			reason = "fault"
		}
		d.query("INSERT INTO events VALUES(?,?,?,?)", g.Sub, s.switched, next, reason)
	}
	return true
}

// Reuse the common target set after a restart within the same two-hour slot.
func (s *session) resume(d store, t int64) {
	start := t / (120 * minute) * (120 * minute)
	rows := d.query(`SELECT host,node FROM probes WHERE sub=? AND time>=? GROUP BY host,node`, s.g.Sub, start)
	counts := map[string]int{}
	for _, r := range rows {
		if slices.Contains(s.g.Nodes, r[1]) {
			counts[r[0]]++
		}
	}
	for _, h := range fixed {
		if counts[h] != len(s.g.Nodes) {
			return
		}
	}
	s.hosts = append([]string{}, fixed...)
	for _, h := range d.targets(s.g.Sub, t)[len(fixed):] {
		if counts[h] == len(s.g.Nodes) {
			s.hosts = append(s.hosts, h)
		}
	}
	s.slot = t/(5*minute) - 1
	if s.slot/24 != t/(120*minute) {
		s.slot++
	}
}
func follow(c controller, d store, g group) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	alerts := make(chan int64, 32)
	go c.watch(ctx, g.Parent, alerts)
	s := session{g: g, policy: policy{cool: map[string]int64{}}}
	s.resume(d, now())
	d.query("INSERT INTO events VALUES(?,?,?,?)", g.Sub, now(), g.Current, "active")
	var errors []int64
	var clean int64
	for {
		t := now()
		if t-clean >= 60*minute {
			d.prune(t)
			clean = t
		}
		if t-s.sampled >= 30000 {
			s.observe(c, d, t)
		}
		errors = slices.DeleteFunc(errors, func(v int64) bool { return t-v >= minute })
		for len(alerts) > 0 {
			if v := <-alerts; t-v < minute && v > s.switched {
				errors = append(errors, v)
			}
		}
		if size := s.scope(t, len(errors) >= 3); size != 0 {
			if !s.round(c, d, size, time.Sleep) {
				return
			}
			errors = nil
			continue
		}
		time.Sleep(30 * time.Second)
		if !same(s.g, c.live()) {
			return
		}
	}
}
func run(dir string) {
	defer func() {
		if e := recover(); e != nil {
			os.WriteFile(filepath.Join(dir, "last-error.txt"), []byte(fmt.Sprint(time.Now(), " ", e)), 0600)
		}
	}()
	pipe := discover()
	if pipe == "" {
		return
	}
	c := connect(pipe, filepath.Join(os.Getenv("APPDATA"), "io.github.clash-verge-rev.clash-verge-rev"))
	g := c.live()
	if g.Sub == "" {
		return
	}
	d := open(filepath.Join(dir, "quality.sqlite"))
	defer d.close()
	follow(c, d, g)
}
func main() {
	debug.SetMemoryLimit(12 << 20)
	dir := filepath.Join(os.Getenv("LOCALAPPDATA"), "ClashSelector")
	must(os.MkdirAll(dir, 0700))
	name, _ := windows.UTF16PtrFromString(`Local\ClashSelector-v1`)
	h, err := windows.CreateMutex(nil, false, name)
	if err == windows.ERROR_ALREADY_EXISTS {
		return
	}
	must(err)
	defer windows.CloseHandle(h)
	for {
		run(dir)
		time.Sleep(30 * time.Second)
	}
}
