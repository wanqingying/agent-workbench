package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Follow only our own process tree: another user's server must never receive
// this worker's credentials. OpenChamber starts OpenCode with a dynamic port.
func discoverOpenCode() string {
	for pid := os.Getppid(); pid > 1; {
		dir := filepath.Join("/proc", strconv.Itoa(pid))
		cmd, _ := os.ReadFile(filepath.Join(dir, "cmdline"))
		if port := servePort(strings.Split(string(cmd), "\x00")); port != "" {
			return "http://127.0.0.1:" + port
		}
		status, _ := os.ReadFile(filepath.Join(dir, "status"))
		_, rest, ok := strings.Cut(string(status), "\nPPid:")
		if !ok {
			break
		}
		parent, _, _ := strings.Cut(rest, "\n")
		pid, _ = strconv.Atoi(strings.TrimSpace(parent))
	}
	return "http://127.0.0.1:4096"
}

func servePort(args []string) string {
	if len(args) < 3 || filepath.Base(args[0]) != "opencode" || args[1] != "serve" {
		return ""
	}
	for i, arg := range args {
		value, ok := strings.CutPrefix(arg, "--port=")
		if arg == "--port" && i+1 < len(args) {
			value, ok = args[i+1], true
		}
		if port, err := strconv.ParseUint(value, 10, 16); ok && err == nil && port > 0 {
			return strconv.Itoa(int(port))
		}
	}
	return ""
}
