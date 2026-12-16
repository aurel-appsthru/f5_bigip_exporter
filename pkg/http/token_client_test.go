package http

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/Haameed/f5_bigip_exporter/internal/utils"
)

// closeRecorder is a Client that records whether the response body was closed.
type closeRecorder struct {
	Client
	closed bool
}

type recordedBody struct {
	io.ReadCloser
	closed *bool
}

func (b recordedBody) Close() error {
	*b.closed = true
	return b.ReadCloser.Close()
}

func (c *closeRecorder) Do(req *http.Request) (*http.Response, error) {
	resp, err := c.Client.Do(req)
	if err != nil {
		return nil, err
	}
	resp.Body = recordedBody{resp.Body, &c.closed}
	return resp, nil
}

func TestGetClosesBody(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		wantErr bool
	}{
		{"200", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"kind":"test"}`))
		}, false},
		{"404", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"code":404}`, http.StatusNotFound)
		}, true},
		{"503", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"code":503}`, http.StatusServiceUnavailable)
		}, true},
		{"invalid JSON", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`<html>`))
		}, true},
		{"truncated body", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte(`{`))
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			tgt, err := url.Parse(srv.URL)
			if err != nil {
				t.Fatal(err)
			}

			hc := &closeRecorder{Client: srv.Client()}
			c := &F5TokenClient{tgt: *tgt, hc: hc, ctx: context.Background(), token: utils.TokenDetails{}}
			var obj struct {
				Kind string `json:"kind"`
			}
			err = c.Get("/mgmt/tm/test", &obj)
			if (err != nil) != tc.wantErr {
				t.Errorf("got error %v, want error: %v", err, tc.wantErr)
			}
			if !tc.wantErr && obj.Kind != "test" {
				t.Errorf("got kind %q, want %q", obj.Kind, "test")
			}
			if !hc.closed {
				t.Error("response body was not closed")
			}
		})
	}
}
