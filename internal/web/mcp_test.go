package web_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/store"
)

type mcpAnswer struct {
	JSONRPC string
	ID      json.RawMessage
	Result  json.RawMessage
	Error   *struct {
		Code    int
		Message string
	}
}

// send posts a message to MCP, checking what every answer with a body has.
func send(t *testing.T, l *apptest.Test, body string, code int) (a mcpAnswer) {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	response := httptest.NewRecorder()
	l.Handler().ServeHTTP(response, request)
	header := response.Header()
	if response.Code != code || header.Get("Cache-Control") != "no-store" {
		t.Errorf("%.200s: got %d with %v", body, response.Code, header)
	}
	if code == http.StatusAccepted {
		if response.Body.Len() != 0 {
			t.Errorf("%s: got %s", body, response.Body)
		}
		return a
	}
	if err := json.Unmarshal(response.Body.Bytes(), &a); err != nil || a.JSONRPC != "2.0" || (a.Error == nil) == (a.Result == nil) || header.Get("Content-Type") != "application/json; charset=utf-8" {
		t.Errorf("%.200s: got %v from %s with %v", body, err, response.Body, header)
	}
	return a
}

// use calls a tool, and gives the text of its answer.
func use(t *testing.T, l *apptest.Test, name, arguments string, wantError bool) string {
	t.Helper()
	a := send(t, l, fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, arguments), http.StatusOK)
	var result struct {
		Content           []struct{ Type, Text string }
		StructuredContent any
		IsError           bool
	}
	if err := json.Unmarshal(a.Result, &result); err != nil || len(result.Content) != 1 || result.Content[0].Type != "text" || result.IsError != wantError {
		t.Fatalf("%s %s: got %v from %+v", name, arguments, err, a)
	}
	text := result.Content[0].Text
	if wantError {
		if result.StructuredContent != nil || text == "" {
			t.Errorf("%s %s: got %+v", name, arguments, result)
		}
		return text
	}
	var said any
	if err := json.Unmarshal([]byte(text), &said); err != nil || !reflect.DeepEqual(said, result.StructuredContent) {
		t.Errorf("%s %s: got %v, and %s isn't %v", name, arguments, err, text, result.StructuredContent)
	}
	return text
}

// found is a tool's answer that isn't an error.
func found(t *testing.T, l *apptest.Test, name, arguments string) (a apiAnswer) {
	t.Helper()
	if err := json.Unmarshal([]byte(use(t, l, name, arguments, false)), &a); err != nil {
		t.Errorf("%s %s: %v", name, arguments, err)
	}
	return a
}

func TestMCPHandshake(t *testing.T) {
	l := apptest.New(t)
	for asked, want := range map[string]string{
		`{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}`: "2025-03-26",
		`{"protocolVersion":"2024-11-05"}`: "2024-11-05",
		`{"protocolVersion":"2099-01-01"}`: "2025-03-26",
		`{}`:                               "2025-03-26",
	} {
		a := send(t, l, `{"jsonrpc":"2.0","id":"first","method":"initialize","params":`+asked+`}`, http.StatusOK)
		if want := `{"capabilities":{"tools":{}},"protocolVersion":"` + want + `","serverInfo":{"name":"today","version":"1"}}`; string(a.Result) != want || string(a.ID) != `"first"` {
			t.Errorf("%s: got %s for %s, want %s", asked, a.Result, a.ID, want)
		}
	}
	send(t, l, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, http.StatusAccepted)
	send(t, l, `{"jsonrpc":"2.0","method":"tools/call","params":{"name":"get_queue"}}`, http.StatusAccepted)
	if a := send(t, l, `{"jsonrpc":"2.0","id":7,"method":"ping"}`, http.StatusOK); string(a.Result) != "{}" || string(a.ID) != "7" {
		t.Errorf("got %s for %s", a.Result, a.ID)
	}
}

func TestMCPTools(t *testing.T) {
	type property struct {
		Type                      string
		Enum                      []string
		Minimum, Maximum, Default int
	}
	var listed struct {
		Tools []struct {
			Name, Description string
			InputSchema       struct {
				Type                 string
				Properties           map[string]property
				Required             []string
				AdditionalProperties *bool
			}
			Annotations map[string]bool
		}
	}
	if err := json.Unmarshal(send(t, apptest.New(t), `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, http.StatusOK).Result, &listed); err != nil {
		t.Fatal(err)
	}
	limit := func(usual, most int) property {
		return property{Type: "integer", Minimum: 1, Maximum: most, Default: usual}
	}
	want := map[string]map[string]property{
		"get_briefing": {"limit": limit(10, 50)},
		"get_queue":    {"limit": limit(50, 100), "service": {Type: "string", Enum: []string{"youtube", "podcast", "stremio"}}},
		"get_saved":    {"limit": limit(50, 100), "list_id": {Type: "integer"}},
		"search":       {"limit": limit(25, 100), "query": {Type: "string"}, "in": {Type: "string"}},
	}
	if len(listed.Tools) != len(want) {
		t.Errorf("got %d tools", len(listed.Tools))
	}
	hints := map[string]bool{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false}
	for _, each := range listed.Tools {
		s := each.InputSchema
		var required []string
		if each.Name == "search" {
			required = []string{"query"}
		}
		if each.Description == "" || s.Type != "object" || s.AdditionalProperties == nil || *s.AdditionalProperties || !reflect.DeepEqual(s.Properties, want[each.Name]) || !slices.Equal(s.Required, required) {
			t.Errorf("got %+v", each)
		}
		if !reflect.DeepEqual(each.Annotations, hints) {
			t.Errorf("%s: got %v", each.Name, each.Annotations)
		}
	}
}

func TestMCPBriefingSavedAndSearch(t *testing.T) {
	l := apptest.WithPages(t)
	l.Karakeep.Bookmarks = map[string]string{"away": "https://example.com/away?a=1&b=2", "loose": "https://example.com/loose"}
	l.Karakeep.Lists["nested"] = []string{"away"}
	l.SyncAll(false)
	l.Mark("1")
	l.SetModel("http://127.0.0.1:1")
	brief(t, l, time.Now().Add(-time.Hour))
	mine := apptest.Itoa(l.ListOf("karakeep", "mine").ID)

	if got := found(t, l, "get_briefing", `{"limit":1}`); len(got.Top) != 1 || got.Briefing == nil || got.Briefing.Points[0].Text != "A tale." {
		t.Errorf("got %+v", got)
	}
	// The tools and the JSON API give the same.
	for _, each := range [][3]string{
		{"get_queue", `{}`, "/api/queue"},
		{"get_queue", `null`, "/api/queue"},
		{"get_saved", `{}`, "/api/saved"},
		{"get_saved", `{"limit":2,"list_id":null}`, "/api/saved?limit=2"},
		{"get_saved", `{"list_id":` + mine + `}`, "/api/saved?list=" + mine},
		{"search", `{"query":" STORY "}`, "/api/search?q=story"},
		{"search", `{"query":"story","in":"reddit"}`, "/api/search?q=story&in=reddit"},
		{"search", `{"query":"away","in":"` + mine + `"}`, "/api/search?q=away&in=" + mine},
		{"search", `{"query":"example.com","limit":1}`, "/api/search?q=example.com&limit=1"},
	} {
		got, want := found(t, l, each[0], each[1]), ask(t, l, http.MethodGet, each[2], http.StatusOK)
		if got.Query = strings.ToLower(got.Query); !reflect.DeepEqual(got, want) {
			t.Errorf("%s %s: got %+v, want %+v", each[0], each[1], got, want)
		}
	}
	expectTitles(t, "get_saved", found(t, l, "get_saved", `{"list_id":`+mine+`}`).Items, "away")
	expectTitles(t, "search", found(t, l, "search", `{"query":"story"}`).Items, "A story")
	if text := use(t, l, "search", `{"query":"away"}`, false); !strings.Contains(text, "?a=1&b=2") {
		t.Errorf("an address is escaped in %s", text)
	}
}

func TestMCPQueueKeepsPlaylistsApart(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.YouTube.Others = []string{"Music"}
	l.YouTube.Entries = map[string]string{"a": "song", "b": "talk"}
	l.YouTube.Holders = map[string]string{"a": "Music", "b": "mine"}
	l.Sync(false)
	l.Casts.UpNext = []string{apptest.UUID(1)}
	l.Again(false)
	expect := func(arguments string, want apiCounts, titles ...string) {
		t.Helper()
		got := found(t, l.Test, "get_queue", arguments)
		names := apiTitles(got.Items)
		slices.Sort(names)
		if !slices.Equal(names, titles) {
			t.Errorf("%s: got %q, want %q", arguments, names, titles)
		}
		expectCounts(t, got.Counts, want)
	}
	both := apiCounts{Total: 3, YouTube: 1, Podcast: 2} // The second episode is only unplayed.
	expect(`{}`, both, "Episode 1", "Episode 2", "talk")
	expect(`{"service":"youtube"}`, both, "talk")
	expect(`{"service":"podcast"}`, both, "Episode 1", "Episode 2")
	change(t, l.Test, func(p *store.Preferences) { p.KeptApart = []string{} })
	expect(`{}`, apiCounts{Total: 4, YouTube: 2, Podcast: 2}, "Episode 1", "Episode 2", "song", "talk")
}

func TestMCPRefuses(t *testing.T) {
	l, bare := apptest.WithPages(t), apptest.New(t)
	for _, each := range [][3]string{
		{"get_briefing", `{"limit":51}`, "limit must be a whole number from 1 to 50"},
		{"get_briefing", `{"limit":0}`, "limit must be a whole number from 1 to 50"},
		{"get_briefing", `{"limit":"ten"}`, "limit has the wrong type"},
		{"get_briefing", `{"query":"a"}`, "get_briefing only takes limit"},
		{"get_queue", `{"service":"karakeep"}`, "service must be youtube, podcast or stremio"},
		{"get_queue", `{"limit":101}`, "limit must be a whole number from 1 to 100"},
		{"get_saved", `{"list_id":"mine"}`, "list_id has the wrong type"},
		{"get_saved", `{"list_id":999}`, "Not found"},
		{"get_saved", `{"list_id":0}`, "Not found"},
		{"get_saved", `{"list_id":` + apptest.Itoa(l.ListOf("youtube", "mine").ID) + `}`, "Not found"},
		{"search", `{}`, "query must have something to search for"},
		{"search", `{"query":" "}`, "query must have something to search for"},
		{"search", `{"query":"a","in":"hn-all"}`, "Not found"},
	} {
		if got := use(t, l, each[0], each[1], true); got != each[2] {
			t.Errorf("%s %s: said %q, want %q", each[0], each[1], got, each[2])
		}
	}
	use(t, bare, "get_saved", `{}`, true)

	for body, want := range map[string][3]int{
		`{"jsonrpc":`: {http.StatusBadRequest, -32700},
		``:            {http.StatusBadRequest, -32700},
		`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`:                                               {http.StatusBadRequest, -32600},
		`{"jsonrpc":"1.0","id":1,"method":"ping"}`:                                                 {http.StatusBadRequest, -32600, 1},
		`{"jsonrpc":"2.0","id":1}`:                                                                 {http.StatusBadRequest, -32600, 1},
		`{"jsonrpc":"2.0","id":null,"method":"ping"}`:                                              {http.StatusBadRequest, -32600},
		`{"jsonrpc":"2.0","id":{},"method":"ping"}`:                                                {http.StatusBadRequest, -32600},
		`{"jsonrpc":"2.0","id":1,"method":"` + strings.Repeat("a", 1<<20) + `"}`:                   {http.StatusRequestEntityTooLarge, -32600},
		`{"jsonrpc":"2.0","id":1,"method":"resources/list"}`:                                       {http.StatusOK, -32601, 1},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call"}`:                                           {http.StatusOK, -32602, 1},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"save"}}`:                  {http.StatusOK, -32602, 1},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search","arguments":[]}}`: {http.StatusOK, -32602, 1},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":[]}`:                               {http.StatusOK, -32602, 1},
	} {
		id := "null"
		if want[2] != 0 {
			id = "1"
		}
		if a := send(t, l, body, want[0]); a.Error == nil || a.Error.Code != want[1] || a.Error.Message == "" || string(a.ID) != id {
			t.Errorf("%.200s: got %+v for %s", body, a.Error, a.ID)
		}
	}

	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete} {
		response := httptest.NewRecorder()
		l.Handler().ServeHTTP(response, httptest.NewRequest(method, "/mcp", nil))
		if response.Code != http.StatusMethodNotAllowed || response.Header().Get("Allow") != http.MethodPost {
			t.Errorf("%s: got %d with %v", method, response.Code, response.Header())
		}
	}
	for name, value := range map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://elsewhere.example"} {
		request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		request.Header.Set(name, value)
		response := httptest.NewRecorder()
		if l.Handler().ServeHTTP(response, request); response.Code != http.StatusForbidden {
			t.Errorf("%s: got %d", name, response.Code)
		}
	}

	l.Store.Close()
	if got := use(t, l, "get_briefing", `{}`, true); got != "Something went wrong. Try again shortly." {
		t.Errorf("said %q", got)
	}
}

func TestMCPChangesNothingAndHidesSecrets(t *testing.T) {
	l, asked := withSecrets(t)
	before := contents(t, l)
	for _, each := range [][2]string{
		{"get_briefing", `{}`}, {"get_queue", `{}`}, {"get_saved", `{}`}, {"get_saved", `{"list_id":` + apptest.Itoa(l.ListOf("karakeep", "mine").ID) + `}`},
		{"search", `{"query":"a"}`}, {"search", `{"query":"example"}`},
	} {
		if text := use(t, l, each[0], each[1], false); strings.Contains(text, "hidden-") {
			t.Errorf("%s %s: got %s", each[0], each[1], text)
		}
	}
	use(t, l, "search", `{"query":"a","in":"hn-all"}`, true)
	send(t, l, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`, http.StatusOK)
	send(t, l, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, http.StatusAccepted)
	send(t, l, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, http.StatusOK)
	if after := contents(t, l); after != before {
		t.Errorf("the database went from %s to %s", before, after)
	}
	if got := l.Count(`SELECT count(*) FROM visits`); got != 0 || *asked != 0 || len(l.Asked) != 0 {
		t.Errorf("counted %d visits, and asked %d times and for %q", got, *asked, l.Asked)
	}
}
