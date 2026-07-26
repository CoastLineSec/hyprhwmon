package collect

import (
	"os"
	"strconv"
	"sync"
	"testing"
)

func TestUsernameCacheConcurrent(t *testing.T) {
	collector := NewProcCollector()
	pid := strconv.Itoa(os.Getpid())

	const workers = 32
	var wg sync.WaitGroup
	errs := make(chan string, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if name := collector.username(pid); name == "" {
				errs <- "username lookup returned empty"
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestProcessStartTicks(t *testing.T) {
	ticks, ok := ProcessStartTicks(int32(os.Getpid()))
	if !ok || ticks == 0 {
		t.Fatalf("current process start ticks unavailable: ticks=%d ok=%v", ticks, ok)
	}
	if _, ok := ProcessStartTicks(-1); ok {
		t.Fatal("invalid pid unexpectedly returned a process identity")
	}
}
