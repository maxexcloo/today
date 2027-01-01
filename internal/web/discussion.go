package web

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

const minComments = 10 // Fewer than these are quicker read than summarised.

var threadWait = 10 * time.Second // How long the page waits for comments before it shows without them.

// discussed is the item whose comments an address is for, with the original thread's address when
// that is in the same form. One that is only a bookmark in Karakeep has no ID.
func (s *server) discussed(r *http.Request) (i store.Item, original string, err error) {
	id := r.PathValue("id")
	switch {
	case r.PathValue("sub") != "":
		if mirror, ok := integration.Find[integration.Mirror](s.registry, integration.Reddit); ok {
			original = mirror.Original(r.URL.EscapedPath())
		}
		i, err = s.store.ByID(r.Context(), "reddit", id)
	case id != "":
		number, bad := strconv.ParseInt(id, 10, 64)
		if bad != nil {
			return i, "", sql.ErrNoRows
		}
		if i, err = s.store.Item(r.Context(), number); err == nil && (story{i}).Page() != r.URL.Path {
			err = sql.ErrNoRows
		}
	default:
		if id = store.ThreadID(store.HackerNewsThread + r.FormValue("id")); id == "" {
			return i, "", sql.ErrNoRows
		}
		original = store.HackerNewsThread + id
		if i, err = s.store.ByID(r.Context(), "hn", id); errors.Is(err, sql.ErrNoRows) {
			i, err = s.store.SavedThread(r.Context(), id, s.registry.Has(integration.Karakeep))
		}
	}
	return i, original, err
}

// discussion shows an item's comments with any summary held, making one first when asked to.
func (s *server) discussion(w http.ResponseWriter, r *http.Request) {
	i, original, err := s.discussed(r)
	if errors.Is(err, sql.ErrNoRows) && original != "" {
		s.missing(w, r, original)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	at := view{Source: "reddit"}
	if i.Thread() != "" {
		at.Source = "hn"
	}
	look, done := s.chooseLook(w, r, at, "thumbnails")
	if done {
		return
	}
	if i.ID == 0 { // Only a bookmark in Karakeep so far.
		if i, err = s.store.Keep(r.Context(), i); err != nil {
			fail(w, err)
			return
		}
	}
	var discussion integration.Thread
	failed := false
	if discussion, err = s.thread(r.Context(), i); err != nil {
		log.Printf("Comments: %v", err)
		failed = true
	}
	if err := s.store.Read(r.Context(), i.ID); err != nil {
		fail(w, err)
		return
	}
	if i, err = s.store.Item(r.Context(), i.ID); err != nil {
		fail(w, err)
		return
	}
	query := r.URL.Query()
	summary := ""
	assistant, summarisable := s.summariser(discussion)
	if summarisable {
		summary, err = assistant.Summary(r.Context(), i, discussion)
		if err == nil && summary == "" && query.Get("summary") == "1" {
			summary, err = assistant.Summarise(r.Context(), i, discussion)
		}
		if err != nil {
			log.Printf("Summary: %v", err)
		}
	}
	summaryFailed := err != nil
	query.Set("summary", "1")
	shown := []group{{Cards: cards([]store.Item{i}, 1)}}
	lists, err := s.lists(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	if err := s.file(r.Context(), shown, lists, store.NoList, false); err != nil {
		fail(w, err)
		return
	}
	places, err := s.places(r, view{Source: i.Source}, "News", store.Midnight(time.Now()))
	if err != nil {
		fail(w, err)
		return
	}
	s.render(w, "item.gohtml", map[string]any{
		"Replies": remarks(discussion.Replies, 0), "Comments": max(i.Comments, discussion.Count()), "Failed": failed, "Item": shown[0].Cards[0], "Look": look, "Places": places, "Summarisable": summarisable, "Summarise": "?" + query.Encode(),
		"Summary": summary, "SummaryFailed": summaryFailed, "Thread": discussion, "Title": story{i}.Headline() + " · Today",
	})
}

// summariser is what summarises a thread, when one is set up and there is enough to summarise.
func (s *server) summariser(t integration.Thread) (integration.Assistant, bool) {
	assistant, ok := integration.Find[integration.Assistant](s.registry, integration.AI)
	return assistant, ok && t.Count() >= minComments
}

// remark is a comment as the page shows it.
type remark struct {
	integration.Comment
	Depth   int // How many it is under.
	Hides   int // How many replies fold away with it.
	Replies []remark
}

// The lines beside comments take turns in this many colours, and go in by less from deep on.
const (
	hues = 4
	deep = 6
)

// Class is the colour of its line, and whether it is deep.
func (r remark) Class() string {
	class := "hue-" + strconv.Itoa(r.Depth%hues)
	if r.Depth >= deep {
		class += " deep"
	}
	return class
}

func remarks(comments []integration.Comment, depth int) (shown []remark) {
	for _, c := range comments {
		shown = append(shown, remark{c, depth, integration.Thread{Replies: c.Replies}.Count(), remarks(c.Replies, depth+1)})
	}
	return shown
}

// missing is the page for a thread that isn't held here.
func (s *server) missing(w http.ResponseWriter, r *http.Request, original string) {
	at := view{Source: "hn"}
	if r.PathValue("sub") != "" {
		at.Source = "reddit"
	}
	look, done := s.chooseLook(w, r, at, "thumbnails", "zoom")
	if done {
		return
	}
	places, err := s.places(r, view{}, "News", store.Midnight(time.Now()))
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	s.render(w, "missing.gohtml", map[string]any{"Look": look, "Original": original, "Places": places, "Title": "Not Found · Today"})
}

// thread is an item's comments, from where they are.
func (s *server) thread(ctx context.Context, i store.Item) (integration.Thread, error) {
	from := integration.Reddit
	if i.Thread() != "" {
		from = integration.HackerNews
	}
	discusser, ok := integration.Find[integration.Discusser](s.registry, from)
	if !ok {
		return integration.Thread{}, errors.New("nothing gives this item's comments")
	}
	ctx, cancel := context.WithTimeout(ctx, threadWait)
	defer cancel()
	return discusser.Thread(ctx, i)
}
