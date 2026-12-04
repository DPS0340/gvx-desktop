package buildhist

import (
	"errors"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

// The messages of BuildKit's control API and containerd's content API that
// the package uses, by the numbers of their fields in
// api/services/control/control.proto and services/content/v1/content.proto.

// Descriptor names a blob the daemon keeps.
type Descriptor struct {
	MediaType   string            `json:"mediaType,omitempty"`
	Digest      string            `json:"digest,omitempty"`
	Size        int64             `json:"size,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// Exporter is where a build's result went, and how.
type Exporter struct {
	Type  string            `json:"type"`
	Attrs map[string]string `json:"attrs,omitempty"`
}

// ResultInfo is what a build made, for one platform or for all of them.
type ResultInfo struct {
	Result       *Descriptor          `json:"result,omitempty"`
	Attestations []Descriptor         `json:"attestations,omitempty"`
	Results      map[int64]Descriptor `json:"results,omitempty"`
}

// Record is a build as the daemon's history keeps it.
type Record struct {
	Ref              string                `json:"ref"`
	Frontend         string                `json:"frontend,omitempty"`
	FrontendAttrs    map[string]string     `json:"frontendAttrs,omitempty"`
	Exporters        []Exporter            `json:"exporters,omitempty"`
	ErrorCode        int                   `json:"errorCode,omitempty"`
	Error            string                `json:"error,omitempty"`
	CreatedAt        time.Time             `json:"createdAt"`
	CompletedAt      time.Time             `json:"completedAt,omitzero"`
	Logs             *Descriptor           `json:"logs,omitempty"`
	ExporterResponse map[string]string     `json:"exporterResponse,omitempty"`
	Result           *ResultInfo           `json:"result,omitempty"`
	Results          map[string]ResultInfo `json:"results,omitempty"`
	Generation       int                   `json:"generation,omitempty"`
	Trace            *Descriptor           `json:"trace,omitempty"`
	Pinned           bool                  `json:"pinned,omitempty"`
	CachedSteps      int                   `json:"cachedSteps"`
	TotalSteps       int                   `json:"totalSteps"`
	CompletedSteps   int                   `json:"completedSteps"`
	ExternalError    *Descriptor           `json:"externalError,omitempty"`
	Warnings         int                   `json:"warnings,omitempty"`
}

// EventType says what happened to a build.
type EventType int

// What happened to a build, as BuildHistoryEventType has it.
const (
	EventStarted EventType = iota
	EventComplete
	EventDeleted
)

// Event is a build that started, ended, or left the history.
type Event struct {
	Type   EventType
	Record Record
}

// Vertex is a step of a build.
type Vertex struct {
	Digest    string    `json:"digest"`
	Inputs    []string  `json:"inputs,omitempty"`
	Name      string    `json:"name"`
	Cached    bool      `json:"cached,omitempty"`
	Started   time.Time `json:"started,omitzero"`
	Completed time.Time `json:"completed,omitzero"`
	Error     string    `json:"error,omitempty"`
	Group     string    `json:"group,omitempty"` // the name of its progress group
}

// VertexStatus is how far a part of a step is: a layer it pulls, say.
type VertexStatus struct {
	ID        string    `json:"id"`
	Vertex    string    `json:"vertex"`
	Name      string    `json:"name,omitempty"`
	Current   int64     `json:"current,omitempty"`
	Total     int64     `json:"total,omitempty"`
	Timestamp time.Time `json:"timestamp,omitzero"`
	Started   time.Time `json:"started,omitzero"`
	Completed time.Time `json:"completed,omitzero"`
}

// VertexLog is output of a step.
type VertexLog struct {
	Vertex    string    `json:"vertex"`
	Timestamp time.Time `json:"timestamp,omitzero"`
	Stream    int       `json:"stream,omitempty"`
	Data      []byte    `json:"data"`
}

// VertexWarning is what the daemon warns of in a step.
type VertexWarning struct {
	Vertex string   `json:"vertex"`
	Level  int      `json:"level,omitempty"`
	Short  string   `json:"short"`
	Detail []string `json:"detail,omitempty"`
	URL    string   `json:"url,omitempty"`
}

// Status is a part of a build's progress: what changed of its steps.
type Status struct {
	Vertexes []Vertex
	Statuses []VertexStatus
	Logs     []VertexLog
	Warnings []VertexWarning
}

var errProto = errors.New("buildkit: malformed message")

// fields calls each with every field of a message: its number, and its
// value as a number (varint, fixed) or as bytes.
func fields(b []byte, each func(num protowire.Number, v uint64, data []byte) error) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return errProto
		}
		b = b[n:]
		var v uint64
		var data []byte
		switch typ {
		case protowire.VarintType:
			v, n = protowire.ConsumeVarint(b)
		case protowire.Fixed32Type:
			var x uint32
			x, n = protowire.ConsumeFixed32(b)
			v = uint64(x)
		case protowire.Fixed64Type:
			v, n = protowire.ConsumeFixed64(b)
		case protowire.BytesType:
			data, n = protowire.ConsumeBytes(b)
		default:
			n = protowire.ConsumeFieldValue(num, typ, b)
		}
		if n < 0 {
			return errProto
		}
		b = b[n:]
		if err := each(num, v, data); err != nil {
			return err
		}
	}
	return nil
}

// decodeTime reads a google.protobuf.Timestamp.
func decodeTime(b []byte) (time.Time, error) {
	var sec, nsec int64
	err := fields(b, func(num protowire.Number, v uint64, _ []byte) error {
		switch num {
		case 1:
			sec = int64(v)
		case 2:
			nsec = int64(v)
		}
		return nil
	})
	if err != nil || (sec == 0 && nsec == 0) {
		return time.Time{}, err
	}
	return time.Unix(sec, nsec), nil
}

// decodeEntry reads an entry of a map whose keys are strings or numbers.
func decodeEntry(b []byte) (key string, num int64, value []byte, err error) {
	err = fields(b, func(n protowire.Number, v uint64, data []byte) error {
		switch n {
		case 1:
			key, num = string(data), int64(v)
		case 2:
			value = data
		}
		return nil
	})
	return key, num, value, err
}

func putString(m *map[string]string, b []byte) error {
	k, _, v, err := decodeEntry(b)
	if err != nil {
		return err
	}
	if *m == nil {
		*m = map[string]string{}
	}
	(*m)[k] = string(v)
	return nil
}

func decodeDescriptor(b []byte) (Descriptor, error) {
	var d Descriptor
	err := fields(b, func(num protowire.Number, v uint64, data []byte) error {
		switch num {
		case 1:
			d.MediaType = string(data)
		case 2:
			d.Digest = string(data)
		case 3:
			d.Size = int64(v)
		case 5:
			return putString(&d.Annotations, data)
		}
		return nil
	})
	return d, err
}

func decodeResultInfo(b []byte) (ResultInfo, error) {
	var r ResultInfo
	err := fields(b, func(num protowire.Number, _ uint64, data []byte) error {
		switch num {
		case 1:
			d, err := decodeDescriptor(data)
			r.Result = &d
			return err
		case 2:
			d, err := decodeDescriptor(data)
			r.Attestations = append(r.Attestations, d)
			return err
		case 3:
			_, at, v, err := decodeEntry(data)
			if err != nil {
				return err
			}
			d, err := decodeDescriptor(v)
			if r.Results == nil {
				r.Results = map[int64]Descriptor{}
			}
			r.Results[at] = d
			return err
		}
		return nil
	})
	return r, err
}

func decodeRecord(b []byte) (Record, error) {
	var r Record
	desc := func(data []byte) (*Descriptor, error) {
		d, err := decodeDescriptor(data)
		return &d, err
	}
	err := fields(b, func(num protowire.Number, v uint64, data []byte) (err error) {
		switch num {
		case 1:
			r.Ref = string(data)
		case 2:
			r.Frontend = string(data)
		case 3:
			return putString(&r.FrontendAttrs, data)
		case 4:
			var e Exporter
			err = fields(data, func(num protowire.Number, _ uint64, data []byte) error {
				switch num {
				case 1:
					e.Type = string(data)
				case 2:
					return putString(&e.Attrs, data)
				}
				return nil
			})
			r.Exporters = append(r.Exporters, e)
		case 5: // google.rpc.Status
			err = fields(data, func(num protowire.Number, v uint64, data []byte) error {
				switch num {
				case 1:
					r.ErrorCode = int(v)
				case 2:
					r.Error = string(data)
				}
				return nil
			})
		case 6:
			r.CreatedAt, err = decodeTime(data)
		case 7:
			r.CompletedAt, err = decodeTime(data)
		case 8:
			r.Logs, err = desc(data)
		case 9:
			return putString(&r.ExporterResponse, data)
		case 10:
			var info ResultInfo
			info, err = decodeResultInfo(data)
			r.Result = &info
		case 11:
			k, _, v, e := decodeEntry(data)
			if e != nil {
				return e
			}
			var info ResultInfo
			info, err = decodeResultInfo(v)
			if r.Results == nil {
				r.Results = map[string]ResultInfo{}
			}
			r.Results[k] = info
		case 12:
			r.Generation = int(v)
		case 13:
			r.Trace, err = desc(data)
		case 14:
			r.Pinned = v != 0
		case 15:
			r.CachedSteps = int(v)
		case 16:
			r.TotalSteps = int(v)
		case 17:
			r.CompletedSteps = int(v)
		case 18:
			r.ExternalError, err = desc(data)
		case 19:
			r.Warnings = int(v)
		}
		return err
	})
	return r, err
}

func decodeEvent(b []byte) (Event, error) {
	var ev Event
	err := fields(b, func(num protowire.Number, v uint64, data []byte) (err error) {
		switch num {
		case 1:
			ev.Type = EventType(v)
		case 2:
			ev.Record, err = decodeRecord(data)
		}
		return err
	})
	return ev, err
}

func decodeStatus(b []byte) (Status, error) {
	var s Status
	err := fields(b, func(num protowire.Number, _ uint64, data []byte) error {
		switch num {
		case 1:
			var x Vertex
			err := fields(data, func(num protowire.Number, v uint64, data []byte) (err error) {
				switch num {
				case 1:
					x.Digest = string(data)
				case 2:
					x.Inputs = append(x.Inputs, string(data))
				case 3:
					x.Name = string(data)
				case 4:
					x.Cached = v != 0
				case 5:
					x.Started, err = decodeTime(data)
				case 6:
					x.Completed, err = decodeTime(data)
				case 7:
					x.Error = string(data)
				case 8: // pb.ProgressGroup
					err = fields(data, func(num protowire.Number, _ uint64, data []byte) error {
						if num == 2 {
							x.Group = string(data)
						}
						return nil
					})
				}
				return err
			})
			s.Vertexes = append(s.Vertexes, x)
			return err
		case 2:
			var x VertexStatus
			err := fields(data, func(num protowire.Number, v uint64, data []byte) (err error) {
				switch num {
				case 1:
					x.ID = string(data)
				case 2:
					x.Vertex = string(data)
				case 3:
					x.Name = string(data)
				case 4:
					x.Current = int64(v)
				case 5:
					x.Total = int64(v)
				case 6:
					x.Timestamp, err = decodeTime(data)
				case 7:
					x.Started, err = decodeTime(data)
				case 8:
					x.Completed, err = decodeTime(data)
				}
				return err
			})
			s.Statuses = append(s.Statuses, x)
			return err
		case 3:
			var x VertexLog
			err := fields(data, func(num protowire.Number, v uint64, data []byte) (err error) {
				switch num {
				case 1:
					x.Vertex = string(data)
				case 2:
					x.Timestamp, err = decodeTime(data)
				case 3:
					x.Stream = int(v)
				case 4:
					x.Data = append([]byte(nil), data...)
				}
				return err
			})
			s.Logs = append(s.Logs, x)
			return err
		case 4:
			var x VertexWarning
			err := fields(data, func(num protowire.Number, v uint64, data []byte) error {
				switch num {
				case 1:
					x.Vertex = string(data)
				case 2:
					x.Level = int(v)
				case 3:
					x.Short = string(data)
				case 4:
					x.Detail = append(x.Detail, string(data))
				case 5:
					x.URL = string(data)
				}
				return nil
			})
			s.Warnings = append(s.Warnings, x)
			return err
		}
		return nil
	})
	return s, err
}

// The requests, written field by field.

func historyRequest(ref string, activeOnly, earlyExit bool) []byte {
	var b []byte
	if activeOnly {
		b = protowire.AppendVarint(protowire.AppendTag(b, 1, protowire.VarintType), 1)
	}
	if ref != "" {
		b = protowire.AppendString(protowire.AppendTag(b, 2, protowire.BytesType), ref)
	}
	if earlyExit {
		b = protowire.AppendVarint(protowire.AppendTag(b, 3, protowire.VarintType), 1)
	}
	return b
}

func stringRequest(num protowire.Number, s string) []byte {
	return protowire.AppendString(protowire.AppendTag(nil, num, protowire.BytesType), s)
}
