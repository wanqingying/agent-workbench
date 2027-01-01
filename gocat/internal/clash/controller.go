//go:build windows

package clash

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const custom = "自动选择-定制版"

type group struct {
	Sub, Parent, Current string
	Nodes                []string
}
type controller struct {
	client    *http.Client
	dir, pipe string
}

var validPipe = regexp.MustCompile(`^verge-mihomo-production-[a-fA-F0-9]+$`)
var current = regexp.MustCompile(`(?m)^current: ([\w-]+)\r?$`)

func discover() string {
	var data windows.Win32finddata
	path, _ := windows.UTF16PtrFromString(`\\.\pipe\*`)
	h, err := windows.FindFirstFile(path, &data)
	must(err)
	defer windows.FindClose(h)
	pipe := ""
	for {
		name := windows.UTF16ToString(data.FileName[:])
		if validPipe.MatchString(name) {
			if pipe != "" {
				panic("multiple controllers")
			}
			pipe = `\\.\pipe\` + name
		}
		if windows.FindNextFile(h, &data) != nil {
			break
		}
	}
	return pipe
}
func connect(pipe, dir string) controller {
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return winio.DialPipeContext(ctx, pipe) }}
	return controller{&http.Client{Transport: tr, Timeout: 15 * time.Second}, dir, pipe}
}
func (c controller) request(path, node string, out any) int {
	method, body := "GET", ""
	if node != "" {
		method = "PUT"
		b, _ := json.Marshal(map[string]string{"name": node})
		body = string(b)
	}
	req, err := http.NewRequest(method, "http://mihomo"+path, strings.NewReader(body))
	must(err)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.client.Do(req)
	must(err)
	defer res.Body.Close()
	if res.StatusCode/100 == 2 && out != nil {
		must(json.NewDecoder(res.Body).Decode(out))
	}
	return res.StatusCode
}
func (c controller) get(path string, out any) {
	if status := c.request(path, "", out); status != 200 {
		panic(fmt.Sprintf("controller HTTP %d", status))
	}
}
func (c controller) sub() string {
	data, err := os.ReadFile(filepath.Join(c.dir, "profiles.yaml"))
	must(err)
	m := current.FindSubmatch(data)
	if len(m) != 2 {
		panic("profile unavailable")
	}
	return string(m[1])
}
func (c controller) live() group {
	sub := c.sub()
	var cfg struct{ Mode string }
	c.get("/configs", &cfg)
	if cfg.Mode != "rule" {
		return group{}
	}
	var p struct {
		Proxies map[string]struct {
			Type, Now string
			All       []string
		}
	}
	c.get("/proxies", &p)
	g := p.Proxies[custom]
	if g.Type != "Selector" || !slices.Contains(g.All, g.Now) {
		return group{}
	}
	parent := ""
	for name, v := range p.Proxies {
		if v.Type == "Selector" && name != "GLOBAL" && v.Now == custom {
			if parent != "" {
				return group{}
			}
			parent = name
		}
	}
	for _, n := range g.All {
		v, ok := p.Proxies[n]
		if !ok || v.All != nil || n == "DIRECT" || n == "REJECT" {
			return group{}
		}
	}
	if parent == "" || sub != c.sub() {
		return group{}
	}
	return group{sub, parent, g.Now, g.All}
}
func (c controller) probe(node, host string) int64 {
	target := "https://" + host + "/"
	if host == "www.google.com" {
		target += "generate_204"
	}
	var v struct{ Delay int64 }
	status := c.request("/proxies/"+url.PathEscape(node)+"/delay?timeout=5000&url="+url.QueryEscape(target), "", &v)
	if status == 503 || status == 504 {
		return 0
	}
	if status != 200 {
		panic(fmt.Sprintf("delay HTTP %d", status))
	}
	return v.Delay
}
func (c controller) selectNode(g group, next string) {
	if !same(c.live(), g) || !slices.Contains(g.Nodes, next) {
		panic("selection changed")
	}
	// A PUT may have succeeded before the pipe disconnected. Always read it back.
	func() { defer func() { recover() }(); c.request("/proxies/"+url.PathEscape(custom), next, nil) }()
	g.Current = next
	if !same(c.live(), g) {
		panic("selection not confirmed")
	}
}
func same(a, b group) bool {
	return a.Sub == b.Sub && a.Parent == b.Parent && a.Current == b.Current && slices.Equal(a.Nodes, b.Nodes)
}

var fault = regexp.MustCompile(`(?i)timeout|reset|refused|handshake|EOF`)

func (c controller) watch(ctx context.Context, parent string, alerts chan<- int64) {
	client := http.Client{Transport: c.client.Transport}
	for ctx.Err() == nil {
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://mihomo/logs?level=warning", nil)
		res, err := client.Do(req)
		if err == nil {
			dec := json.NewDecoder(res.Body)
			for {
				var msg struct{ Payload string }
				if dec.Decode(&msg) != nil {
					break
				}
				if strings.Contains(msg.Payload, "dial "+parent+" ") && fault.MatchString(msg.Payload) {
					select {
					case alerts <- now():
					default:
					}
				}
			}
			res.Body.Close()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
}
