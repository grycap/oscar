package inferencemesh

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	interval = 250 * time.Millisecond
	probe    = 800 * time.Millisecond
	ttl      = 2 * time.Second
)

type sample struct {
	running int
	at      time.Time
}

type pool struct {
	mu      sync.Mutex
	slots   int
	ready   map[string]sample
	flights map[string]int
}

func (p *pool) choose(reserve bool) (string, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	best, most, total := "", 0, 0
	for addr, s := range p.ready {
		if time.Since(s.at) >= ttl {
			continue
		}
		// Gauges can include work from other clients. Don't assume outstanding
		// reservations are already reflected in the last backend sample.
		free := p.slots - s.running - p.flights[addr]
		if free > 0 {
			total += free
			if free > most || (free == most && addr < best) {
				best, most = addr, free
			}
		}
	}
	if reserve && best != "" {
		p.flights[best]++
	}
	return best, total
}

func (p *pool) release(addr string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.flights[addr]--
	if p.flights[addr] == 0 {
		delete(p.flights, addr)
	}
}

// Missing, malformed or unsupported metrics must not look like an idle worker.
func readLoad(r io.Reader) (int, bool) {
	values := map[string]float64{}
	limited := &io.LimitedReader{R: r, N: (2 << 20) + 1}
	s := bufio.NewScanner(limited)
	for s.Scan() {
		line := s.Text()
		if !strings.HasPrefix(line, "vllm:") {
			continue
		}
		name, _, _ := strings.Cut(line, "{")
		var tail string
		if name == line {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			name, tail = fields[0], fields[1]
		} else {
			end := strings.LastIndexByte(line, '}')
			if end < 0 {
				return 0, false
			}
			tail = line[end+1:]
		}
		switch name {
		case "vllm:num_requests_running", "vllm:num_requests_waiting", "vllm:kv_cache_usage_perc":
			fields := strings.Fields(tail)
			if len(fields) == 0 {
				return 0, false
			}
			n, err := strconv.ParseFloat(fields[0], 64)
			if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > 1e9 {
				return 0, false
			}
			if name == "vllm:kv_cache_usage_perc" {
				values[name] = max(values[name], n)
			} else {
				values[name] += n
			}
		}
	}
	active, a := values["vllm:num_requests_running"]
	wait, b := values["vllm:num_requests_waiting"]
	return int(math.Ceil(active)), limited.N > 0 && s.Err() == nil && a && b && wait == 0 && values["vllm:kv_cache_usage_perc"] < .95
}

func (p *pool) refresh(ctx context.Context, client *http.Client, host string, port int) {
	ctx, cancel := context.WithTimeout(ctx, probe)
	defer cancel()
	ips, _ := net.DefaultResolver.LookupHost(ctx, host)
	sort.Strings(ips)
	next := make(map[string]sample)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, ip := range ips {
		addr := net.JoinHostPort(ip, strconv.Itoa(port))
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("http://%s/metrics", addr), nil)
			if err != nil {
				return
			}
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return
			}
			running, ok := readLoad(resp.Body)
			if ok {
				mu.Lock()
				next[addr] = sample{running, time.Now()}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	p.mu.Lock()
	p.ready = next
	p.mu.Unlock()
}
