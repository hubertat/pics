package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/hubertat/pics"
)

// Collections lists the collections on the server.
func (c *Client) Collections(ctx context.Context) ([]pics.CollectionInfo, error) {
	return getJSON[[]pics.CollectionInfo](ctx, c, "/api/v1/collections", nil)
}

// Days lists the days of a collection, or all of them for "".
func (c *Client) Days(ctx context.Context, collection string) ([]pics.DayInfo, error) {
	return getJSON[[]pics.DayInfo](ctx, c, "/api/v1/days", url.Values{"collection": {collection}})
}

// Day reads a day.
func (c *Client) Day(ctx context.Context, path string) (pics.Day, error) {
	return getJSON[pics.Day](ctx, c, "/api/v1/days/"+path, nil)
}

// Captures finds captures; a Limit of 0 means the server's 200.
func (c *Client) Captures(ctx context.Context, q pics.Query) ([]pics.Hit, error) {
	p := url.Values{"collection": {q.Collection}, "tag": {q.Tag}, "offset": {strconv.Itoa(q.Offset)}}
	if q.Rating != nil {
		p.Set("rating", string(*q.Rating))
		if *q.Rating == pics.Unrated {
			p.Set("rating", "none")
		}
	}
	if q.Limit != 0 {
		p.Set("limit", strconv.Itoa(q.Limit))
	}
	return getJSON[[]pics.Hit](ctx, c, "/api/v1/captures", p)
}

// Tags lists the tags.
func (c *Client) Tags(ctx context.Context) ([]pics.TagCount, error) {
	return getJSON[[]pics.TagCount](ctx, c, "/api/v1/tags", nil)
}

// SetRating is as on *App.
func (c *Client) SetRating(ctx context.Context, day, key string, r pics.Rating) (pics.Capture, error) {
	return c.save(ctx, http.MethodPut, "/api/v1/rating/"+day+"/"+key, map[string]pics.Rating{"rating": r})
}

// EditTags is as on *App.
func (c *Client) EditTags(ctx context.Context, day, key string, add, remove []string) (pics.Capture, error) {
	return c.save(ctx, http.MethodPost, "/api/v1/tags/"+day+"/"+key, map[string][]string{"add": add, "remove": remove})
}

// save sends a change and returns the saved capture, also with ErrIndex.
func (c *Client) save(ctx context.Context, method, path string, change any) (pics.Capture, error) {
	var v struct {
		Capture pics.Capture
		Warning string
	}
	if _, err := c.sendJSON(ctx, method, path, change, &v); err != nil {
		return pics.Capture{}, err
	}
	return v.Capture, indexWarning(v.Warning)
}

// Preview returns an upright JPEG of a photo, see archive.Preview.
func (c *Client) Preview(ctx context.Context, path string, max int) ([]byte, error) {
	resp, err := c.send(ctx, http.MethodGet, "/api/v1/preview/"+path, url.Values{"max": {strconv.Itoa(max)}}, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxPreview+1))
	switch {
	case err != nil:
		return nil, offline(ctx, err)
	case len(b) > maxPreview:
		return nil, fmt.Errorf("server: preview of more than %d MiB", maxPreview>>20)
	}
	return b, nil
}

// Original opens an archived file.
func (c *Client) Original(ctx context.Context, path string) (io.ReadCloser, error) {
	resp, err := c.send(ctx, http.MethodGet, "/file/"+path, nil, nil)
	if err != nil {
		return nil, err
	}
	return original{resp.Body, ctx}, nil
}

// original marks a download that breaks off with ErrOffline.
type original struct {
	io.ReadCloser
	ctx context.Context
}

func (o original) Read(p []byte) (int, error) {
	n, err := o.ReadCloser.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		err = offline(o.ctx, err)
	}
	return n, err
}
