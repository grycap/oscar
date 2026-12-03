package inferencemesh

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSaturationSignals(t *testing.T) {
	for _, tc := range []struct {
		raw string
		n   int
		ok  bool
	}{
		{"vllm:num_requests_waiting 0\nvllm:num_requests_running{engine=\"0\",model=\"a b\"} 2 123", 2, true},
		{"vllm:num_requests_waiting 0", 0, false},
		{"vllm:num_requests_waiting 1\nvllm:num_requests_running 0", 0, false},
		{"vllm:num_requests_waiting 0\nvllm:num_requests_running NaN", 0, false},
		{"vllm:num_requests_waiting 0\nvllm:num_requests_running 0\nvllm:kv_cache_usage_perc 0.99", 0, false},
	} {
		if got, ok := readLoad(strings.NewReader(tc.raw)); got != tc.n || ok != tc.ok {
			t.Errorf("readLoad(%q) = %d,%t", tc.raw, got, ok)
		}
	}
}

func TestConcurrentAdmission(t *testing.T) {
	p := pool{slots: 3, ready: map[string]sample{
		"stale": {0, time.Now().Add(-2 * ttl)}, "idle": {0, time.Now()}, "full": {3, time.Now()},
	}, flights: make(map[string]int)}
	var admitted atomic.Int32
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if addr, _ := p.choose(true); addr != "" {
				if addr != "idle" {
					t.Errorf("selected %s", addr)
				}
				admitted.Add(1)
			}
		}()
	}
	wg.Wait()
	if admitted.Load() != 3 {
		t.Fatalf("admitted %d requests for three slots", admitted.Load())
	}
	p.release("idle")
	if _, free := p.choose(false); free != 1 {
		t.Errorf("free slots after completion: %d", free)
	}
}

func TestExternallyBusyWorker(t *testing.T) {
	p := pool{slots: 2, ready: map[string]sample{"worker": {1, time.Now()}}, flights: make(map[string]int)}
	if addr, _ := p.choose(true); addr != "worker" {
		t.Fatal("one slot should remain")
	}
	if addr, _ := p.choose(true); addr != "" {
		t.Fatal("external work and local reservation exhaust both slots")
	}
}
