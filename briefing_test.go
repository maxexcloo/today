package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBriefing(t *testing.T) {
	store, err := openStore(filepath.Join(t.TempDir(), "today.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	for n := range 30 {
		source := map[bool]string{true: "feed", false: "hn"}[n == 0]
		if err := store.save(t.Context(), item{Source: source, ExternalID: fmt.Sprint(n), Title: "A story", URL: "https://example.com/story", At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.save(t.Context(), item{Source: "youtube", ExternalID: "video", Title: "A video", URL: "https://www.youtube.com/watch?v=video", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := store.save(t.Context(), item{Source: "podcast", ExternalID: uuid(1), Title: "An episode", URL: episodeURL + uuid(1), At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	calls, reply, sent := 0, "", ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body struct{ Messages []struct{ Content string } }
		json.NewDecoder(r.Body).Decode(&body)
		sent = body.Messages[1].Content
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": reply}}}})
	}))
	defer server.Close()
	a := &app{ai: &ai{client: server.Client(), url: server.URL}, store: store}
	handler := a.handler()
	get := func(path string) string {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		return response.Body.String()
	}
	has := func(path string) bool { return strings.Contains(get(path), `class="briefing"`) }

	// Four likely stories are too few to ask about.
	if err := store.exec(t.Context(), `INSERT INTO scores SELECT id, CASE WHEN id <= 4 THEN 90 ELSE 40 END FROM items`); err != nil {
		t.Fatal(err)
	}
	if err := a.updateBriefing(t.Context()); err != nil || calls != 0 || has("/") {
		t.Fatalf("got %v after %d calls", err, calls)
	}

	if err := store.exec(t.Context(), `UPDATE scores SET score = 80; UPDATE items SET read = 1 WHERE id = 30`); err != nil {
		t.Fatal(err)
	}
	reply = "```json\n" + `{"points":[{"id":29,"text":"Two <b>bold</b>\nlines."},{"id":99,"text":"Not sent."},{"id":29,"text":"Again."},{"id":30,"text":"Already read."},{"id":1,"text":"A feed's."},{"id":28,"text":" "}]}` + "\n```"
	for range 2 {
		if err := a.updateBriefing(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(sent, "A video") || strings.Contains(sent, "An episode") {
		t.Error("sent a video or an episode")
	}
	var input struct{ Stories []candidate }
	if err := json.Unmarshal([]byte(sent), &input); err != nil || calls != 1 || len(input.Stories) != briefingStories+1 {
		t.Errorf("sent %d stories in %d calls, %v", len(input.Stories), calls, err)
	}
	made, err := a.briefing(t.Context())
	if err != nil || !slices.Equal(made.Points, []point{{29, "Two <b>bold</b> lines."}, {1, "A feed's."}}) {
		t.Errorf("got %+v, %v", made, err)
	}
	if page := get("/"); !strings.Contains(page, "Two &lt;b&gt;bold&lt;/b&gt; lines.") || !strings.Contains(page, `<a class="title" href="/item?id=28" target="_blank"`) {
		t.Error("the page lacks the briefing or its link")
	}
	for path, want := range map[string]bool{
		"/reddit": true, "/front?day=2026-01-31": false, "/?from=100": false, "/feeds": false,
		"/reddit?t=week": false, "/r/one": false, "/queue": false, "/podcasts": false,
	} {
		if has(path) != want {
			t.Errorf("%s: want the briefing %v", path, want)
		}
	}

	// A failed refresh keeps the last one and its age.
	made.At = time.Now().Add(-13 * time.Hour)
	old, _ := json.Marshal(made)
	if err := store.setSetting(t.Context(), "briefing", string(old)); err != nil {
		t.Fatal(err)
	}
	reply = "Sorry, I can't"
	if err := a.updateBriefing(t.Context()); err == nil || calls != 2 || !strings.Contains(get("/"), "Daily Briefing <small>13 Hours Ago") {
		t.Errorf("got %v after %d calls", err, calls)
	}
}

func TestBriefingIsDueThreeTimesADay(t *testing.T) {
	for now, want := range map[string]string{"01 04:59": "31 17:00", "02 05:00": "02 05:00", "02 16:59": "02 11:00", "02 23:00": "02 17:00"} {
		at, err := time.Parse("2006-01-02 15:04", "2026-02-"+now)
		if err != nil {
			t.Fatal(err)
		}
		if got := briefingDue(at).Format("02 15:04"); got != want {
			t.Errorf("%s: got %s, want %s", now, got, want)
		}
	}
}
