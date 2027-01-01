//go:build windows

package clash

import (
	"fmt"
	"golang.org/x/sys/windows"
	"strconv"
	"time"
	"unsafe"
)

// Use Windows' SQLite so the existing database remains readable without cgo.
var sqlite = windows.NewLazySystemDLL("winsqlite3.dll")
var (
	openDB    = sqlite.NewProc("sqlite3_open16")
	closeDB   = sqlite.NewProc("sqlite3_close")
	busy      = sqlite.NewProc("sqlite3_busy_timeout")
	prepare   = sqlite.NewProc("sqlite3_prepare_v2")
	finalize  = sqlite.NewProc("sqlite3_finalize")
	bindText  = sqlite.NewProc("sqlite3_bind_text")
	bindInt   = sqlite.NewProc("sqlite3_bind_int64")
	step      = sqlite.NewProc("sqlite3_step")
	columns   = sqlite.NewProc("sqlite3_column_count")
	text      = sqlite.NewProc("sqlite3_column_text")
	length    = sqlite.NewProc("sqlite3_column_bytes")
	copyBytes = windows.NewLazySystemDLL("ntdll.dll").NewProc("RtlMoveMemory")
)

type store uintptr

func (d store) close() { closeDB.Call(uintptr(d)) }
func open(path string) store {
	var d store
	p, err := windows.UTF16PtrFromString(path)
	must(err)
	rc, _, _ := openDB.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&d)))
	check(rc)
	busy.Call(uintptr(d), 5000)
	for _, sql := range []string{
		"CREATE TABLE IF NOT EXISTS visits(sub,bucket,host,hits,PRIMARY KEY(sub,bucket,host))",
		"CREATE TABLE IF NOT EXISTS probes(sub,time,node,host,ms)",
		"CREATE INDEX IF NOT EXISTS recent ON probes(sub,time)",
		"CREATE TABLE IF NOT EXISTS daily(sub,day,node,total,ok,slow,PRIMARY KEY(sub,day,node))",
		"CREATE TABLE IF NOT EXISTS events(sub,time,node,reason)",
		"CREATE TABLE IF NOT EXISTS ranking(sub PRIMARY KEY,time,data)",
	} {
		d.query(sql)
	}
	return d
}
func must(err error) {
	if err != nil {
		panic(err)
	}
}
func check(rc uintptr) {
	if rc != 0 {
		panic(fmt.Sprintf("SQLite code %d", rc))
	}
}
func (d store) query(sql string, args ...any) (rows [][]string) {
	var stmt uintptr
	p, err := windows.BytePtrFromString(sql)
	must(err)
	rc, _, _ := prepare.Call(uintptr(d), uintptr(unsafe.Pointer(p)), 0xffffffff, uintptr(unsafe.Pointer(&stmt)), 0)
	check(rc)
	defer finalize.Call(stmt)
	for i, arg := range args {
		switch x := arg.(type) {
		case string:
			v, err := windows.BytePtrFromString(x)
			must(err)
			rc, _, _ = bindText.Call(stmt, uintptr(i+1), uintptr(unsafe.Pointer(v)), uintptr(len(x)), ^uintptr(0))
		case int64:
			rc, _, _ = bindInt.Call(stmt, uintptr(i+1), uintptr(x))
		default:
			panic("unknown bind type")
		}
		check(rc)
	}
	n, _, _ := columns.Call(stmt)
	for {
		rc, _, _ = step.Call(stmt)
		if rc == 101 {
			return
		}
		if rc != 100 {
			check(rc)
		}
		row := make([]string, n)
		for i := range row {
			v, _, _ := text.Call(stmt, uintptr(i))
			if v != 0 {
				size, _, _ := length.Call(stmt, uintptr(i))
				if size > 0 {
					buf := make([]byte, size)
					copyBytes.Call(uintptr(unsafe.Pointer(&buf[0])), v, size)
					row[i] = string(buf)
				}
			}
		}
		rows = append(rows, row)
	}
}
func number(s string) int64 { v, _ := strconv.ParseInt(s, 10, 64); return v }

const minute int64 = 60000

func now() int64 { return time.Now().UnixMilli() }
func (d store) prune(t int64) {
	d.query("DELETE FROM visits WHERE bucket<?", t/(5*minute)-287)
	d.query("DELETE FROM probes WHERE time<?", t-7*86400000)
	d.query("DELETE FROM daily WHERE day<?", t/86400000-29)
	d.query("DELETE FROM events WHERE time<?", t-30*86400000)
}
func (d store) save(sub string, rows []sample) {
	d.query("BEGIN IMMEDIATE")
	committed := false
	defer func() {
		if !committed {
			d.query("ROLLBACK")
		}
	}()
	for _, r := range rows {
		d.query("INSERT INTO probes VALUES(?,?,?,?,nullif(?,0))", sub, r.t, r.node, r.host, r.ms)
		d.query(`INSERT INTO daily VALUES(?,?,?,1,?>0,?>1500) ON CONFLICT(sub,day,node)
    DO UPDATE SET total=total+1,ok=ok+excluded.ok,slow=slow+excluded.slow`, sub, r.t/86400000, r.node, r.ms, r.ms)
	}
	d.query("COMMIT")
	committed = true
}
