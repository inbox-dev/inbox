package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/inbox-dev/inbox/internal/workspace"
)

// Discover reads the live watcher endpoint descriptor from .inbox/state/api.json.
func Discover(paths workspace.Paths) (EndpointInfo, error) {
	raw, err := os.ReadFile(EndpointPath(paths))
	if err != nil {
		return EndpointInfo{}, err
	}
	var info EndpointInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return EndpointInfo{}, err
	}
	return info, nil
}

// Client talks to a running watcher over its advertised Unix socket or TCP endpoint.
type Client struct {
	info EndpointInfo
	http *http.Client
	base string
}

func NewClient(info EndpointInfo) *Client {
	if info.Transport == "unix" {
		return &Client{
			info: info,
			base: "http://inbox.local",
			http: &http.Client{
				Transport: &http.Transport{
					DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
						return (&net.Dialer{}).DialContext(ctx, "unix", info.Socket)
					},
				},
			},
		}
	}
	return &Client{
		info: info,
		base: strings.TrimRight(info.URL, "/"),
		http: &http.Client{},
	}
}

// StreamEvents subscribes to GET /v1/events and writes each event as one JSON line.
func (c *Client) StreamEvents(ctx context.Context, out io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/v1/events", nil)
	if err != nil {
		return err
	}
	if c.info.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.info.Token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("events stream failed with HTTP %d", resp.StatusCode)
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" {
			continue
		}
		if _, err := fmt.Fprintln(out, payload); err != nil {
			return err
		}
	}
	return scanner.Err()
}
