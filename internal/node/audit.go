package node

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Audit appends one JSON object per line for every tool call. Anyone reviewing
// what an agent did to the machine later reads this file, so it records the
// arguments too — redacting anything that looks like a secret.
type Audit struct {
	mu   sync.Mutex
	f    *os.File
	enc  *json.Encoder
	path string
	node string
}

// auditRecord is one line of the audit log.
type auditRecord struct {
	Time    string         `json:"time"`
	Node    string         `json:"node,omitempty"`
	Event   string         `json:"event"`
	Tool    string         `json:"tool,omitempty"`
	Peer    string         `json:"peer,omitempty"`
	Client  string         `json:"client,omitempty"`
	OK      bool           `json:"ok"`
	Status  string         `json:"status,omitempty"`
	Reason  string         `json:"reason,omitempty"`
	Error   string         `json:"error,omitempty"`
	Millis  int64          `json:"ms,omitempty"`
	Bytes   int            `json:"bytes,omitempty"`
	Details map[string]any `json:"details,omitempty"`
}

// NewAudit opens the audit log. An empty path means "next to the binary",
// which is what an operator who just copied the exe onto a machine expects;
// an explicit path is honoured verbatim so relative paths stay relative to
// the working directory. node stamps every line, because logs from several
// machines get merged into one pile when something goes wrong.
func NewAudit(path, node string) (*Audit, error) {
	if path == "" {
		if exe, err := os.Executable(); err == nil {
			path = filepath.Join(filepath.Dir(exe), "audit.jsonl")
		} else {
			path = "audit.jsonl"
		}
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	return &Audit{f: f, enc: json.NewEncoder(f), path: path, node: node}, nil
}

// Path reports where records are being written.
func (a *Audit) Path() string {
	if a == nil {
		return ""
	}
	return a.path
}

// Write emits one record, ignoring failures: losing an audit line must not
// break the tool call the agent asked for.
func (a *Audit) Write(rec auditRecord) {
	if a == nil {
		return
	}
	rec.Time = time.Now().Format(time.RFC3339Nano)
	if rec.Node == "" {
		rec.Node = a.node
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	_ = a.enc.Encode(rec)
}

// Close flushes and releases the file handle.
func (a *Audit) Close() error {
	if a == nil || a.f == nil {
		return nil
	}
	return a.f.Close()
}

// sanitizeArgs keeps the log useful without hoovering up secrets or megabyte
// payloads that an agent may pass into a future file-write tool.
func sanitizeArgs(args map[string]any) map[string]any {
	if len(args) == 0 {
		return nil
	}
	out := make(map[string]any, len(args))
	for k, v := range args {
		switch strings.ToLower(k) {
		case "token", "secret", "password", "apikey", "api_key":
			out[k] = "[redacted]"
			continue
		}
		if s, ok := v.(string); ok && len(s) > 120 {
			out[k] = fmt.Sprintf("%s… (%d bytes)", s[:120], len(s))
			continue
		}
		out[k] = v
	}
	return out
}
