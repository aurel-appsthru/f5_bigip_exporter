package probe

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/Haameed/f5_bigip_exporter/internal/config"
)

// fakeBigIP answers the iControl REST endpoints used by a probe and records
// the highest number of requests it had to serve at the same time.
type fakeBigIP struct {
	virtualServers, pools int

	inFlight, peak atomic.Int32
}

func (f *fakeBigIP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/mgmt/shared/authn/login" {
		_, _ = w.Write([]byte(`{"token":{"token":"test-token","timeout":1200}}`))
		return
	}

	n := f.inFlight.Add(1)
	defer f.inFlight.Add(-1)
	for {
		p := f.peak.Load()
		if n <= p || f.peak.CompareAndSwap(p, n) {
			break
		}
	}
	time.Sleep(2 * time.Millisecond) // let concurrent requests overlap

	_ = json.NewEncoder(w).Encode(f.response(r.URL.Path))
}

func (f *fakeBigIP) response(path string) any {
	type object = map[string]any
	nested := func(entries object) object {
		return object{"nestedStats": object{"entries": entries}}
	}

	switch {
	case path == "/mgmt/tm/ltm/virtual":
		items := []object{}
		for i := range f.virtualServers {
			items = append(items, object{
				"name":      fmt.Sprintf("vs%d", i),
				"partition": "Common",
				"selfLink":  fmt.Sprintf("https://localhost/mgmt/tm/ltm/virtual/~Common~vs%d?ver=17.1.0", i),
			})
		}
		return object{"items": items}
	case strings.HasPrefix(path, "/mgmt/tm/ltm/virtual/") && strings.HasSuffix(path, "/stats"):
		return object{"entries": object{path: nested(object{})}}
	case path == "/mgmt/tm/ltm/pool/stats":
		entries := object{}
		for i := range f.pools {
			name := fmt.Sprintf("/Common/pool%d", i)
			entries[name] = nested(object{"tmName": object{"description": name}})
		}
		return object{"entries": entries}
	case strings.HasPrefix(path, "/mgmt/tm/ltm/pool/") && strings.HasSuffix(path, "/members"):
		return object{"items": []object{{"name": "member:80", "state": "up", "session": "monitor-enabled"}}}
	default:
		return object{}
	}
}

// labelValues returns the distinct values of a label of a metric.
func labelValues(t *testing.T, c prometheus.Collector, metric, label string) map[string]bool {
	t.Helper()
	registry := prometheus.NewRegistry()
	registry.MustRegister(c)
	families, err := registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]bool{}
	for _, family := range families {
		if family.GetName() != metric {
			continue
		}
		for _, m := range family.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == label {
					values[l.GetValue()] = true
				}
			}
		}
	}
	return values
}

// Two simultaneous scrapes of one BIG-IP must stay within the limit together,
// and each must still return every virtual server and every pool.
func TestProbeConcurrencyLimit(t *testing.T) {
	const limit = 3
	bigIP := &fakeBigIP{virtualServers: 40, pools: 30}
	srv := httptest.NewTLSServer(bigIP)
	defer srv.Close()

	cfg := config.BigIpExporterConfig{
		AuthKeys:              config.AuthKeys{config.Target(srv.URL): {UserName: "test", Password: "test"}},
		ScrapeTimeout:         30,
		TLSInsecure:           true,
		MaxConcurrentRequests: limit,
	}

	collectors := []*Collector{{}, {}}
	var wg sync.WaitGroup
	for _, c := range collectors {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.Probe(context.Background(), map[string]string{"target": srv.URL}, srv.Client(), cfg); err != nil {
				t.Errorf("probe failed: %v", err)
			}
		}()
	}
	wg.Wait()

	if peak := bigIP.peak.Load(); peak > limit {
		t.Errorf("BIG-IP served up to %d requests at once, limit is %d", peak, limit)
	}
	for i, c := range collectors {
		for _, tc := range []struct {
			metric, label string
			want          int
		}{
			{"bigip_virtual_server_requests_total", "vs_name", bigIP.virtualServers},
			{"bigip_pool_requests_total", "pool", bigIP.pools},
			{"bigip_pool_member_state", "pool", bigIP.pools},
		} {
			if got := len(labelValues(t, c, tc.metric, tc.label)); got != tc.want {
				t.Errorf("scrape %d: %s has %d distinct %s values, want %d", i, tc.metric, got, tc.label, tc.want)
			}
		}
	}
}
