package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/varogonz95/clawsh/internal/api"
	"github.com/varogonz95/clawsh/internal/hub"
)

func msgUnknownHost(name string) error { return fmt.Errorf("unknown machine %q", name) }

// client returns an agent client for the {host} path value, or writes 404.
func (s *Server) client(w http.ResponseWriter, r *http.Request) (*hub.Client, bool) {
	name := r.PathValue("host")
	h, ok := s.hosts.Find(name)
	if !ok {
		writeErr(w, http.StatusNotFound, msgUnknownHost(name))
		return nil, false
	}
	return hub.NewClient(h), true
}

func (s *Server) create(w http.ResponseWriter, r *http.Request) {
	c, ok := s.client(w, r)
	if !ok {
		return
	}
	var req api.CreateRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	sess, err := c.Create(r.Context(), req)
	if err != nil {
		relayErr(w, err)
		return
	}
	s.bc.kick()
	writeJSON(w, http.StatusCreated, sess)
}

func (s *Server) recentDirs(w http.ResponseWriter, r *http.Request) {
	c, ok := s.client(w, r)
	if !ok {
		return
	}
	out, err := c.RecentDirs(r.Context())
	if err != nil {
		relayErr(w, err)
		return
	}
	if out.Dirs == nil {
		out.Dirs = []string{}
	}
	writeJSON(w, http.StatusOK, out)
}

// list proxies an agent's GET /v1/sessions?filter= (the dashboard gets
// live sessions from the overview; the page asks for past ones here).
func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	c, ok := s.client(w, r)
	if !ok {
		return
	}
	filter := r.URL.Query().Get("filter")
	if filter == "" {
		filter = api.FilterLive
	}
	out, err := c.ListFilter(r.Context(), filter)
	if err != nil {
		relayErr(w, err)
		return
	}
	if out == nil {
		out = []api.Session{}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) remove(w http.ResponseWriter, r *http.Request) {
	c, ok := s.client(w, r)
	if !ok {
		return
	}
	if err := c.Kill(r.Context(), r.PathValue("id")); err != nil {
		relayErr(w, err)
		return
	}
	s.bc.kick()
	w.WriteHeader(http.StatusNoContent)
}

// listDirs proxies the agent's folder listing for the web UI's folder browser.
func (s *Server) listDirs(w http.ResponseWriter, r *http.Request) {
	c, ok := s.client(w, r)
	if !ok {
		return
	}
	out, err := c.ListDirs(r.Context(), r.URL.Query().Get("path"))
	if err != nil {
		// The agent answers a bad token with 401, so its 403 means an
		// unreadable folder: relay it instead of reporting a rejected token.
		var he *hub.HTTPError
		if errors.As(err, &he) && he.Code == http.StatusForbidden {
			writeErr(w, http.StatusForbidden, errors.New(he.Msg))
			return
		}
		relayErr(w, err)
		return
	}
	if out.Dirs == nil {
		out.Dirs = []string{}
	}
	writeJSON(w, http.StatusOK, out)
}

// relayErr passes an agent's status and message through (except 401/403,
// which become 502); anything else
// (unreachable agent, timeout) becomes 502.
func relayErr(w http.ResponseWriter, err error) {
	var he *hub.HTTPError
	if errors.As(err, &he) {
		// The agent refusing our token is not the browser's key being wrong.
		if he.Code == http.StatusUnauthorized || he.Code == http.StatusForbidden {
			writeErr(w, http.StatusBadGateway, errors.New(hub.ErrMsgAuth+". Check hosts.toml."))
			return
		}
		msg := he.Msg
		if msg == "" {
			msg = he.Status
		}
		writeErr(w, he.Code, errors.New(msg))
		return
	}
	writeErr(w, http.StatusBadGateway, err)
}
