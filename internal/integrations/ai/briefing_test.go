package ai_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/integrations/ai"
	"github.com/maxexcloo/today/internal/store"
)

func TestBriefing(t *testing.T) {
	l := apptest.New(t)
	for n := range 30 {
		source := map[bool]string{true: "feed", false: "hn"}[n == 0]
		if err := l.Store.Save(t.Context(), store.Item{Source: source, ExternalID: fmt.Sprint(n), Title: fmt.Sprintf("Lantern%d harbour%d festival%d", n, n, n), URL: fmt.Sprint("https://example.com/", n), At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Store.Save(t.Context(), store.Item{Source: "youtube", ExternalID: "video", Title: "A video", URL: "https://www.youtube.com/watch?v=video", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := l.Store.Save(t.Context(), store.Item{Source: "podcast", ExternalID: apptest.UUID(1), Title: "An episode", URL: store.EpisodeURL + apptest.UUID(1), At: time.Now()}); err != nil {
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
	l.SetModel(server.URL)
	handler := l.Handler()
	get := func(path string) string {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		return response.Body.String()
	}
	has := func(path string) bool { return strings.Contains(get(path), `class="briefing"`) }

	// Four likely stories are too few to ask about.
	if err := l.Exec(t.Context(), `INSERT INTO scores SELECT id, CASE WHEN id <= 4 THEN 90 ELSE 40 END FROM items`); err != nil {
		t.Fatal(err)
	}
	if err := l.App.AI.UpdateBriefing(t.Context()); err != nil || calls != 0 || has("/") {
		t.Fatalf("got %v after %d calls", err, calls)
	}

	if err := l.Exec(t.Context(), `UPDATE scores SET score = 80; UPDATE items SET read = 1 WHERE id = 30`); err != nil {
		t.Fatal(err)
	}
	reply = "```json\n" + `{"points":[{"id":1,"text":"Two <b>bold</b>\nharbour28."},{"id":99,"text":"Not sent."},{"id":1,"text":"Harbour28 again."},{"id":2,"text":"The festival0 opens."},{"id":5,"text":" "},{"id":3,"text":"Nothing the title says."},{"id":4,"text":"Harbour25 draws 900."}]}` + "\n```"
	for range 2 {
		if err := l.App.AI.UpdateBriefing(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(sent, "A video") || strings.Contains(sent, "An episode") {
		t.Error("sent a video or an episode")
	}
	var input struct{ Stories map[string][][]any }
	if err := json.Unmarshal([]byte(sent), &input); err != nil || calls != 1 || len(input.Stories["hn"]) != ai.BriefingStories || len(input.Stories["feed"]) != 1 {
		t.Errorf("sent %d stories in %d calls, %v", len(input.Stories), calls, err)
	}
	made, err := l.App.AI.Briefing(t.Context())
	if err != nil || !slices.Equal(made.Points, []integration.Point{{ID: 29, Text: "Two <b>bold</b> harbour28."}, {ID: 1, Text: "The festival0 opens."}}) {
		t.Errorf("got %+v, %v", made, err)
	}
	if page := get("/"); !strings.Contains(page, "Two &lt;b&gt;bold&lt;/b&gt; harbour28.") || !strings.Contains(page, `<a class="title" href="/item?id=28" target="_blank"`) {
		t.Error("the page lacks the briefing or its link")
	}
	for path, want := range map[string]bool{
		"/": true, "/hn": false, "/reddit": false, "/front?day=2026-01-31": false, "/feeds": false,
		"/reddit?t=week": false, "/r/one": false, "/queue": false, "/podcasts": false,
	} {
		if has(path) != want {
			t.Errorf("%s: want the briefing %v", path, want)
		}
	}

	// A failed refresh keeps the last one and its age.
	made.At = time.Now().Add(-13 * time.Hour)
	old, _ := json.Marshal(made)
	if err := l.Store.SetSetting(t.Context(), "briefing", string(old)); err != nil {
		t.Fatal(err)
	}
	reply = "Sorry, I can't"
	if err := l.App.AI.UpdateBriefing(t.Context()); err == nil || calls != 2 || !strings.Contains(get("/"), "Highlights <small>13 Hours Ago") {
		t.Errorf("got %v after %d calls", err, calls)
	}
}

func TestBriefingIsDueThreeTimesADay(t *testing.T) {
	for now, want := range map[string]string{"01 04:59": "31 17:00", "02 05:00": "02 05:00", "02 16:59": "02 11:00", "02 23:00": "02 17:00"} {
		at, err := time.Parse("2006-01-02 15:04", "2026-02-"+now)
		if err != nil {
			t.Fatal(err)
		}
		if got := ai.BriefingDue(at, []int{5, 11, 17}).Format("02 15:04"); got != want {
			t.Errorf("%s: got %s, want %s", now, got, want)
		}
	}
}

func TestBriefingFollowsThePreferences(t *testing.T) {
	l := apptest.New(t)
	for n := range 6 {
		if err := l.Store.Save(t.Context(), store.Item{Source: "hn", ExternalID: fmt.Sprint(n), Title: fmt.Sprintf("Lantern%d harbour%d festival%d", n, n, n), URL: fmt.Sprint("https://example.com/", n), At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	l.Do(`INSERT INTO scores SELECT id, 90 FROM items`)
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": `{"points":[{"id":1,"text":"A harbour5 sentence."}]}`}}}})
	}))
	defer server.Close()
	l.SetModel(server.URL)
	now := time.Now()
	for _, test := range []struct {
		name  string
		on    bool
		hour  int // The only one.
		made  time.Duration
		calls int
	}{
		{"off", false, now.Hour(), -time.Minute, 0},
		{"made since it was due", true, now.Hour(), time.Minute, 0},
		{"made since yesterday's hour", true, (now.Hour() + 1) % 24, time.Minute, 0},
		{"due", true, now.Hour(), -time.Minute, 1},
	} {
		calls = 0
		p, err := l.Store.Preferences(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		p.Briefing, p.BriefingHours = test.on, []int{test.hour}
		if err := l.Store.SavePreferences(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		old, _ := json.Marshal(integration.Briefing{At: ai.BriefingDue(now, p.BriefingHours).Add(test.made), Points: []integration.Point{{ID: 2, Text: "An old one."}}})
		if err := l.Store.SetSetting(t.Context(), "briefing", string(old)); err != nil {
			t.Fatal(err)
		}
		if err := l.App.AI.UpdateBriefing(t.Context()); err != nil || calls != test.calls {
			t.Errorf("%s: got %v after %d calls", test.name, err, calls)
		}
		// One already made isn't shown while it is off.
		if page := l.Page("/"); !test.on && strings.Contains(page, `class="briefing"`) {
			t.Errorf("%s: the briefing is shown", test.name)
		}
	}
	if !strings.Contains(l.Page("/"), "A harbour5 sentence.") {
		t.Error("the new briefing isn't shown")
	}
}

func TestBriefingNeverRepeatsItself(t *testing.T) {
	l, m := testModel(t)
	subjects := strings.Fields("astrolabe battery compiler dovecote elevator ferryman glacier harmonica icebreaker jigsaw kaleidoscope lighthouse")
	story := func(source, section, id, title string) store.Item {
		return store.Item{Source: source, Section: section, ExternalID: id, Title: title, URL: "https://example.com/" + id, At: time.Now()}
	}
	var items []store.Item
	for n, subject := range subjects {
		items = append(items, story("hn", "", fmt.Sprint(n), "The "+subject+" question "+fmt.Sprint(n)))
	}
	for n := range 8 { // One busy subreddit.
		items = append(items, story("reddit", "busy", fmt.Sprint("busy", n), fmt.Sprintf("Quarry%d mortar%d", n, n)))
	}
	if err := l.Store.Save(t.Context(), items...); err != nil {
		t.Fatal(err)
	}
	l.Do(`INSERT INTO scores SELECT id, 90 - id FROM items`)
	type input struct {
		Told    []string
		Stories map[string][][]any
	}
	var sent input
	m.reply = func(asked string) string {
		sent = input{}
		json.Unmarshal([]byte(asked), &sent)
		var points []integration.Point
		for _, row := range sent.Stories["hn"][:min(5, len(sent.Stories["hn"]))] {
			points = append(points, integration.Point{ID: int64(row[0].(float64)), Text: row[1].(string) + " returns."})
		}
		reply, _ := json.Marshal(map[string]any{"points": points})
		return string(reply)
	}
	told := map[int64]bool{}
	brief := func(calls, points int) {
		t.Helper()
		b, err := l.App.AI.Briefing(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		b.At = b.At.Add(-25 * time.Hour)
		old, _ := json.Marshal(b)
		if err := l.Store.SetSetting(t.Context(), "briefing", string(old)); err != nil {
			t.Fatal(err)
		}
		if err := l.App.AI.UpdateBriefing(t.Context()); err != nil || len(m.inputs) != calls {
			t.Fatalf("got %d calls, %v", len(m.inputs), err)
		}
		b, err = l.App.AI.Briefing(t.Context())
		if err != nil || len(b.Points) != points {
			t.Fatalf("got %+v, %v", b, err)
		}
		if time.Since(b.At) > time.Hour {
			return // It is still the last one.
		}
		for _, p := range b.Points {
			if told[p.ID] {
				t.Errorf("told %q again", p.Text)
			}
			told[p.ID] = true
		}
	}
	brief(1, 5)
	if len(sent.Told) != 0 || len(sent.Stories["reddit/busy"]) != 3 {
		t.Errorf("sent %+v", sent)
	}
	// The same news, from elsewhere and by another name.
	again := story("feed", "News", "again", "Something else")
	again.URL = items[0].URL
	if err := l.Store.Save(t.Context(), again, story("feed", "News", "alike", "Now the battery question 1 is back")); err != nil {
		t.Fatal(err)
	}
	l.Do(`INSERT INTO scores SELECT id, 95 FROM items WHERE source = 'feed'`)
	brief(2, 5)
	if len(sent.Told) != 5 || len(sent.Stories["feed/news"]) != 0 {
		t.Errorf("sent %+v", sent)
	}
	brief(3, 2)
	// Too few are left to ask about, which keeps the last one.
	brief(3, 2)
}

func TestBriefingKeepsToTheTitle(t *testing.T) {
	for _, each := range []struct {
		text, title string
		want        bool
	}{
		{"A lamp follows the tides.", "Lamps that follow the tide", true},
		{"The lamp costs 1,200 dollars.", "A lamp for $1200", true},
		{"The lamp costs 20 dollars.", "A lamp for $1200", false},
		{"Ferries were cancelled.", "A lamp for $1200", false},
		{"A tie.", "To be", true},
	} {
		if got := ai.Grounded(each.text, each.title); got != each.want {
			t.Errorf("%q for %q: got %v", each.text, each.title, got)
		}
	}
	if !ai.Alike("Orbit telescope finds comet", "A comet is found by the Orbit telescope") || ai.Alike("The lamp and the tide", "The lamp and the kettle") {
		t.Error("told the wrong titles apart")
	}
}
