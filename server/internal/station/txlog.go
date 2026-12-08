// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
)

// The TX log keeps the newest txLogKeep transmissions in Config.TxLogDir,
// one JSON Lines file each: the head (TxLogHead, with the summary), then
// one TxLogSample per meter tick. txLogLoop writes them, off the TX paths:
// unkeying never waits for the disk.
const txLogKeep = 50

const txLogTimeFormat = "20060102-150405"

var txLogNameRE = regexp.MustCompile(`^\d{8}-\d{6}-(MOX|TUNE|TWOTONE|CWX)(-\d+)?\.jsonl$`)

var (
	// ErrNoTxLog: the station keeps no TX log (no data directory).
	ErrNoTxLog = errors.New("TX log not enabled")
	// ErrTxLogName: not the name of a TX log file.
	ErrTxLogName = errors.New("not a TX log file name")
)

type txLogJob struct {
	head    TxLogHead
	samples []TxLogSample
}

// txLogNameLocked names the file of a finished transmission (s.mu held):
// the key-down time to the second and the kind, numbered when the one
// before had the same.
func (s *Station) txLogNameLocked(h TxLogHead) string {
	if s.cfg.TxLogDir == "" {
		return ""
	}
	base := h.Time.Format(txLogTimeFormat) + "-" + h.Kind
	if base != s.txLogBase {
		s.txLogBase, s.txLogSeq = base, 1
		return base + ".jsonl"
	}
	s.txLogSeq++
	return fmt.Sprintf("%s-%d.jsonl", base, s.txLogSeq)
}

// queueTxLog hands a finished transmission to the writer.
func (s *Station) queueTxLog(j txLogJob) {
	if j.head.File == "" {
		return
	}
	select {
	case s.txLogCh <- j:
	default:
		s.cfg.Logf("TX log: writer busy, %s not saved", j.head.File)
	}
}

func (s *Station) txLogLoop() {
	for {
		select {
		case j := <-s.txLogCh:
			s.writeTxLog(j)
		case <-s.ctx.Done():
			for { // what unkeying on the way out queued
				select {
				case j := <-s.txLogCh:
					s.writeTxLog(j)
				default:
					return
				}
			}
		}
	}
}

func (s *Station) writeTxLog(j txLogJob) {
	dir := s.cfg.TxLogDir
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.cfg.Logf("TX log: %v", err)
		return
	}
	// never overwrite: a file of that name is left from before a restart
	name := j.head.File
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	base := j.head.Time.Format(txLogTimeFormat) + "-" + j.head.Kind
	for n := 2; errors.Is(err, fs.ErrExist) && n < 1000; n++ {
		name = fmt.Sprintf("%s-%d.jsonl", base, n)
		f, err = os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	}
	if err != nil {
		s.cfg.Logf("TX log: %v", err)
		return
	}
	if name != j.head.File {
		s.cfg.Logf("TX log: %s exists, saved as %s", j.head.File, name)
		j.head.File = name
	}
	w := bufio.NewWriterSize(f, 64<<10)
	enc := json.NewEncoder(w)
	err = enc.Encode(j.head)
	skipped := 0
	for i := 0; err == nil && i < len(j.samples); i++ {
		var bad *json.UnsupportedValueError
		if err = enc.Encode(&j.samples[i]); errors.As(err, &bad) {
			skipped, err = skipped+1, nil // nothing was written for it
		}
	}
	if err == nil {
		err = w.Flush()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(filepath.Join(dir, name))
		s.cfg.Logf("TX log: writing %s: %v", name, err)
		return
	}
	if skipped > 0 {
		s.cfg.Logf("TX log: %s: %d samples left out (not a number)", name, skipped)
	}
	if names, err := txLogFiles(dir); err == nil {
		for _, n := range names[:max(0, len(names)-txLogKeep)] {
			_ = os.Remove(filepath.Join(dir, n))
		}
	}
}

// txLogFiles lists the TX log files, oldest first.
func txLogFiles(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir) // sorted by name: by key-down time
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range ents {
		if e.Type().IsRegular() && txLogNameRE.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// TxLogs lists the TX log, newest first: the heads with their summaries,
// without the TX settings.
func (s *Station) TxLogs() ([]TxLogHead, error) {
	dir := s.cfg.TxLogDir
	if dir == "" {
		return nil, ErrNoTxLog
	}
	names, err := txLogFiles(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return []TxLogHead{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]TxLogHead, 0, len(names))
	for _, n := range names {
		h, err := readTxLogHead(filepath.Join(dir, n))
		if err != nil {
			continue // being written, or damaged
		}
		h.File, h.Tx = n, nil
		out = append(out, h)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out, nil
}

func readTxLogHead(path string) (TxLogHead, error) {
	var h TxLogHead
	f, err := os.Open(path)
	if err != nil {
		return h, err
	}
	defer f.Close()
	line, err := bufio.NewReaderSize(f, 64<<10).ReadSlice('\n')
	if err != nil {
		return h, err
	}
	if err := json.Unmarshal(line, &h); err != nil || h.Type != "tx" {
		return h, errors.New("not a TX log")
	}
	return h, nil
}

// OpenTxLog opens a TX log file by the name TxLogs lists.
func (s *Station) OpenTxLog(name string) (*os.File, error) {
	if s.cfg.TxLogDir == "" {
		return nil, ErrNoTxLog
	}
	if !txLogNameRE.MatchString(name) {
		return nil, ErrTxLogName
	}
	return os.Open(filepath.Join(s.cfg.TxLogDir, name))
}
