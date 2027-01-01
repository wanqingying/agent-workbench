//go:build windows

package clash

import (
	"context"
	"encoding/json"
	"fmt"
	"gocat/internal/lifecycle"
	"golang.org/x/sys/windows"
	"math/rand/v2"
	"os"
	"path/filepath"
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
	initial                      bool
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

// Only the controller request runs concurrently. Keep scheduling, policy and SQLite on one goroutine.
func (s *session) scan(nodes []string, probe func(string, string) int64, valid func() bool, save func([]sample), pause func(time.Duration)) map[string]int {
	type result struct {
		sample
		err any
	}
	done := make(chan result, 2)
	pending := 0
	defer func() {
		for pending > 0 {
			<-done
			pending--
		}
	}()
	queue := slices.Clone(nodes)
	rows := map[string][]sample{}
	failed := map[string]int{}
	var next time.Time
	for len(queue) > 0 || pending > 0 {
		limit := 2
		if s.loaded {
			limit = 1
		}
		if len(queue) > 0 && pending < limit {
			if wait := time.Until(next); wait > 0 {
				pause(wait)
			}
			if !valid() {
				return nil
			}
			if s.loaded && pending > 0 {
				continue
			}
			node := queue[0]
			queue = queue[1:]
			host := s.hosts[len(rows[node])]
			start := time.Now()
			next = start.Add(time.Duration(500+rand.IntN(501)) * time.Millisecond)
			if s.loaded {
				next = next.Add(1500 * time.Millisecond)
			}
			pending++
			go func() {
				r := result{sample: sample{node: node, host: host, t: start.UnixMilli()}}
				defer func() { r.err = recover(); done <- r }()
				r.ms = probe(node, host)
			}()
			continue
		}
		r := <-done
		pending--
		if r.err != nil {
			panic(r.err)
		}
		n := r.node
		rows[n] = append(rows[n], r.sample)
		if len(rows[n]) == 1 {
			failed[n] = 0
		}
		if r.ms == 0 {
			failed[n]++
		}
		if len(rows[n]) == len(s.hosts) {
			save(rows[n])
			delete(rows, n)
		} else {
			queue = append([]string{n}, queue...)
		}
	}
	return failed
}

func (s *session) round(ctx context.Context, c controller, d store, size int, pause func(time.Duration)) bool {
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
	reached := map[string]bool{}
	completed := map[string]int64{}
	valid := func() bool {
		if ctx.Err() != nil {
			return false
		}
		if now()-s.sampled >= 30000 {
			if !same(c.live(), g) {
				return false
			}
			s.observe(c, d, now())
		}
		return true
	}
	save := func(rows []sample) {
		completed[rows[0].node] = now()
		for _, r := range rows {
			if r.ms > 0 {
				reached[r.host] = true
			}
		}
		d.save(g.Sub, rows)
	}
	failed := s.scan(nodes, c.probe, valid, save, pause)
	if failed == nil || ctx.Err() != nil || !same(c.live(), g) {
		return false
	}
	if len(nodes) == len(g.Nodes) && len(nodes) >= 10 {
		s.hosts = slices.DeleteFunc(s.hosts, func(h string) bool {
			if reached[h] || slices.Contains(fixed, h) {
				return false
			}
			for n := range failed {
				failed[n]--
			}
			return true
		})
	}
	ranked, scores := d.rank(g, s.hosts, now())
	next := s.decide(g.Current, ranked, scores, failed, now(), urgent)
	first := s.initial && !urgent
	if first {
		s.initial = false
		for _, n := range ranked {
			if f, ok := failed[n]; ok && f == 0 && scores[n] >= scores[g.Current] {
				if n != g.Current && scores[n] > scores[g.Current] {
					next = n
				}
				break
			}
		}
	}
	if next != "" && now()-completed[next] > 2*minute {
		// A long full scan can leave the chosen node several minutes out of date.
		pause(time.Second)
		check := s.scan([]string{next}, c.probe, valid, save, pause)
		if check == nil || ctx.Err() != nil || !same(c.live(), g) {
			return false
		}
		failed[next] = check[next]
		ranked, scores = d.rank(g, s.hosts, now())
		if !confirmed(failed[g.Current], failed[next], scores[next]-scores[g.Current], first) {
			s.leader = ""
			next = ""
		}
	}
	if next != "" {
		c.selectNode(g, next)
		s.switched = now()
		s.leader = ""
		s.g.Current = next
		reason := "score"
		if first {
			reason = "initial"
		}
		if failed[g.Current] >= 2 {
			s.cool[g.Current] = s.switched + 15*minute
			reason = "fault"
		}
		d.query("INSERT INTO events VALUES(?,?,?,?)", g.Sub, s.switched, next, reason)
	}
	data, err := json.Marshal(struct {
		Nodes   []string
		Scores  map[string]float64
		Failed  map[string]int
		Targets int
	}{ranked, scores, failed, len(s.hosts)})
	must(err)
	d.query("INSERT OR REPLACE INTO ranking VALUES(?,?,?)", g.Sub, now(), string(data))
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
func follow(parent context.Context, c controller, d store, g group) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	alerts := make(chan int64, 32)
	go c.watch(ctx, g.Parent, alerts)
	s := session{g: g, policy: policy{cool: map[string]int64{}}}
	s.resume(d, now())
	s.initial = len(d.query("SELECT sub FROM ranking WHERE sub=?", g.Sub)) == 0
	if s.initial && s.slot != 0 {
		s.slot = now()/(5*minute) - 1
	}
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
			if !s.round(ctx, c, d, size, func(delay time.Duration) { wait(ctx, delay) }) {
				return
			}
			errors = nil
			continue
		}
		if !wait(ctx, 30*time.Second) {
			return
		}
		if !same(s.g, c.live()) {
			return
		}
	}
}
func wait(ctx context.Context, delay time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(delay):
		return true
	}
}
func run(ctx context.Context, dir string) {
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
	follow(ctx, c, d, g)
}
func Serve(ctx context.Context) error {
	dir := filepath.Join(os.Getenv("LOCALAPPDATA"), "ClashSelector")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	name, _ := windows.UTF16PtrFromString(`Local\ClashSelector-v1`)
	h, err := windows.CreateMutex(nil, false, name)
	if err != nil {
		if h != 0 {
			windows.CloseHandle(h)
		}
		return err
	}
	defer windows.CloseHandle(h)
	lifecycle.Ready(ctx)
	for ctx.Err() == nil {
		run(ctx, dir)
		if !wait(ctx, 30*time.Second) {
			break
		}
	}
	return nil
}
