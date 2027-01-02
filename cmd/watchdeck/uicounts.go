package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
	"github.com/Panda-Taps-LLC/watchdeck/internal/uistate"
)

// uiCountsTimeout bounds `watchdeck ui --counts` after the health probe.
const uiCountsTimeout = 3 * time.Second

// uiCounts is `watchdeck ui --counts`: GET /api/counts of the running
// dashboard as one JSON line, with "running" added. It starts nothing. The
// macOS app polls it, so that the app itself never handles the token to
// count: uistate.Running sends it only to a server that proved it has it.
func uiCounts(ctx context.Context, hp paths.Paths, stdout, stderr io.Writer) int {
	inst, err := uistate.Running(ctx, hp)
	if errors.Is(err, uistate.ErrNotRunning) {
		fmt.Fprintln(stdout, `{"running":false}`)
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, "watchdeck ui:", err)
		return 1
	}
	out, err := fetchCounts(ctx, inst)
	if err != nil {
		fmt.Fprintln(stderr, "watchdeck ui: counts:", err)
		return 1
	}
	b, err := json.Marshal(out)
	if err != nil {
		fmt.Fprintln(stderr, "watchdeck ui: counts:", err)
		return 1
	}
	fmt.Fprintf(stdout, "%s\n", b)
	return 0
}

func fetchCounts(ctx context.Context, inst uistate.Instance) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, uiCountsTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uistate.BaseURL(inst.State.Port)+"api/counts", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+inst.Token)
	// Never a proxy, never a redirect: the bearer goes to 127.0.0.1 only.
	c := &http.Client{
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("the running dashboard (%s) is older than this command; restart it with: watchdeck ui --stop && watchdeck", inst.Status.Version)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the dashboard answered %d", resp.StatusCode)
	}
	var counts map[string]int
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&counts); err != nil {
		return nil, err
	}
	out := map[string]any{"running": true}
	for k, v := range counts {
		out[k] = v
	}
	return out, nil
}
