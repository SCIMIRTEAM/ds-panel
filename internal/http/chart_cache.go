package httpapi

import (
	"sync"
	"time"

	"ds-panel/internal/upstream"
)

const chartCapacity = 256
const chartCacheTTL = 20 * time.Second

type chartSnap struct {
	points  []upstream.MetricPoint
	unit    string
	until   time.Time
	touched uint64
}

type chartStore struct {
	mu   sync.Mutex
	tick uint64
	mem  map[string]chartSnap
}

var instanceCharts = &chartStore{mem: map[string]chartSnap{}}

func (c *chartStore) get(key string, now time.Time) ([]upstream.MetricPoint, string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.mem[key]
	if !ok || !now.Before(s.until) {
		if ok {
			delete(c.mem, key)
		}
		return nil, "", false
	}
	c.tick++
	s.touched = c.tick
	c.mem[key] = s
	return s.points, s.unit, true
}

func (c *chartStore) put(key string, points []upstream.MetricPoint, unit string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tick++
	c.mem[key] = chartSnap{points: points, unit: unit, until: now.Add(chartCacheTTL), touched: c.tick}
	if len(c.mem) > chartCapacity {
		oldest := ""
		min := c.tick + 1
		for k, s := range c.mem {
			if !now.Before(s.until) {
				delete(c.mem, k)
			} else if s.touched < min {
				min, oldest = s.touched, k
			}
		}
		if oldest != "" {
			delete(c.mem, oldest)
		}
	}
}
