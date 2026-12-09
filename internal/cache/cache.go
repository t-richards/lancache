// Package cache keeps copies of upstream files on disk, downloading each one
// the first time it's asked for.
package cache

import (
	"context"
	"strconv"
	"time"

	"golang.org/x/sync/singleflight"
)

// Status says how a request for a file was satisfied.
type Status int

const (
	// Unknown is the zero value: nothing set the status.
	Unknown Status = iota
	// Hit means the file was already on disk.
	Hit
	// Miss means this request downloaded the file.
	Miss
	// Coalesced means the file was missing, and this request waited on another
	// request's download rather than starting its own.
	Coalesced
)

func (s Status) String() string {
	switch s {
	case Hit:
		return "hit"
	case Miss:
		return "miss"
	case Coalesced:
		return "coalesced"
	case Unknown:
		return "unknown"
	}

	return "Status(" + strconv.Itoa(int(s)) + ")"
}

// Result describes what Get did, for the caller to log and count.
type Result struct {
	Status Status
	// Path is the file on disk. It only exists if Get returned no error.
	Path string
	// Bytes is the file's size for a hit, the bytes downloaded for a miss, and
	// zero for a coalesced request.
	Bytes int64
	// Copy and Finalize are how long a miss spent writing the file. See Written.
	Copy     time.Duration
	Finalize time.Duration
}

// Cache serves files from a Store, filling it from an Upstream.
type Cache struct {
	store    *Store
	upstream *Upstream
	flights  singleflight.Group
}

// New returns a cache that keeps its files in store and fetches missing ones
// from upstream.
func New(store *Store, upstream *Upstream) *Cache {
	return &Cache{store: store, upstream: upstream}
}

// Get makes sure the file for key is on disk, downloading it from url if it
// isn't, once however many requests ask for it at the same time.
//
// The result's Status is set even when Get fails.
func (c *Cache) Get(ctx context.Context, key, url string) (Result, error) {
	path := c.store.Path(key)

	size, ok := c.store.Lookup(key)
	if ok {
		return Result{Status: Hit, Path: path, Bytes: size}, nil
	}

	// Detached so a disconnecting client can't abort a download others need.
	ctx = context.WithoutCancel(ctx)
	res := Result{Status: Coalesced, Path: path}

	// Only the request that leads the flight runs this.
	_, err, _ := c.flights.Do(path, func() (any, error) {
		// A flight for this key may have finished between our Lookup and Do.
		// It renamed its file into place before leaving the group, so look again.
		size, ok := c.store.Lookup(key)
		if ok {
			res.Status, res.Bytes = Hit, size

			return nil, nil
		}

		res.Status = Miss

		written, err := c.download(ctx, key, url)
		res.Bytes, res.Copy, res.Finalize = written.Bytes, written.Copy, written.Finalize

		return nil, err
	})

	return res, err
}

func (c *Cache) download(ctx context.Context, key, url string) (Written, error) {
	body, err := c.upstream.Open(ctx, url)
	if err != nil {
		return Written{}, err
	}

	defer func() { _ = body.Close() }()

	return c.store.Write(key, body)
}
