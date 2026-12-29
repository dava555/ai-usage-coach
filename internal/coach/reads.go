package coach

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"sync"
	"unicode/utf8"
)

type digest struct {
	sum   [32]byte
	chars int
}

type readKey struct{ session, call string }

// AgentsView intentionally omits Read results. Keep only large result digests
// in a bounded FIFO, scoped to this process. Eviction means no finding.
type ReadIndex struct {
	mu      sync.RWMutex
	entries map[readKey]digest
	order   []readKey
}

func (idx *ReadIndex) ObserveClaude(row []byte) {
	if len(row) < 4096 || !bytes.Contains(row, []byte("tool_result")) {
		return
	}
	var record struct {
		Session string `json:"sessionId"`
		Message struct {
			Content []struct {
				Type    string
				Call    string `json:"tool_use_id"`
				Content json.RawMessage
			}
		}
	}
	if json.Unmarshal(row, &record) != nil || record.Session == "" {
		return
	}
	for _, block := range record.Message.Content {
		if block.Type != "tool_result" || block.Call == "" || len(block.Content) < 4096 {
			continue
		}
		var text string
		if json.Unmarshal(block.Content, &text) != nil {
			continue
		}
		idx.put(readKey{record.Session, block.Call}, digest{sha256.Sum256([]byte(text)), utf8.RuneCountInString(text)})
	}
}

func (idx *ReadIndex) put(k readKey, d digest) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.entries == nil {
		idx.entries = make(map[readKey]digest)
	}
	if _, ok := idx.entries[k]; !ok {
		if len(idx.order) >= 4096 {
			delete(idx.entries, idx.order[0])
			idx.order = idx.order[1:]
		}
		idx.order = append(idx.order, k)
	}
	idx.entries[k] = d
}

func (idx *ReadIndex) annotate(id string, rows []message) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	for _, m := range rows {
		for i, c := range m.Tools {
			if c.Result == "" && readTool(c) {
				m.Tools[i].digest = idx.entries[readKey{id, c.ID}]
			}
		}
	}
}
