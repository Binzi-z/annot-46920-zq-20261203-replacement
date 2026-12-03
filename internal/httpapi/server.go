// Package httpapi exposes the rule management service over HTTP.
package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"example.com/feedback/task-46920/internal/engine"
	"example.com/feedback/task-46920/internal/rules"
	"example.com/feedback/task-46920/internal/store"
)

// DefaultAlphabet mirrors task/sample.json and covers short codes, in-store
// extensions and ordinary numbers.
const DefaultAlphabet = "0123456789-#"

// Server wires the store to an http mux.
type Server struct {
	Store  *store.Store
	Mux    *http.ServeMux
	budget int64
}

// New builds a server with the given finite alphabet.
func New(alphabet string, budget int64) (*Server, error) {
	a, err := rules.NewAlphabet(alphabet)
	if err != nil {
		return nil, err
	}
	if budget <= 0 {
		budget = engine.DefaultNodeBudget
	}
	s := &Server{Store: store.New(a), budget: budget}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /alphabet", s.handleAlphabet)
	mux.HandleFunc("POST /previews", s.handlePreview)
	mux.HandleFunc("POST /versions", s.handlePublish)
	mux.HandleFunc("GET /versions", s.handleList)
	mux.HandleFunc("GET /versions/{id}", s.handleGet)
	mux.HandleFunc("GET /versions/current", s.handleCurrent)
	mux.HandleFunc("POST /versions/{id}/classify", s.handleClassify)
	mux.HandleFunc("POST /classify", s.handleClassify)
	s.Mux = mux
	return s, nil
}

type ruleSetRequest struct {
	Rules []rules.Rule `json:"rules"`
	Note  string       `json:"note"`
}

type versionResponse struct {
	ID       int64        `json:"id"`
	Note     string       `json:"note"`
	Alphabet string       `json:"alphabet"`
	Rules    []rules.Rule `json:"rules"`
}

type publishResponse struct {
	Version versionResponse `json:"version"`
	Preview *store.Preview  `json:"preview"`
}

type errorBody struct {
	Error string `json:"error"`
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleAlphabet(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"alphabet": s.Store.Alphabet().String()})
}

func (s *Server) handlePreview(w http.ResponseWriter, r *http.Request) {
	req, ok := decode(w, r)
	if !ok {
		return
	}
	p, err := s.Store.Preview(req.Rules, s.budget)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handlePublish(w http.ResponseWriter, r *http.Request) {
	req, ok := decode(w, r)
	if !ok {
		return
	}
	v, preview, err := s.Store.Publish(req.Rules, req.Note, s.budget)
	if err != nil {
		var pe *store.PublishError
		if errors.As(err, &pe) {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":   pe.Error(),
				"preview": preview,
			})
			return
		}
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, publishResponse{Version: toVersionResponse(v), Preview: preview})
}

func (s *Server) handleList(w http.ResponseWriter, _ *http.Request) {
	ids := s.Store.Versions()
	out := make([]versionResponse, 0, len(ids))
	for _, id := range ids {
		if v, ok := s.Store.Version(id); ok {
			out = append(out, toVersionResponse(v))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": out, "currentId": currentID(s.Store)})
}

func (s *Server) handleGet(w http.ResponseWriter, r *http.Request) {
	v, ok := s.resolveVersion(w, r.PathValue("id"))
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, toVersionResponse(v))
}

func (s *Server) handleCurrent(w http.ResponseWriter, _ *http.Request) {
	v := s.Store.Current()
	if v == nil {
		writeError(w, http.StatusNotFound, errors.New("no version published yet"))
		return
	}
	writeJSON(w, http.StatusOK, toVersionResponse(v))
}

type classifyRequest struct {
	Input string `json:"input"`
}

func (s *Server) handleClassify(w http.ResponseWriter, r *http.Request) {
	var req classifyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if req.Input == "" {
		writeError(w, http.StatusBadRequest, errors.New("input must not be empty"))
		return
	}
	var v *rules.Version
	if id := r.PathValue("id"); id != "" {
		var ok bool
		v, ok = s.resolveVersion(w, id)
		if !ok {
			return
		}
	} else if v = s.Store.Current(); v == nil {
		writeError(w, http.StatusNotFound, errors.New("no version published yet; publish a rule set or pin a version id"))
		return
	}
	res, err := v.Classify(req.Input)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) resolveVersion(w http.ResponseWriter, raw string) (*rules.Version, bool) {
	if raw == "current" {
		v := s.Store.Current()
		if v == nil {
			writeError(w, http.StatusNotFound, errors.New("no version published yet"))
			return nil, false
		}
		return v, true
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, errors.New("version id must be an integer or \"current\""))
		return nil, false
	}
	v, ok := s.Store.Version(id)
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("version not found: "+raw))
		return nil, false
	}
	return v, true
}

func decode(w http.ResponseWriter, r *http.Request) (ruleSetRequest, bool) {
	var req ruleSetRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return req, false
	}
	if len(req.Rules) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("rules must not be empty"))
		return req, false
	}
	return req, true
}

func toVersionResponse(v *rules.Version) versionResponse {
	return versionResponse{ID: v.ID, Note: v.Note, Alphabet: v.Alphabet.String(), Rules: v.Wire}
}

func currentID(st *store.Store) int64 {
	if v := st.Current(); v != nil {
		return v.ID
	}
	return 0
}

func writeError(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, errorBody{Error: err.Error()})
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(body)
}

// RequestID returns an opaque correlation id for logs and demo reports.
func RequestID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// rand.Read failing is not recoverable in this environment; fall back
		// to a fixed-shaped id rather than panicking inside a request path.
		return "00000000000000000000000000000000"
	}
	return hex.EncodeToString(b[:])
}
