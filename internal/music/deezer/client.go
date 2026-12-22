// Package deezer implements music.Catalog with Deezer's public API (no key; 30-second previews).
package deezer

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"zencial/internal/core"
	"zencial/internal/music"
)

type Client struct{}

var _ music.Catalog = Client{}

var httpc = &http.Client{Timeout: 5 * time.Second}

type track struct {
	ID      int64  `json:"id"`
	Title   string `json:"title"`
	Preview string `json:"preview"`
	Artist  struct {
		Name string `json:"name"`
	} `json:"artist"`
	Album struct {
		Cover string `json:"cover_medium"`
	} `json:"album"`
}

func (t track) ref() core.Track {
	return core.Track{ID: fmt.Sprint(t.ID), Title: t.Title, Artist: t.Artist.Name, Cover: t.Album.Cover}
}

// get reads a Deezer API response, which reports errors as {"error": …} with status 200.
func get(ctx context.Context, path string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.deezer.com"+path, nil)
	if err != nil {
		return err
	}
	res, err := httpc.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("deezer %s: %s", path, res.Status)
	}
	var body struct {
		Error *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	raw := json.RawMessage{}
	if err := json.NewDecoder(res.Body).Decode(&raw); err != nil {
		return err
	}
	if json.Unmarshal(raw, &body); body.Error != nil {
		if body.Error.Code == 800 { // "no data"
			return core.ErrNotFound
		}
		return fmt.Errorf("deezer %s: error %d", path, body.Error.Code)
	}
	return json.Unmarshal(raw, v)
}

func (Client) Search(ctx context.Context, q string) ([]core.Track, error) {
	var res struct{ Data []track }
	if err := get(ctx, "/search/track?limit=20&q="+url.QueryEscape(q), &res); err != nil {
		return nil, err
	}
	out := make([]core.Track, 0, len(res.Data))
	for _, t := range res.Data {
		if t.Preview != "" { // some tracks have no preview in every country
			out = append(out, t.ref())
		}
	}
	return out, nil
}

func (Client) track(ctx context.Context, id string) (track, error) {
	var t track
	if id == "" || len(id) > 20 || strings.Trim(id, "0123456789") != "" {
		return t, core.ErrNotFound
	}
	err := get(ctx, "/track/"+id, &t)
	if err == nil && t.Preview == "" {
		err = core.ErrNotFound
	}
	return t, err
}

func (c Client) Track(ctx context.Context, id string) (core.Track, error) {
	t, err := c.track(ctx, id)
	return t.ref(), err
}

func (c Client) Preview(ctx context.Context, id string) (string, error) {
	t, err := c.track(ctx, id)
	return t.Preview, err
}
