package buildhist

import (
	"encoding/json"
	"slices"
	"strings"

	"google.golang.org/protobuf/encoding/protowire"
)

// Failure is why a build failed, as the daemon kept it: what it said, and
// where in the file that defined the build it happened, where it knows.
type Failure struct {
	Message string `json:"message"`
	File    string `json:"file,omitempty"`   // the name of the file
	Source  string `json:"source,omitempty"` // its text
	Lines   []int  `json:"lines,omitempty"`  // the lines the failure is at
	Step    string `json:"step,omitempty"`   // the digest of the step that failed
}

// ParseFailure reads the error of a build: a google.rpc.Status whose
// details tell, in the messages of solver/errdefs, the step that failed and
// its place in the file.
func ParseFailure(data []byte) (Failure, error) {
	var f Failure
	err := fields(data, func(num protowire.Number, _ uint64, data []byte) error {
		switch num {
		case 2:
			f.Message = string(data)
		case 3: // google.protobuf.Any
			var kind string
			var value []byte
			if err := fields(data, func(num protowire.Number, _ uint64, data []byte) error {
				switch num {
				case 1:
					kind = string(data)
				case 2:
					value = data
				}
				return nil
			}); err != nil {
				return err
			}
			// The daemon writes a detail as its message or as JSON, and says
			// which in the name of its type.
			name, isJSON := strings.CutSuffix(kind, "+json")
			switch {
			case strings.HasSuffix(name, "errdefs.Vertex") && isJSON:
				var v struct {
					Digest string `json:"digest"`
				}
				if json.Unmarshal(value, &v) == nil {
					f.Step = v.Digest
				}
			case strings.HasSuffix(name, "errdefs.Vertex"):
				return fields(value, func(num protowire.Number, _ uint64, data []byte) error {
					if num == 1 {
						f.Step = string(data)
					}
					return nil
				})
			case strings.HasSuffix(name, "errdefs.Source") && f.Source != "":
				// The first is the place nearest the failure.
			case strings.HasSuffix(name, "errdefs.Source") && isJSON:
				var v struct {
					Info struct {
						Filename string `json:"filename"`
						Data     []byte `json:"data"`
					} `json:"info"`
					Ranges []struct {
						Start struct {
							Line int `json:"line"`
						} `json:"start"`
						End struct {
							Line int `json:"line"`
						} `json:"end"`
					} `json:"ranges"`
				}
				if json.Unmarshal(value, &v) == nil {
					f.File, f.Source = v.Info.Filename, string(v.Info.Data)
					for _, r := range v.Ranges {
						f.addLines(r.Start.Line, r.End.Line)
					}
				}
			case strings.HasSuffix(name, "errdefs.Source"):
				return fields(value, func(num protowire.Number, _ uint64, data []byte) error {
					switch num {
					case 1: // pb.SourceInfo
						return fields(data, func(num protowire.Number, _ uint64, data []byte) error {
							switch num {
							case 1:
								f.File = string(data)
							case 2:
								f.Source = string(data)
							}
							return nil
						})
					case 2: // pb.Range
						start, end, err := decodeRange(data)
						f.addLines(start, end)
						return err
					}
					return nil
				})
			}
		}
		return nil
	})
	slices.Sort(f.Lines)
	return f, err
}

// addLines adds the lines from start to end to those the failure is at.
func (f *Failure) addLines(start, end int) {
	for l := start; l <= max(start, end) && len(f.Lines) < 4096; l++ {
		if l > 0 && !slices.Contains(f.Lines, l) {
			f.Lines = append(f.Lines, l)
		}
	}
}

// decodeRange reads the lines a pb.Range starts and ends at.
func decodeRange(b []byte) (start, end int, err error) {
	line := func(b []byte) (n int, err error) {
		err = fields(b, func(num protowire.Number, v uint64, _ []byte) error {
			if num == 1 {
				n = int(v)
			}
			return nil
		})
		return n, err
	}
	err = fields(b, func(num protowire.Number, _ uint64, data []byte) (err error) {
		switch num {
		case 1:
			start, err = line(data)
		case 2:
			end, err = line(data)
		}
		return err
	})
	return start, end, err
}
