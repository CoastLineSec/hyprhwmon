package server

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

func TestRecorderWritesPrivateRedactedLogs(t *testing.T) {
	stateHome := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateHome)

	dir := logDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldLog := filepath.Join(dir, "metrics-old.jsonl")
	if err := os.WriteFile(oldLog, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	processes := make([]state.ProcInfo, 20)
	for i := range processes {
		processes[i] = state.ProcInfo{
			PID:         int32(i + 1),
			Command:     "process",
			FullCommand: "process --token secret",
		}
	}
	snapshot := state.State{Seq: 1, Processes: processes}

	var rec recorder
	rec.setEnabled(true)
	defer rec.close()
	rec.maybeWrite(snapshot)

	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := dirInfo.Mode().Perm(); got != 0o700 {
		t.Errorf("log directory mode=%#o, want 0700", got)
	}
	oldInfo, err := os.Stat(oldLog)
	if err != nil {
		t.Fatal(err)
	}
	if got := oldInfo.Mode().Perm(); got != 0o600 {
		t.Errorf("existing log mode=%#o, want 0600", got)
	}

	files, _ := scanLogs(dir)
	if len(files) != 2 {
		t.Fatalf("log files=%v, want existing and new log", files)
	}
	var newLog string
	for _, name := range files {
		if name != filepath.Base(oldLog) {
			newLog = filepath.Join(dir, name)
		}
	}
	info, err := os.Stat(newLog)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("new log mode=%#o, want 0600", got)
	}

	file, err := os.Open(newLog)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var recorded state.State
	if err := json.NewDecoder(bufio.NewReader(file)).Decode(&recorded); err != nil {
		t.Fatal(err)
	}
	if len(recorded.Processes) != logProcsMax {
		t.Fatalf("recorded process count=%d, want %d", len(recorded.Processes), logProcsMax)
	}
	for _, process := range recorded.Processes {
		if process.FullCommand != "" {
			t.Errorf("recorded full command was not redacted: %q", process.FullCommand)
		}
	}
	if snapshot.Processes[0].FullCommand == "" {
		t.Fatal("recorder mutated the live snapshot while redacting")
	}
	if status := rec.status(); status.Error != "" {
		t.Errorf("recorder status error=%q", status.Error)
	}
}
