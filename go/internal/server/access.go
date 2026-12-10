package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
)

// accessCheckMaxBody bounds the JSON body of /api/v1/access/check.
const accessCheckMaxBody = 8 << 10

// accessCheckRequest asks the daemon whether its own service account can read
// or write one path. It never changes permissions: only the file owner (or
// root) can do that, so the desktop performs the POSIX ACL grant as the
// logged-in user and calls this endpoint to verify the result.
type accessCheckRequest struct {
	Path string `json:"path"`
}

// accessCheckResponse is the effective access of the daemon's account.
type accessCheckResponse struct {
	Path     string `json:"path"`
	Readable bool   `json:"readable"`
	Writable bool   `json:"writable"`
	IsDir    bool   `json:"is_dir"`
	Reason   string `json:"reason,omitempty"`
}

// accessCapabilities tells a local client whether the POSIX ACL workflow is
// available and which account the daemon runs as (the account the client must
// grant access to).
type accessCapabilities struct {
	Platform    string `json:"platform"`
	ServiceUser string `json:"service_user,omitempty"`
	ACLs        bool   `json:"acls"`
}

// accessLocalOnly rejects non-loopback peers. Both access routes expose local
// filesystem facts (and the service account name), so they stay as local as the
// device-info diagnostics route.
func accessLocalOnly(w http.ResponseWriter, r *http.Request) bool {
	if loopbackRequest(r) {
		return true
	}
	writeJSON(w, http.StatusForbidden, map[string]any{"error": "local access only"})
	return false
}

// accessCapabilities handles GET /api/v1/access/capabilities.
func (s *Server) accessCapabilities(w http.ResponseWriter, r *http.Request) {
	if !accessLocalOnly(w, r) {
		return
	}
	name := ""
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	writeJSON(w, http.StatusOK, accessCapabilities{
		Platform:    runtime.GOOS,
		ServiceUser: name,
		// The desktop runs setfacl as the file owner, so the relevant checks are
		// Linux and a non-root service account. A missing acl package is
		// reported by the desktop's own setfacl error.
		ACLs: runtime.GOOS == "linux" && name != "" && name != "root",
	})
}

// accessCheck handles POST /api/v1/access/check. It reports what the running
// daemon can do with the path; it never grants or revokes access.
func (s *Server) accessCheck(w http.ResponseWriter, r *http.Request) {
	if !accessLocalOnly(w, r) {
		return
	}
	var req accessCheckRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, accessCheckMaxBody))
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "body must be {\"path\":\"<absolute path>\"}"})
		return
	}
	path := strings.TrimSpace(req.Path)
	if path == "" || strings.ContainsRune(path, 0) || !filepath.IsAbs(path) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "path must be an absolute path"})
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		resp := accessCheckResponse{Path: path}
		if errors.Is(err, os.ErrNotExist) {
			resp.Reason = "not found"
		} else if errors.Is(err, os.ErrPermission) {
			resp.Reason = "path is not reachable by the runtime service account"
		} else {
			resp.Reason = err.Error()
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}
	readable, writable := accessModes(path, info.IsDir())
	resp := accessCheckResponse{
		Path:     path,
		Readable: readable,
		Writable: writable,
		IsDir:    info.IsDir(),
	}
	if !readable {
		resp.Reason = "not readable by the runtime service account"
	} else if !writable {
		resp.Reason = "read-only for the runtime service account"
	}
	writeJSON(w, http.StatusOK, resp)
}
