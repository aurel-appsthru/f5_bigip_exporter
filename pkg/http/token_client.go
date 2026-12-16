package http

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/Haameed/f5_bigip_exporter/internal/utils"
)

type Client interface {
	Do(req *http.Request) (*http.Response, error)
}

type F5TokenClient struct {
	tgt   url.URL
	hc    Client
	ctx   context.Context
	token utils.TokenDetails
	limit limiter
}

func (c *F5TokenClient) newGetRequest(url string) (*http.Request, error) {
	r, err := http.NewRequestWithContext(c.ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	r.Header.Set("X-F5-Auth-Token", c.token.Token)
	return r, nil
}

func (c *F5TokenClient) Get(path string, obj any) error {
	u := c.tgt
	u.Path = path

	req, err := c.newGetRequest(u.String())
	if err != nil {
		return err
	}

	req = req.WithContext(c.ctx)

	// Hold the slot until the body has been read: the BIG-IP is busy with the
	// request until then.
	if err := c.limit.acquire(c.ctx); err != nil {
		return fmt.Errorf("waiting for a free request slot, Host: %v , (path: %q): %w", u.Host, path, err)
	}
	defer c.limit.release()

	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != 200 {
		return fmt.Errorf("response code was %d, expected 200, Host: %v , (path: %q)", resp.StatusCode, u.Host, path)
	}

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, obj)

}

func (c *F5TokenClient) String() string {
	return c.tgt.String()
}

func newBigIPTokenClient(ctx context.Context, tgt url.URL, hc Client, token utils.TokenDetails, limit limiter) (*F5TokenClient, error) {
	return &F5TokenClient{tgt, hc, ctx, token, limit}, nil
}
