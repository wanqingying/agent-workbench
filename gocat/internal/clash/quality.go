//go:build windows

package clash

import (
	"golang.org/x/net/publicsuffix"
	"math"
	"regexp"
	"sort"
	"strings"
)

var fixed = []string{"a6api.vip", "chatgpt.com", "api.openai.com", "models.opencode.ai", "www.google.com"}
var excluded = regexp.MustCompile(`telemetry|analytics|doubleclick|googletagmanager|windowsupdate|adservice|sentry\.io|metrics|tracking|update\.`)
var domain = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

func site(h string) string { v, _ := publicsuffix.EffectiveTLDPlusOne(h); return v }
func allowed(h string) bool {
	if len(h) > 253 || !domain.MatchString(h) || excluded.MatchString(h) {
		return false
	}
	_, public := publicsuffix.PublicSuffix(h)
	if !public || site(h) == "" {
		return false
	}
	for _, f := range fixed {
		if site(h) == site(f) {
			return false
		}
	}
	return true
}
func (d store) targets(sub string, t int64) []string {
	hosts := append([]string{}, fixed...)
	seen := map[string]bool{}
	for _, r := range d.query(`SELECT host FROM probes WHERE sub=? AND time>=? GROUP BY host HAVING count(DISTINCT node)>=10 AND count(ms)=0`, sub, t-360*minute) {
		seen[site(r[0])] = true
	}
	for _, row := range d.query(`SELECT host FROM visits WHERE sub=? AND bucket>=? GROUP BY host ORDER BY count(*) DESC,sum(hits) DESC,host`, sub, t/(5*minute)-287) {
		h := strings.ToLower(row[0])
		if allowed(h) && !seen[site(h)] {
			hosts = append(hosts, h)
			seen[site(h)] = true
		}
		if len(hosts) == 8 {
			break
		}
	}
	return hosts
}

type sample struct {
	node, host string
	t, ms      int64
}

func score(rows []sample, t int64) float64 {
	sort.Slice(rows, func(i, j int) bool { return rows[i].ms < rows[j].ms })
	var total, ok, slow float64
	weight := func(r sample) float64 { return math.Exp2(float64(r.t-t) / float64(120*minute)) }
	for _, r := range rows {
		w := weight(r)
		total += w
		if r.ms > 0 {
			ok += w
		}
		if r.ms > 1500 {
			slow += w
		}
	}
	if ok == 0 {
		return 0
	}
	quantile := func(q float64) float64 {
		left := ok * q
		for _, r := range rows {
			if r.ms > 0 {
				left -= weight(r)
				if left <= 0 {
					return float64(r.ms)
				}
			}
		}
		return 5000
	}
	m, p := quantile(.5), quantile(.95)
	fast := func(ms float64) float64 { return max(0, 1-ms/5000) }
	return (45*ok + 15*(ok-slow) + (20*fast(p)+10*fast(m)+10*fast(p-m))*ok) / total
}

type policy struct {
	leader   string
	switched int64
	cool     map[string]int64
}

func (d store) rank(g group, hosts []string, t int64) ([]string, map[string]float64) {
	data := map[[2]string][]sample{}
	for _, r := range d.query("SELECT node,host,time,ms FROM probes WHERE sub=? AND time>=?", g.Sub, t-360*minute) {
		k := [2]string{r[0], r[1]}
		data[k] = append(data[k], sample{r[0], r[1], number(r[2]), number(r[3])})
	}
	scores := map[string]float64{}
	nodes := append([]string{}, g.Nodes...)
	for _, n := range nodes {
		for _, h := range hosts {
			scores[n] += score(data[[2]string{n, h}], t) / float64(len(hosts))
		}
	}
	sort.SliceStable(nodes, func(i, j int) bool { return scores[nodes[i]] > scores[nodes[j]] })
	return nodes, scores
}
func (p *policy) candidates(current string, nodes []string, size int, t int64) []string {
	list := []string{current}
	for _, cold := range []bool{false, true} {
		for _, n := range nodes {
			if n != current && (p.cool[n] > t) == cold {
				list = append(list, n)
			}
		}
	}
	return list[:min(size, len(list))]
}
func (p *policy) decide(current string, ranked []string, scores map[string]float64, failed map[string]int, t int64, urgent bool) string {
	lead := ""
	for _, n := range ranked {
		f, tested := failed[n]
		if n == current || !tested || f > 0 || p.cool[n] > t {
			continue
		}
		if failed[current] >= 2 {
			return n
		}
		if scores[n]-scores[current] >= 10 {
			lead = n
		}
		break
	}
	if urgent {
		return ""
	}
	prev := p.leader
	p.leader = lead
	if prev == lead && t-p.switched >= 10*minute {
		return lead
	}
	return ""
}
