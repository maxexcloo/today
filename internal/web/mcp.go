package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/maxexcloo/today/internal/integration"
)

// MCP gives chat clients and agents the same answers as the JSON API, over Streamable HTTP without sessions:
// each POST has one JSON-RPC message, answered at once.

const maxMessage = 1 << 20

// protocols are the versions of MCP spoken here, the preferred one first.
var protocols = []string{"2025-03-26", "2024-11-05"}

// JSON-RPC's own codes for errors.
const (
	parseError     = -32700
	invalidRequest = -32600
	methodNotFound = -32601
	invalidParams  = -32602
)

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"` // Null when the request's own isn't known.
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func (s *server) mcp(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	reply := func(code int, body any) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(code)
		if err := json.NewEncoder(w).Encode(body); err != nil {
			log.Print(err)
		}
	}
	refuse := func(code int, id json.RawMessage, reason int, message string) {
		reply(code, rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{reason, message}})
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		reply(http.StatusMethodNotAllowed, failure{"Method not allowed"})
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxMessage))
	if tooLarge := (*http.MaxBytesError)(nil); errors.As(err, &tooLarge) {
		refuse(http.StatusRequestEntityTooLarge, nil, invalidRequest, "Request too large")
		return
	}
	if err != nil || !json.Valid(body) {
		refuse(http.StatusBadRequest, nil, parseError, "Parse error")
		return
	}
	var request rpcRequest
	err = json.Unmarshal(body, &request)
	if !validID(request.ID) {
		request.ID, err = nil, errors.New("invalid ID")
	}
	if err != nil || request.JSONRPC != "2.0" || request.Method == "" {
		refuse(http.StatusBadRequest, request.ID, invalidRequest, "Invalid request")
		return
	}
	if request.ID == nil { // A notification, and none of them matter here.
		w.WriteHeader(http.StatusAccepted)
		return
	}
	response := rpcResponse{JSONRPC: "2.0", ID: request.ID}
	response.Result, response.Error = s.call(r.Context(), request)
	reply(http.StatusOK, response)
}

// validID is whether a request's ID is a string, a number or missing.
func validID(id json.RawMessage) bool {
	return id == nil || id[0] == '"' || id[0] == '-' || id[0] >= '0' && id[0] <= '9'
}

func (s *server) call(ctx context.Context, request rpcRequest) (any, *rpcError) {
	switch request.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if request.Params != nil && json.Unmarshal(request.Params, &params) != nil {
			return nil, &rpcError{invalidParams, "Invalid params"}
		}
		version := protocols[0]
		if slices.Contains(protocols, params.ProtocolVersion) {
			version = params.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": struct{}{}},
			"serverInfo":      map[string]string{"name": "today", "version": "1"},
		}, nil
	case "ping":
		return struct{}{}, nil
	case "tools/list":
		return map[string]any{"tools": s.tools()}, nil
	case "tools/call":
		var params struct {
			Name      string                     `json:"name"`
			Arguments map[string]json.RawMessage `json:"arguments"`
		}
		if request.Params == nil || json.Unmarshal(request.Params, &params) != nil {
			return nil, &rpcError{invalidParams, "Invalid params"}
		}
		tools := s.tools()
		chosen := slices.IndexFunc(tools, func(t tool) bool { return t.Name == params.Name })
		if chosen < 0 {
			return nil, &rpcError{invalidParams, "Unknown tool"}
		}
		a, err := tools[chosen].read(params.Arguments)
		if err != nil {
			return result(nil, err), nil
		}
		return result(tools[chosen].run(s, ctx, a)), nil
	}
	return nil, &rpcError{methodNotFound, "Method not found"}
}

type textContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolResult struct {
	Content    []textContent `json:"content"`
	Structured any           `json:"structuredContent,omitempty"`
	IsError    bool          `json:"isError"`
}

// result is what a tool found, or its error in words that can be shown.
func result(found any, err error) toolResult {
	var text bytes.Buffer
	if err == nil {
		plain := json.NewEncoder(&text)
		plain.SetEscapeHTML(false) // A model reads this as it is, so an address keeps its &.
		err = plain.Encode(found)
	}
	if err != nil {
		_, said := explain(err)
		return toolResult{Content: []textContent{{"text", said.Error}}, IsError: true}
	}
	return toolResult{Content: []textContent{{"text", strings.TrimSpace(text.String())}}, Structured: found}
}

type schema struct {
	Type       string         `json:"type"`
	Properties map[string]any `json:"properties"`
	Required   []string       `json:"required,omitempty"`
	Additional bool           `json:"additionalProperties"`
}

type annotations struct {
	ReadOnly    bool `json:"readOnlyHint"`
	Destructive bool `json:"destructiveHint"`
	Idempotent  bool `json:"idempotentHint"`
	OpenWorld   bool `json:"openWorldHint"`
}

type tool struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	InputSchema schema      `json:"inputSchema"`
	Annotations annotations `json:"annotations"`
	usual, most int         // How many items it gives.
	run         func(*server, context.Context, arguments) (any, error)
}

// arguments are what any of the tools take.
type arguments struct {
	In      string `json:"in"`
	Limit   *int   `json:"limit"`
	ListID  *int64 `json:"list_id"`
	Query   string `json:"query"`
	Service string `json:"service"`
	limit   int
}

// readOnly is what every tool here is.
var readOnly = annotations{ReadOnly: true, Idempotent: true}

// tools are what can be asked for. Queue has books only once BookOrbit is set up and a watchlist once Trakt
// is, and the briefing the day once Home Assistant is.
func (s *server) tools() []tool {
	queued := "Get the videos and podcast episodes in Queue, newest first, and how many there are."
	if s.registry.Has(integration.BookOrbit) {
		queued = "Get the videos, podcast episodes and books being read or to read in Queue, and how many there are. They are newest first, " +
			"but for book alone, those being read come before those to read."
	}
	scopes := "hn, reddit, youtube, podcast, book, feed, saved"
	if s.registry.Has(integration.Trakt) {
		queued += " The shows and films on the reader's Trakt watchlist are there too, as trakt."
		scopes = "hn, reddit, youtube, podcast, trakt, book, feed, saved"
	}
	briefed := "Get the latest daily briefing, the best unread items of today and yesterday, counts of what is unread, saved " +
		"and in Queue, and how each service's syncs are going. The briefing is null when there is none from the last 24 hours."
	if s.registry.Has(integration.HomeAssistant) {
		briefed += " The day is today's weather, events and due reminders, and is left out when there are none."
	}
	return []tool{
		{
			Name:        "get_briefing",
			Description: briefed,
			InputSchema: takes(usualTop, mostTop, nil),
			Annotations: readOnly,
			usual:       usualTop, most: mostTop,
			run: func(s *server, ctx context.Context, a arguments) (any, error) { return s.overview(ctx, a.limit) },
		},
		{
			Name:        "get_queue",
			Description: queued,
			InputSchema: takes(usualQueued, mostQueued, map[string]any{
				"service": map[string]any{"type": "string", "enum": s.queueNames(), "description": "Only this service's. Every one's when left out."},
			}),
			Annotations: readOnly,
			usual:       usualQueued, most: mostQueued,
			run: func(s *server, ctx context.Context, a arguments) (any, error) {
				return s.queueAnswer(ctx, a.Service, a.limit)
			},
		},
		{
			Name:        "get_saved",
			Description: "Get saved links and the top bookmark lists with their IDs, or the links in one list and those nested in it.",
			InputSchema: takes(usualSaved, mostSaved, map[string]any{
				"list_id": map[string]any{"type": "integer", "description": "Only the links in the list with this ID. Everything saved when left out."},
			}),
			Annotations: readOnly,
			usual:       usualSaved, most: mostSaved,
			run: func(s *server, ctx context.Context, a arguments) (any, error) {
				list := ""
				if a.ListID != nil {
					list = itoa(*a.ListID)
				}
				return s.savedAnswer(ctx, list, a.limit)
			},
		},
		{
			Name:        "search",
			Description: "Search the titles, sections and sites of everything stored for items holding every word, best first.",
			InputSchema: takes(usualFound, mostFound, map[string]any{
				"query": map[string]any{"type": "string", "description": "The words to search for."},
				"in":    map[string]any{"type": "string", "description": "Where to search: " + scopes + " or a list's ID. Everywhere when left out."},
			}, "query"),
			Annotations: readOnly,
			usual:       usualFound, most: mostFound,
			run: func(s *server, ctx context.Context, a arguments) (any, error) {
				if strings.TrimSpace(a.Query) == "" {
					return nil, badRequest("query must have something to search for")
				}
				return s.searchAnswer(ctx, a.Query, a.In, a.limit)
			},
		},
	}
}

// takes is the schema of a limit and a tool's other arguments.
func takes(usual, most int, others map[string]any, required ...string) schema {
	properties := map[string]any{"limit": map[string]any{
		"type": "integer", "description": "The most items to give.", "minimum": 1, "maximum": most, "default": usual,
	}}
	maps.Copy(properties, others)
	return schema{Type: "object", Properties: properties, Required: required}
}

// read checks the arguments given to a tool.
func (t tool) read(given map[string]json.RawMessage) (a arguments, err error) {
	for name := range given {
		if _, ok := t.InputSchema.Properties[name]; !ok {
			return a, badRequest(t.Name + " only takes " + strings.Join(slices.Sorted(maps.Keys(t.InputSchema.Properties)), ", "))
		}
	}
	all, err := json.Marshal(given)
	if err != nil {
		return a, err
	}
	if err := json.Unmarshal(all, &a); err != nil {
		if wrong := (*json.UnmarshalTypeError)(nil); errors.As(err, &wrong) && wrong.Field != "" {
			return a, badRequest(wrong.Field + " has the wrong type")
		}
		return a, badRequest("An argument has the wrong type")
	}
	a.limit = t.usual
	if a.Limit != nil {
		a.limit = *a.Limit
	}
	return a, within(a.limit, t.most)
}
