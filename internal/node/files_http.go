package node

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"remote-win-mcp/internal/winfs"
)

// hashInlineLimit is how big a file may be before the download handler stops
// hashing it: computing sha256 costs a full read, which is not worth adding to
// a multi-gigabyte transfer.
const hashInlineLimit = 32 << 20

// baseURL rebuilds the address the caller used, so a node reached by hostname
// from one machine and by IP from another hands out URLs that actually work.
func baseURL(host, scheme string) string {
	if host == "" {
		host = "127.0.0.1:8765"
	}
	if scheme == "" {
		scheme = "http"
	}
	return scheme + "://" + host
}

func (n *Node) downloadURL(host, scheme, path string) string {
	return baseURL(host, scheme) + "/files/get?path=" + url.QueryEscape(path)
}

func (n *Node) uploadURL(host, scheme, path string) string {
	return baseURL(host, scheme) + "/files/upload?path=" + url.QueryEscape(path)
}

// fsGuard is the shared pre-check for the streaming endpoints. Host and token are
// already enforced by Auth.Middleware, which wraps both /files routes along with
// /mcp, so only the capability group is left to check here.
func (n *Node) fsGuard(w http.ResponseWriter, r *http.Request) bool {
	if !n.gate.Allowed("read_file") {
		rejectRequest(w, r, http.StatusForbidden, map[string]any{
			"ok": false, "reason": "capability_disabled",
			"hint": "让被控机以 --enable fs 重启（其它需要的组要一起逗号列出，如 --enable screen,fs）",
		})
		return false
	}
	return true
}

// splitAuthority breaks a Host header or an --allowed-hosts entry into a
// lowercased host and port, keeping an IPv6 literal like [::1] intact.
func splitAuthority(s string) (host, port string) {
	s = strings.ToLower(strings.TrimSpace(s))
	if h, p, err := net.SplitHostPort(s); err == nil {
		return strings.Trim(h, "[]"), p
	}
	return strings.Trim(s, "[]"), ""
}

// hostAllowed mirrors what the MCP transport applies to the same --allowed-hosts
// list: an entry without a port matches that host on any port, an entry with a
// port matches only that exact authority. Diverging here would let a list that
// admits /mcp lock /files out (or the other way round), which reads as a bug in
// whichever endpoint you tried first.
func hostAllowed(host string, allow []string) bool {
	reqName, reqPort := splitAuthority(host)
	if reqName == "" {
		return false
	}
	for _, entry := range allow {
		name, port := splitAuthority(strings.TrimPrefix(entry, "."))
		if name == "" {
			continue
		}
		if name != reqName && !strings.HasSuffix(reqName, "."+name) {
			continue
		}
		if port == "" || port == reqPort || (reqPort == "" && (port == "80" || port == "443")) {
			return true
		}
	}
	return false
}

// handleFileGet streams a file out, Range included, so an interrupted download
// resumes without going through the MCP message channel at all.
func (n *Node) handleFileGet(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	peer := clientIP(r).String()
	if !n.fsGuard(w, r) {
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "reason": "use_get"})
		return
	}
	path, err := winfs.Normalize(r.URL.Query().Get("path"))
	if err != nil {
		rejectRequest(w, r, http.StatusBadRequest, map[string]any{"ok": false, "reason": "bad_path", "error": err.Error()})
		return
	}
	e, err := winfs.Stat(path)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "reason": "not_found", "path": path})
		return
	}
	if e.IsDir {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "reason": "is_a_dir", "path": path,
			"hint": "下载端点只发单文件；整目录先在服务端 run_command 打个 zip",
		})
		return
	}
	f, err := os.Open(path)
	if err != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "reason": "open_failed", "error": err.Error()})
		return
	}
	defer f.Close()

	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(path)))
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("X-File-Size", strconv.FormatInt(e.Size, 10))
	if e.Size <= hashInlineLimit {
		if sum, err := hashFile(path); err == nil {
			w.Header().Set("X-File-Sha256", sum)
		}
	}
	n.audit.Write(auditRecord{
		Event: "file_get", Tool: "/files/get", Peer: peer, OK: true, Bytes: int(e.Size),
		Millis:  time.Since(started).Milliseconds(),
		Details: map[string]any{"path": path, "status": "served"},
	})
	http.ServeContent(w, r, filepath.Base(path), e.Mtime, f)
}

// handleFileUpload receives a stream and lands it atomically.
func (n *Node) handleFileUpload(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	peer := clientIP(r).String()
	if !n.fsGuard(w, r) {
		return
	}
	if r.Method != http.MethodPut {
		rejectRequest(w, r, http.StatusMethodNotAllowed, map[string]any{
			"ok": false, "reason": "use_put", "hint": "curl -T file \"URL\" 就是 PUT",
		})
		return
	}
	path, err := winfs.Normalize(r.URL.Query().Get("path"))
	if err != nil {
		rejectRequest(w, r, http.StatusBadRequest, map[string]any{"ok": false, "reason": "bad_path", "error": err.Error()})
		return
	}
	q := r.URL.Query()
	overwrite := q.Get("overwrite") == "1" || q.Get("overwrite") == "true"
	mkdir := q.Get("mkdir") != "0"

	if existing, err := winfs.Stat(path); err == nil {
		if existing.IsDir {
			rejectRequest(w, r, http.StatusBadRequest, map[string]any{"ok": false, "reason": "is_a_dir", "path": path})
			return
		}
		if !overwrite {
			n.audit.Write(auditRecord{Event: "file_put", Tool: "/files/upload", Peer: peer, OK: false,
				Status: "failed", Reason: "file_exists", Details: map[string]any{"path": path}})
			rejectRequest(w, r, http.StatusConflict, map[string]any{
				"ok": false, "reason": "file_exists", "path": path, "existing_size": existing.Size,
				"hint": "确认可以覆盖就带 ?overwrite=1 重传",
			})
			return
		}
	}
	dir := filepath.Dir(path)
	if _, err := os.Stat(dir); err != nil {
		if !mkdir {
			rejectRequest(w, r, http.StatusBadRequest, map[string]any{
				"ok": false, "reason": "missing_dir", "path": dir, "hint": "带 ?mkdir=1（默认就是 1）让服务端建目录",
			})
			return
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			rejectRequest(w, r, pathFailure(err), map[string]any{
				"ok": false, "reason": "bad_path", "error": err.Error(),
				"hint": "路径里有 Windows 不接受的字符（如 ? * \" <> |），或该位置无写权限",
			})
			return
		}
	}

	tmp, err := os.CreateTemp(dir, ".rwm-upload-*")
	if err != nil {
		rejectRequest(w, r, pathFailure(err), map[string]any{
			"ok": false, "reason": "bad_path", "error": err.Error(),
			"hint": "目标目录建不出来或不可写；先 stat_path 确认路径",
		})
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	hasher := sha256.New()
	var src io.Reader = r.Body
	if n.cfg.MaxUploadBytes > 0 {
		src = io.LimitReader(r.Body, n.cfg.MaxUploadBytes+1)
	}
	written, err := io.Copy(io.MultiWriter(tmp, hasher), src)
	if err == nil && n.cfg.MaxUploadBytes > 0 && written > n.cfg.MaxUploadBytes {
		tmp.Close()
		rejectRequest(w, r, http.StatusRequestEntityTooLarge, map[string]any{
			"ok": false, "reason": "too_large", "limit_bytes": n.cfg.MaxUploadBytes,
			"hint": "调大服务端 --max-upload-bytes（0 表示不限）",
		})
		return
	}
	if err == nil {
		err = tmp.Sync()
	}
	tmp.Close()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "reason": "write_failed", "error": err.Error()})
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		n.audit.Write(auditRecord{Event: "file_put", Tool: "/files/upload", Peer: peer, OK: false,
			Status: "failed", Reason: "rename_failed", Error: err.Error(), Millis: time.Since(started).Milliseconds(),
			Details: map[string]any{"path": path}})
		writeJSON(w, http.StatusLocked, map[string]any{
			"ok": false, "reason": "rename_failed", "error": err.Error(),
			"hint": "目标多半正被其它程序占用；关掉占用者再传",
		})
		return
	}
	n.audit.Write(auditRecord{
		Event: "file_put", Tool: "/files/upload", Peer: peer, OK: true, Status: "ok",
		Millis: time.Since(started).Milliseconds(), Bytes: int(written),
		Details: map[string]any{"path": path, "sha256": hex.EncodeToString(hasher.Sum(nil))},
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "status": "ok", "path": path, "bytes": written,
		"sha256": hex.EncodeToString(hasher.Sum(nil)),
	})
}

// pathFailure sorts a path-related OS error into the status the caller can act
// on: an illegal name is their mistake (400), a locked-down ACL is ours (403).
func pathFailure(err error) int {
	if errors.Is(err, fs.ErrPermission) {
		return http.StatusForbidden
	}
	return http.StatusBadRequest
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

// rejectRequest answers a streaming-endpoint call that never started. The body has to be drained
// first: returning with unread bytes makes Go reset the connection, and the
// client then sees "connection was aborted" instead of the file_exists /
// bad_path hint it could act on. Same lesson as 0.1.2, which only covered the
// auth middleware.
func rejectRequest(w http.ResponseWriter, r *http.Request, code int, body map[string]any) {
	discardBody(r)
	writeJSON(w, code, body)
}

// rejectDrainBytes is how much of a rejected request body we consume before
// writing the status. Go's server drains a bit more on its own once the handler
// returns, but stops at 256KB — past that it aborts the connection, and a client
// that hasn't read the status line sees "connection reset" instead of the
// file_exists / host_not_allowed hint it could act on. 1MB covers the JSON-RPC
// bodies an agent really sends (write_file with base64 content) without letting a
// runaway upload tie up the node.
const rejectDrainBytes = 1 << 20

func discardBody(r *http.Request) {
	if r.Body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, rejectDrainBytes))
	_ = r.Body.Close()
}
