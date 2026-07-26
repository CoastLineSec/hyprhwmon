package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

// recorder appends sampled States as JSONL for post-mortems ("what happened while I was
// away"). Deliberately decoupled from the display cadence: it writes at most one line per
// logEveryMs, truncates the process list to the top few (the full table would be hundreds
// of MB/day), rotates files by size, and keeps the directory under a total budget by
// deleting the oldest logs. Enabled at runtime via setLogging — no config file; clients
// re-assert their preference on connect (same model as demand).

const (
	logEveryMs      = 10000
	logProcsMax     = 15
	logFileMaxBytes = 50 * 1024 * 1024
	logDirMaxBytes  = 200 * 1024 * 1024
	logFilePrefix   = "metrics-"
	logFileSuffix   = ".jsonl"
)

type recorder struct {
	mu        sync.Mutex
	enabled   bool
	file      *os.File
	fileBytes int64
	lastWrite time.Time
	lastError string
}

func logDir() string {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "hyprhwmon")
}

type logStatus struct {
	Enabled    bool   `json:"enabled"`
	Dir        string `json:"dir"`
	Files      int    `json:"files"`
	TotalBytes int64  `json:"totalBytes"`
	EveryMs    int    `json:"everyMs"`
	Error      string `json:"error,omitempty"`
}

func (r *recorder) setEnabled(on bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.enabled == on {
		return
	}
	r.enabled = on
	r.lastError = ""
	r.lastWrite = time.Time{}
	if !on && r.file != nil {
		if err := r.file.Close(); err != nil {
			r.lastError = err.Error()
		}
		r.file = nil
		r.fileBytes = 0
	}
}

func (r *recorder) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enabled = false
	if r.file != nil {
		if err := r.file.Close(); err != nil {
			r.lastError = err.Error()
		}
		r.file = nil
		r.fileBytes = 0
	}
}

func isLogName(name string) bool {
	return len(name) >= len(logFilePrefix)+len(logFileSuffix) &&
		name[:len(logFilePrefix)] == logFilePrefix &&
		name[len(name)-len(logFileSuffix):] == logFileSuffix
}

func hardenLogPermissions(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !isLogName(entry.Name()) {
			continue
		}
		if err := os.Chmod(filepath.Join(dir, entry.Name()), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func (r *recorder) isEnabled() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.enabled
}

func (r *recorder) status() logStatus {
	r.mu.Lock()
	enabled := r.enabled
	lastError := r.lastError
	r.mu.Unlock()
	st := logStatus{Enabled: enabled, Dir: logDir(), EveryMs: logEveryMs, Error: lastError}
	files, total := scanLogs(st.Dir)
	st.Files = len(files)
	st.TotalBytes = total
	return st
}

// scanLogs returns the log files sorted oldest-first (names embed the timestamp) and
// their total size.
func scanLogs(dir string) ([]string, int64) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, 0
	}
	var names []string
	var total int64
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || e.Type()&os.ModeSymlink != 0 || !isLogName(n) {
			continue
		}
		if info, err := e.Info(); err == nil {
			total += info.Size()
		}
		names = append(names, n)
	}
	sort.Strings(names)
	return names, total
}

// maybeWrite appends one line if logging is on and the cadence allows. Called from the
// engine's OnState goroutine (single writer); the mutex only guards the toggle.
func (r *recorder) maybeWrite(st state.State) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.enabled {
		return
	}
	now := time.Now()
	if !r.lastWrite.IsZero() && now.Sub(r.lastWrite) < logEveryMs*time.Millisecond {
		return
	}

	// Copy before trimming/redacting because State contains shared slice backing arrays
	// that are also delivered to live subscribers.
	procCount := len(st.Processes)
	if procCount > logProcsMax {
		procCount = logProcsMax
	}
	if procCount > 0 {
		procs := make([]state.ProcInfo, procCount)
		copy(procs, st.Processes[:procCount])
		for i := range procs {
			procs[i].FullCommand = ""
		}
		st.Processes = procs
	}
	line, err := json.Marshal(st)
	if err != nil {
		r.lastError = err.Error()
		return
	}
	line = append(line, '\n')

	dir := logDir()
	if dir == "" {
		r.lastError = "cannot determine state directory"
		return
	}
	if r.file == nil || r.fileBytes+int64(len(line)) > logFileMaxBytes {
		if r.file != nil {
			if err := r.file.Close(); err != nil {
				r.lastError = err.Error()
				return
			}
			r.file = nil
			r.fileBytes = 0
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			r.lastError = err.Error()
			return
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			r.lastError = err.Error()
			return
		}
		if err := hardenLogPermissions(dir); err != nil {
			r.lastError = err.Error()
			return
		}
		name := logFilePrefix + now.Format("20060102-150405.000000000") + logFileSuffix
		f, err := os.OpenFile(
			filepath.Join(dir, name),
			os.O_CREATE|os.O_EXCL|os.O_WRONLY,
			0o600,
		)
		if err != nil {
			r.lastError = err.Error()
			return
		}
		r.file = f
		r.fileBytes = 0
	}
	n, err := r.file.Write(line)
	if err != nil {
		r.lastError = err.Error()
		_ = r.file.Close()
		r.file = nil
		r.fileBytes = 0
		return
	}
	r.fileBytes += int64(n)
	r.lastWrite = now
	r.lastError = ""
	if err := r.enforceBudgetLocked(dir, filepath.Base(r.file.Name())); err != nil {
		r.lastError = err.Error()
	}
}

// enforceBudgetLocked deletes the oldest logs until the directory fits the budget.
// Caller holds r.mu. The just-opened file is never deleted.
func (r *recorder) enforceBudgetLocked(dir, current string) error {
	names, total := scanLogs(dir)
	for _, n := range names {
		if total <= logDirMaxBytes {
			return nil
		}
		if n == current {
			continue
		}
		p := filepath.Join(dir, n)
		if info, err := os.Stat(p); err == nil {
			if err := os.Remove(p); err != nil {
				return fmt.Errorf("remove old log %s: %w", n, err)
			}
			total -= info.Size()
		}
	}
	if total > logDirMaxBytes {
		return fmt.Errorf("log directory remains over budget: %d bytes", total)
	}
	return nil
}
