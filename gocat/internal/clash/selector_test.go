//go:build windows

package clash

import (
	"encoding/json"
	"github.com/Microsoft/go-winio"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestScore(t *testing.T) {
	for _, tc := range []struct {
		values []int64
		want   float64
	}{
		{nil, 0}, {[]int64{0}, 0}, {[]int64{200, 0}, 50},
		{[]int64{200, 200, 200, 3000, 0}, 78},
		{[]int64{200, 200, 200, 200, 3000}, 80},
		{[]int64{3000}, 66}, {[]int64{800}, 96 - 12.0*400/2600},
	} {
		var rows []sample
		for _, v := range tc.values {
			rows = append(rows, sample{ms: v})
		}
		if got := score(rows, 0); math.Abs(got-tc.want) > 1e-8 {
			t.Errorf("%v: got %v want %v", tc.values, got, tc.want)
		}
	}
	if diff := score([]sample{{ms: 1500}}, 0) - score([]sample{{ms: 1501}}, 0); diff <= 0 || diff > 0.02 {
		t.Fatal(diff)
	}
	if got := score([]sample{{ms: 200, t: 120 * minute}, {ms: 0}}, 120*minute); math.Abs(got-200.0/3) > 1e-8 {
		t.Fatal(got)
	}
}

func TestSwitchMargin(t *testing.T) {
	p := policy{}
	for i, tc := range []struct {
		gap      float64
		failures int
		want     string
	}{
		{4.99, 0, ""}, {4.99, 0, ""}, {5, 0, ""}, {6, 1, ""}, {5, 0, ""}, {5, 0, "b"},
	} {
		if got := p.decide("a", []string{"b", "a"}, map[string]float64{"a": 90, "b": 90 + tc.gap}, map[string]int{"a": 0, "b": tc.failures}, int64(10+5*i)*minute, false); got != tc.want {
			t.Fatal(i, got)
		}
	}
	if confirmed(2, 1, 10, false) || confirmed(0, 0, 4.99, false) || !confirmed(0, 0, 5, false) || !confirmed(2, 0, -1, false) || !confirmed(0, 0, 1, true) || confirmed(0, 0, 0, true) {
		t.Fatal("stale candidate recheck")
	}
}

func TestConcurrency(t *testing.T) {
	for _, loaded := range []bool{false, true} {
		s := session{loaded: loaded, hosts: []string{"x", "y"}}
		var mu sync.Mutex
		active := map[string]bool{}
		peak, saved := 0, 0
		results := s.scan([]string{"a", "b", "c"}, func(n, h string) int64 {
			mu.Lock()
			if active[n] {
				t.Error("same node overlapped")
			}
			active[n] = true
			peak = max(peak, len(active))
			mu.Unlock()
			time.Sleep(30 * time.Millisecond)
			mu.Lock()
			delete(active, n)
			mu.Unlock()
			return 100
		}, func() bool { return true }, func(rows []sample) { saved += len(rows) }, func(time.Duration) {})
		want := 2
		if loaded {
			want = 1
		}
		if peak != want || saved != 6 || len(results) != 3 {
			t.Fatal(peak, saved, results)
		}
	}
}

func TestUnreachableDynamic(t *testing.T) {
	d := open(filepath.Join(t.TempDir(), "db"))
	defer d.close()
	t0 := now()
	d.query("INSERT INTO visits VALUES('s',?,'example.org',1)", t0/(5*minute))
	for i := range 10 {
		d.save("s", []sample{{string(rune('a' + i)), "example.org", t0, 0}})
	}
	if len(d.targets("s", t0)) != 5 || len(d.targets("s", t0+361*minute)) != 6 {
		t.Fatal("dynamic cooldown")
	}
}

func TestRound(t *testing.T) {
	dir := t.TempDir()
	must(os.WriteFile(filepath.Join(dir, "profiles.yaml"), []byte("current: sub\n"), 0600))
	pipe := `\\.\pipe\clash-selector-test-` + filepath.Base(dir) + time.Now().Format("150405.000000")
	ln, err := winio.ListenPipe(pipe, nil)
	must(err)
	defer ln.Close()
	node := "香港1"
	parent := custom
	nodes := []string{node, "🇺🇸洛杉矶5"}
	srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		enc := json.NewEncoder(w)
		switch r.URL.Path {
		case "/configs":
			enc.Encode(map[string]string{"mode": "rule"})
		case "/proxies":
			enc.Encode(map[string]any{"proxies": map[string]any{"P": map[string]string{"type": "Selector", "now": parent}, custom: map[string]any{"type": "Selector", "all": nodes, "now": node}, nodes[0]: struct{}{}, nodes[1]: struct{}{}}})
		case "/connections":
			w.Write([]byte(`{"connections":[{"id":"1","metadata":{"network":"tcp","host":"github.com","destinationPort":"443"},"chains":["自动选择-定制版"]}]}`))
		case "/proxies/" + custom:
			var v struct{ Name string }
			json.NewDecoder(r.Body).Decode(&v)
			node = v.Name
			w.WriteHeader(204)
		default:
			if strings.Contains(r.URL.Path, nodes[0]) {
				w.WriteHeader(503)
			} else {
				w.Write([]byte(`{"delay":300}`))
			}
		}
	})}
	go srv.Serve(ln)
	defer srv.Close()
	c := connect(pipe, dir)
	d := open(filepath.Join(dir, "db"))
	defer d.close()
	s := session{g: c.live(), policy: policy{cool: map[string]int64{}}}
	s.observe(c, d, now())
	for _, h := range []string{"example.org", "example.net", "www.github.com"} {
		d.query("INSERT INTO visits VALUES('sub',?,?,1)", now()/(5*minute), h)
	}
	if !s.round(t.Context(), c, d, 2, func(time.Duration) {}) || s.g.Current != nodes[1] || len(s.hosts) != 8 {
		t.Fatal(s)
	}
	if r := d.query("select count(*),count(ms) from probes")[0]; r[0] != "16" || r[1] != "8" {
		t.Fatal(r)
	}
	restarted := session{g: s.g}
	restarted.resume(d, now())
	if len(restarted.hosts) != 8 {
		t.Fatal("restart lost full scan")
	}
	parent = "自动选择"
	if c.live().Sub != "" {
		t.Fatal("manual override")
	}
	d.prune(now() + 8*86400000)
	if len(d.query("select * from probes")) != 0 || len(d.query("select * from daily")) != 2 {
		t.Fatal("retention")
	}
}
func TestPolicy(t *testing.T) {
	for _, h := range []string{"x.lan", "10.0.0.1", "a/b.com", "telemetry.test.com", "api.openai.com", "localhost"} {
		if allowed(h) {
			t.Fatal(h)
		}
	}
	s := session{slot: 24, g: group{Nodes: make([]string, 32)}}
	for m, want := range map[int64]int{120: 0, 125: 3, 150: 6, 240: 32} {
		if s.scope(m*minute, false) != want {
			t.Fatal(m)
		}
	}
	if s.scope(121*minute, true) != -1 {
		t.Fatal("emergency")
	}
	ranks := []string{"b", "a"}
	scores := map[string]float64{"a": 50, "b": 95}
	failed := map[string]int{"a": 1, "b": 0}
	for _, m := range []int64{1, 6, 11} {
		if (s.decide("a", ranks, scores, failed, m*minute, false) == "b") != (m == 11) {
			t.Fatal(m)
		}
	}
	if score([]sample{{ms: 1}, {ms: 0}}, 0) > 50 {
		t.Fatal("failure ignored")
	}
}
func TestLiveReadOnly(t *testing.T) {
	if os.Getenv("SELECTOR_VERIFY") == "" {
		t.Skip()
	}
	c := connect(discover(), filepath.Join(os.Getenv("APPDATA"), "io.github.clash-verge-rev.clash-verge-rev"))
	g := c.live()
	if len(g.Nodes) == 0 {
		t.Fatal("inactive")
	}
	t.Log(g.Parent, g.Current, len(g.Nodes))
	d := open(filepath.Join(t.TempDir(), "test.sqlite"))
	defer d.close()
	s := session{g: g}
	s.observe(c, d, now())
}

func TestExistingHistory(t *testing.T) {
	path := os.Getenv("SELECTOR_TEST_COPY")
	if path == "" {
		t.Skip()
	}
	d := open(path)
	defer d.close()
	c := connect(discover(), filepath.Join(os.Getenv("APPDATA"), "io.github.clash-verge-rev.clash-verge-rev"))
	s := session{g: c.live()}
	s.resume(d, now())
	if len(s.hosts) < 5 {
		s.hosts = d.targets(s.g.Sub, now())
		t.Log("no completed scan, using visits")
	}
	nodes, scores := d.rank(s.g, s.hosts, now())
	t.Log("targets", len(s.hosts), "nodes", len(nodes), "top", nodes[0], scores[nodes[0]])
	d.save(s.g.Sub, []sample{{nodes[0], fixed[0], now(), 200}})
	if d.query("pragma integrity_check")[0][0] != "ok" {
		t.Fatal("integrity")
	}
}
