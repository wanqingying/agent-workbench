package command

import (
	"bufio"
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"gocat/internal/memory/config"
	"gocat/internal/memory/logging"
)

func runLogs(cfg config.Config) {
	fs := flag.NewFlagSet("logs", flag.ExitOnError)
	lines := fs.Int("lines", 100, "number of matching lines to show")
	follow := fs.Bool("follow", false, "follow newly appended log lines")
	level := fs.String("level", "", "minimum level: debug, info, warn, error")
	taskID := fs.String("task", "", "filter by task_id")
	documentID := fs.String("document", "", "filter by document_id")
	requestID := fs.String("request", "", "filter by request_id")
	session := fs.String("session", "", "filter by session_id")
	component := fs.String("component", "", "filter by component")
	jsonLines := fs.Bool("json", false, "emit JSON Lines")
	event := fs.String("event", "", "filter by event name")
	grep := fs.String("grep", "", "case-insensitive substring filter on raw JSON lines")
	since := fs.Duration("since", 0, "only show lines newer than this duration (e.g. 30m)")
	_ = fs.Parse(os.Args[1:])

	filter := logging.Filter{
		MinLevel:   logging.NormalizeLevelForFilter(*level),
		TaskID:     strings.TrimSpace(*taskID),
		DocumentID: strings.TrimSpace(*documentID),
		RequestID:  strings.TrimSpace(*requestID),
		SessionID:  strings.TrimSpace(*session),
		Component:  strings.TrimSpace(*component),
		JSON:       *jsonLines,
		Event:      strings.TrimSpace(*event),
		Grep:       strings.TrimSpace(*grep),
	}
	switch filter.MinLevel {
	case "", "debug", "info", "warn", "error":
	default:
		fmt.Fprintln(os.Stderr, "invalid log level")
		os.Exit(2)
	}
	if *since > 0 {
		filter.Since = time.Now().Add(-*since)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := showLogs(ctx, cfg.LogDir, filter, max(0, *lines), *follow, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "read logs: %v\n", err)
		os.Exit(1)
	}
}

// Keep the same descriptor and offset when switching from history to follow.
// Drain the old file before advancing to the next UTC day.
func showLogs(ctx context.Context, dir string, filter logging.Filter, limit int, follow bool, out io.Writer) error {
	var ring []string
	history := true
	var file *os.File
	defer func() {
		if file != nil {
			_ = file.Close()
		}
	}()
	var offset int64
	drain := func(size int64) error {
		if history && limit == 0 {
			offset = size
			return nil
		}
		if size <= offset {
			return nil
		}
		reader := bufio.NewReaderSize(io.NewSectionReader(file, offset, size-offset), 64<<10)
		pos := offset
		var raw []byte
		oversize := false
		for ctx.Err() == nil {
			part, e := reader.ReadSlice('\n')
			if e == io.EOF {
				break
			} // Retry a partial line on the next tick.
			if e != nil && e != bufio.ErrBufferFull {
				return e
			}
			pos += int64(len(part))
			if len(raw)+len(part) > 4<<20 {
				oversize = true
			}
			if !oversize {
				raw = append(raw, part...)
			}
			if e == bufio.ErrBufferFull {
				continue
			}
			offset = pos
			if !oversize {
				if line, ok := formatMatchingLine(raw, filter); ok {
					if history {
						ring = append(ring, line)
						if len(ring) > limit {
							ring = ring[1:]
						}
					} else if _, err := fmt.Fprintln(out, line); err != nil {
						return err
					}
				}
			}
			raw = raw[:0]
			oversize = false
		}
		return nil
	}
	for {
		files, err := logging.ListLogFiles(dir)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if len(files) == 0 && !follow {
			fmt.Fprintln(os.Stderr, "no log files")
			return nil
		}
		for _, path := range files {
			if file != nil && path < file.Name() {
				continue
			}
			st, err := os.Stat(path)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return err
			}
			if file != nil {
				old, err := file.Stat()
				if err != nil {
					return err
				}
				if !os.SameFile(old, st) || st.Size() < offset {
					// Retention may already have unlinked yesterday’s file.
					if err := drain(old.Size()); err != nil {
						return err
					}
					_ = file.Close()
					file = nil
				}
			}
			if file == nil {
				file, err = openLog(path)
				if os.IsNotExist(err) {
					continue
				}
				if err != nil {
					return err
				}
				offset = 0
			}
			if err := drain(st.Size()); err != nil {
				return err
			}
		}
		for _, line := range ring {
			if _, err := fmt.Fprintln(out, line); err != nil {
				return err
			}
		}
		ring = nil
		history = false
		if !follow {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func formatMatchingLine(raw []byte, filter logging.Filter) (string, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return "", false
	}
	if filter.Grep != "" && !strings.Contains(strings.ToLower(string(raw)), strings.ToLower(filter.Grep)) {
		return "", false
	}
	rec, err := logging.ParseRecord(raw)
	if err != nil {
		return "", false
	}
	if !rec.Matches(filter) {
		return "", false
	}
	if filter.JSON {
		return string(raw), true
	}
	return logging.FormatRecord(rec), true
}
