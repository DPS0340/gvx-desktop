package buildhist

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/protobuf/encoding/protowire"
)

// The methods the package calls.
const (
	methodListen = "/moby.buildkit.v1.Control/ListenBuildHistory"
	methodUpdate = "/moby.buildkit.v1.Control/UpdateBuildHistory"
	methodStatus = "/moby.buildkit.v1.Control/Status"
	methodRead   = "/containerd.services.content.v1.Content/Read"
)

// History lists the builds the daemon keeps, the newest first.
func (c *Client) History(ctx context.Context) ([]Record, error) {
	var out []Record
	err := c.stream(ctx, methodListen, historyRequest("", false, true), func(msg []byte) error {
		ev, err := decodeEvent(msg)
		if err != nil {
			return err
		}
		if ev.Type != EventDeleted && ev.Record.Ref != "" {
			out = append(out, ev.Record)
		}
		return nil
	})
	SortRecords(out)
	return out, err
}

// SortRecords puts records the newest first.
func SortRecords(recs []Record) {
	slices.SortStableFunc(recs, func(a, b Record) int { return b.CreatedAt.Compare(a.CreatedAt) })
}

// Listen tells each of every build the daemon keeps and then of each that
// starts, ends, or leaves its history, until ctx is done or the daemon
// goes.
func (c *Client) Listen(ctx context.Context, each func(Event)) error {
	return c.stream(ctx, methodListen, historyRequest("", false, false), func(msg []byte) error {
		ev, err := decodeEvent(msg)
		if err != nil {
			return err
		}
		if ev.Record.Ref != "" {
			each(ev)
		}
		return nil
	})
}

// Status tells each of the progress of the build ref: all of it at once
// for one that has ended, and part by part for one that runs, until it
// ends.
func (c *Client) Status(ctx context.Context, ref string, each func(Status)) error {
	return c.stream(ctx, methodStatus, stringRequest(1, ref), func(msg []byte) error {
		s, err := decodeStatus(msg)
		if err != nil {
			return err
		}
		each(s)
		return nil
	})
}

// errTooLarge is a blob larger than its reader takes.
var errTooLarge = errors.New("buildkit: blob too large")

// Blob reads what the daemon keeps under a digest, up to limit bytes.
func (c *Client) Blob(ctx context.Context, digest string, limit int64) ([]byte, error) {
	var buf bytes.Buffer
	err := c.stream(ctx, methodRead, stringRequest(1, digest), func(msg []byte) error {
		return fields(msg, func(num protowire.Number, _ uint64, data []byte) error {
			if num == 2 {
				if int64(buf.Len()+len(data)) > limit {
					return errTooLarge
				}
				buf.Write(data)
			}
			return nil
		})
	})
	return buf.Bytes(), err
}

// Delete takes the build ref out of the daemon's history.
func (c *Client) Delete(ctx context.Context, ref string) error {
	req := stringRequest(1, ref)
	req = protowire.AppendVarint(protowire.AppendTag(req, 3, protowire.VarintType), 1)
	_, err := c.call(ctx, methodUpdate, req)
	return err
}

// What a detail reads at most of each blob.
const (
	maxTrace      = 64 << 20
	maxProvenance = 16 << 20
	maxFailure    = 4 << 20
)

// Detail is what there is to show of one build beyond its record.
type Detail struct {
	Ref        string      `json:"ref"`
	Generation int         `json:"generation"`
	Progress   Progress    `json:"progress"`
	Spans      []Span      `json:"spans,omitempty"`
	Provenance *Provenance `json:"provenance,omitempty"`
	Failure    *Failure    `json:"failure,omitempty"`
	// Notes are what could not be read, each in a line.
	Notes []string `json:"notes,omitempty"`
}

// Detail reads a build that has ended: its steps and their output, its
// trace, its provenance, and why it failed. What cannot be read of these is
// left out and told of in the notes; the steps are what it fails without.
func (c *Client) Detail(ctx context.Context, rec Record) (Detail, error) {
	d := Detail{Ref: rec.Ref, Generation: rec.Generation}
	var f Folder
	if err := c.Status(ctx, rec.Ref, f.Add); err != nil {
		return d, err
	}
	d.Progress = f.Progress()
	note := func(what string, err error) { d.Notes = append(d.Notes, fmt.Sprintf("%s: %v", what, err)) }
	if rec.Trace != nil {
		if data, err := c.Blob(ctx, rec.Trace.Digest, maxTrace); err != nil {
			note("trace", err)
		} else if spans, err := ParseTrace(bytes.NewReader(data)); err != nil && len(spans) == 0 {
			note("trace", err)
		} else {
			d.Spans = spans
		}
	}
	if desc := rec.provenance(); desc != nil {
		if data, err := c.Blob(ctx, desc.Digest, maxProvenance); err != nil {
			note("provenance", err)
		} else if p, err := ParseProvenance(data); err != nil {
			note("provenance", err)
		} else {
			d.Provenance = &p
		}
	}
	if rec.ExternalError != nil {
		if data, err := c.Blob(ctx, rec.ExternalError.Digest, maxFailure); err != nil {
			note("error", err)
		} else if fail, err := ParseFailure(data); err != nil {
			note("error", err)
		} else {
			d.Failure = &fail
		}
	}
	return d, ctx.Err()
}
