package gateway

import (
	"bytes"
	"encoding/json"
	"strings"
)

const responseIDSniffLineLimit = 8 << 20

type responseIDSniffer struct {
	pending  []byte
	skipping bool
	id       string
}

func (s *responseIDSniffer) observe(data []byte) {
	for len(data) > 0 {
		end := bytes.IndexByte(data, '\n')
		if end < 0 {
			if !s.skipping && len(s.pending)+len(data) <= responseIDSniffLineLimit {
				s.pending = append(s.pending, data...)
				return
			}
			s.pending, s.skipping = nil, true
			return
		}
		if !s.skipping {
			line := data[:end]
			if len(s.pending) > 0 {
				line = append(s.pending, line...)
			}
			s.inspect(line)
		}
		s.pending, s.skipping = s.pending[:0], false
		data = data[end+1:]
	}
}

func (s *responseIDSniffer) inspect(line []byte) {
	value, ok := bytes.CutPrefix(line, []byte("data:"))
	if !ok || !bytes.Contains(value, []byte(`"response"`)) {
		return
	}
	var event struct {
		Response struct {
			ID string `json:"id"`
		} `json:"response"`
	}
	if json.Unmarshal(bytes.TrimSpace(value), &event) != nil {
		return
	}
	if id := strings.TrimSpace(event.Response.ID); id != "" {
		s.id = id
	}
}
