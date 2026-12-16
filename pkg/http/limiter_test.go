package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Haameed/f5_bigip_exporter/internal/utils"
)

func newTestClient(t *testing.T, ctx context.Context, srv *httptest.Server, limit int) *F5TokenClient {
	t.Helper()
	tgt, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	c, err := newBigIPTokenClient(ctx, *tgt, srv.Client(), utils.TokenDetails{}, globalLimiterCache.get(srv.URL, limit))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A request waiting for a slot must give up when its context is canceled,
// without reaching the BIG-IP and without keeping the slot.
func TestGetCanceledWhileWaiting(t *testing.T) {
	var requests atomic.Int32
	started := make(chan struct{}, 3)
	unblock := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		started <- struct{}{}
		<-unblock
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	get := func(ctx context.Context) <-chan error {
		// One client per request, as with separate scrapes of one target.
		c := newTestClient(t, ctx, srv, 1)
		errc := make(chan error, 1)
		go func() {
			var obj map[string]any
			errc <- c.Get("/mgmt/tm/test", &obj)
		}()
		return errc
	}

	first := get(context.Background())
	<-started

	ctx, cancel := context.WithCancel(context.Background())
	second := get(ctx)
	select {
	case <-started:
		t.Error("second request reached the server while the only slot was taken")
	case err := <-second:
		t.Errorf("second request returned before cancellation: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-second:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("got error %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("canceled request is still waiting")
	}

	close(unblock)
	if err := <-first; err != nil {
		t.Errorf("first request failed: %v", err)
	}
	if err := <-get(context.Background()); err != nil {
		t.Errorf("request after cancellation failed: %v", err)
	}
	if n := requests.Load(); n != 2 {
		t.Errorf("server received %d requests, want 2", n)
	}
}

// Canceling a request that is already in flight must free its slot.
func TestGetCanceledInFlightFreesSlot(t *testing.T) {
	started := make(chan struct{}, 1)
	var block atomic.Bool
	block.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if block.Load() {
			started <- struct{}{}
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		var obj map[string]any
		errc <- newTestClient(t, ctx, srv, 1).Get("/mgmt/tm/test", &obj)
	}()
	<-started
	block.Store(false)
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Errorf("got error %v, want context.Canceled", err)
	}

	ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var obj map[string]any
	if err := newTestClient(t, ctx, srv, 1).Get("/mgmt/tm/test", &obj); err != nil {
		t.Errorf("slot was not freed: %v", err)
	}
}

func TestLimiterCache(t *testing.T) {
	lc := &limiterCache{limiters: make(map[string]limiter)}
	a := lc.get("https://a", 2)
	if cap(a) != 2 {
		t.Errorf("got %d slots, want 2", cap(a))
	}
	if lc.get("https://a", 2) != a {
		t.Error("clients of the same target must share a limiter")
	}
	if lc.get("https://b", 2) == a {
		t.Error("different targets must not share a limiter")
	}
	if lc.get("https://a", 0) != nil {
		t.Error("0 must mean no limit")
	}
}
