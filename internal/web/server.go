// Package web is the pages: what each address shows, the buttons on it, and search. It knows the connected
// services only by the registry, and what is stored only by the store.
package web

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

const (
	font          = "inter-4.1.woff2"
	versionLength = 12 // Of a file's hash, in its address.
)

// Options are what the pages are made of.
type Options struct {
	Client   *http.Client // For the titles of links saved here.
	Files    fs.FS        // Holding static and templates.
	Registry *integration.Registry
	Store    *store.Store
}

type server struct {
	client   *http.Client
	pages    *template.Template
	registry *integration.Registry
	store    *store.Store
}

// New serves the pages and the buttons on them. It has no sign-in, so it must stay behind one.
func New(o Options) http.Handler {
	s := &server{client: o.Client, registry: o.Registry, store: o.Store}
	hashes := hashStatic(o.Files)
	s.pages = template.Must(template.New("").Funcs(template.FuncMap{
		"ago": ago, "capital": capital, "day": day, "domain": store.Domain, "karakeep": func() bool { return s.registry.Has(integration.Karakeep) }, "local": local,
		// A file's address changes with what is in it, so that browsers can keep it and a page can tell its scripts are old.
		"heading": func(title string) string { return strings.TrimSuffix(title, " · Today") }, "static": func(name string) string { return "/static/" + name + "?v=" + hashes["/static/"+name][:versionLength] },
		"plural": plural, "source": func(kind string) string { return sourceNames[kind] }, "thousands": thousands,
	}).ParseFS(o.Files, "templates/*.gohtml"))
	return s.handler(o.Files, hashes)
}

func (s *server) handler(files fs.FS, hashes map[string]string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.home)
	mux.HandleFunc("/api/", answer(func(*http.Request) (any, error) { return nil, sql.ErrNoRows }))
	mux.HandleFunc("/api/briefing", answer(s.briefingJSON))
	mux.HandleFunc("/api/item", answer(s.threadJSON))
	mux.HandleFunc("/api/queue", answer(s.queueJSON))
	mux.HandleFunc("/api/r/{sub}/comments/{id}/{rest...}", answer(s.threadJSON))
	mux.HandleFunc("/api/saved", answer(s.savedJSON))
	mux.HandleFunc("/api/search", answer(s.searchJSON))
	mux.HandleFunc("/api/stories", answer(s.storiesJSON))
	mux.HandleFunc("/api/subreddits", answer(s.subredditsJSON))
	if s.registry.Has(integration.BookOrbit) {
		mux.HandleFunc("GET /books", s.today(view{Source: "book"}))
		mux.HandleFunc("GET /books/{sub}", s.today(view{Source: "book"}))
	}
	mux.HandleFunc("GET /channel/{sub}", s.today(view{Source: "youtube"}))
	mux.HandleFunc("POST /edit", s.edit)
	mux.HandleFunc("GET /feeds", s.today(view{Source: "feed"}))
	mux.HandleFunc("GET /front", s.today(view{Source: "hn"}))
	mux.HandleFunc("GET /hn", s.today(view{Source: "hn"}))
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "ok") })
	mux.HandleFunc("GET /item", s.discussion)
	mux.HandleFunc("GET /item/{id}", s.discussion)
	mux.HandleFunc("/mcp", s.mcp)
	mux.HandleFunc("GET /player/queue", answer(s.playerQueue))
	mux.HandleFunc("GET /podcasts", s.today(view{Source: "podcast"}))
	mux.HandleFunc("GET /podcasts/{sub}", s.today(view{Source: "podcast"}))
	mux.HandleFunc("GET /queue", s.today(view{Source: "queue"}))
	mux.HandleFunc("GET /queue/in-progress", s.today(view{Source: "inprogress"}))
	mux.HandleFunc("GET /queue/playlist", s.today(view{Source: "own"}))
	mux.HandleFunc("GET /queue/unplayed", s.today(view{Source: "unplayed"}))
	for _, q := range s.queueServices() {
		mux.HandleFunc("GET /queue/"+q.Name, s.today(view{Source: "queue", Queued: q.Name}))
	}
	mux.HandleFunc("GET /r/{sub}/comments/{id}/{rest...}", s.discussion)
	mux.HandleFunc("GET /reddit", s.today(view{Source: "reddit"}))
	mux.HandleFunc("GET /tv", s.today(view{Source: "stremio"}))
	mux.HandleFunc("GET /tv/{sub}", s.today(view{Source: "stremio"}))
	mux.HandleFunc("GET /youtube", s.today(view{Source: "youtube"}))
	for _, end := range []string{"", "/{$}"} { // Reddit's own addresses end in a slash.
		mux.HandleFunc("GET /r/{sub}"+end, s.today(view{Source: "reddit"}))
		mux.HandleFunc("GET /r/{sub}/new"+end, s.today(view{Source: "reddit", Sort: "new"}))
		mux.HandleFunc("GET /r/{sub}/top"+end, s.today(view{Source: "reddit", Sort: "top"}))
	}
	mux.HandleFunc("GET /item/{id}/position", answer(s.position))
	mux.HandleFunc("POST /item/{id}/position", s.setPosition)
	mux.HandleFunc("POST /item/{id}/rating", s.rate)
	mux.HandleFunc("POST /item/{id}/read", s.mark(s.store.Read))
	mux.HandleFunc("POST /item/{id}/skip", s.mark(s.store.Skip))
	mux.HandleFunc("POST /item/{id}/unread", s.mark(s.store.MarkUnread))
	mux.HandleFunc("POST /item/{id}/unskip", s.mark(s.store.Unskip))
	mux.HandleFunc("POST /item/{id}/watch", s.watch)
	if s.registry.Has(integration.Karakeep) {
		mux.HandleFunc("GET /saved", s.today(view{Source: "saved"}))
		mux.HandleFunc("GET /saved/unsorted", s.today(view{Source: "saved", Kept: "unsorted"}))
		for _, each := range everySaved {
			mux.HandleFunc("GET /saved/"+each.name, s.today(view{Source: "saved", Kept: each.name}))
		}
		mux.HandleFunc("POST /item/{id}/move", s.moveItem)
		mux.HandleFunc("POST /save", s.save)
	}
	if s.registry.Has(integration.Karakeep) || s.registry.Has(integration.PocketCasts) {
		mux.HandleFunc("POST /item/{id}/save", s.saveItem)
	}
	mux.HandleFunc("GET /lists/{id}", s.today(view{Source: "list"}))
	mux.HandleFunc("GET /item/{id}/lists", s.itemLists)
	mux.HandleFunc("POST /item/{id}/lists", s.fileItem)
	mux.HandleFunc("POST /lists", s.createList)
	mux.HandleFunc("GET /lists/{id}/delete", s.manageList(true))
	mux.HandleFunc("GET /lists/{id}/rename", s.manageList(false))
	mux.HandleFunc("POST /lists/{id}/delete", s.deleteList)
	mux.HandleFunc("POST /lists/{id}/rename", s.renameList)
	mux.HandleFunc("GET /search", s.searchPage)
	mux.HandleFunc("GET /settings", s.settings)
	mux.HandleFunc("GET /settings/preferences", func(w http.ResponseWriter, r *http.Request) {
		// The View menu's links lead here from a form that was refused.
		http.Redirect(w, r, "/settings?"+r.URL.RawQuery, http.StatusSeeOther)
	})
	mux.HandleFunc("POST /settings/disconnect", s.disconnect)
	mux.HandleFunc("POST /settings/preferences", s.savePreferences)
	mux.HandleFunc("POST /settings/sync", s.syncNow)
	mux.Handle("GET /static/", serveStatic(files, hashes))
	if s.registry.Has(integration.YouTube) {
		mux.HandleFunc("GET /playlist", s.today(view{Source: "list"}))
	}
	for _, each := range s.registry.All() {
		if pairer, ok := integration.Find[integration.Pairer](s.registry, each.Meta().ID); ok {
			mux.HandleFunc("GET "+pairer.Prompt().Address, s.pairPage(each.Meta(), pairer))
		}
	}
	for _, each := range integration.Each[integration.Router](s.registry) {
		for pattern, handler := range each.Routes() {
			mux.HandleFunc(pattern, handler)
		}
	}
	protected := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Each show's audio is on a host of its own. Stremio's stills are passed on to TMDB's, which must be allowed too.
		w.Header().Set("Content-Security-Policy", "default-src 'self'; form-action 'self' https://accounts.google.com; frame-ancestors 'none'; frame-src https://www.youtube-nocookie.com; img-src 'self' https://episodes.metahub.space https://i.ytimg.com https://image.tmdb.org https://images.metahub.space https://static.pocketcasts.com; media-src 'self' https:")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		protected.ServeHTTP(w, r)
	})
}

// hashStatic gives the hash of each of the styles, scripts and pictures by its path.
func hashStatic(files fs.FS) map[string]string {
	hashes := map[string]string{}
	if err := fs.WalkDir(files, "static", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := fs.ReadFile(files, path)
		hashes["/"+path] = fmt.Sprintf("%x", sha256.Sum256(content))
		return err
	}); err != nil {
		panic(err) // They are built into the app, as the templates are.
	}
	return hashes
}

// serveStatic serves them. Browsers keep one asked for by its hash, or the font, whose name has its version, for good.
// Any other address, such as one from before a deploy, still answers, and is asked for again each time.
func serveStatic(files fs.FS, hashes map[string]string) http.Handler {
	static := http.FileServerFS(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hash := hashes[r.URL.Path]; hash != "" {
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("ETag", `"`+hash+`"`)
			if r.URL.Path == "/static/"+font || r.URL.Query().Get("v") == hash[:versionLength] {
				w.Header().Set("Cache-Control", "max-age=31536000, immutable")
			}
		}
		static.ServeHTTP(w, r)
	})
}

func fail(w http.ResponseWriter, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "Not found", http.StatusNotFound)
		return
	}
	integration.Fail(w, err)
}

func (s *server) render(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.pages.ExecuteTemplate(w, name, data); err != nil {
		log.Print(err)
	}
}

// changed answers a button. The page's script changes the button itself; without it, go back to
// the same row.
func changed(w http.ResponseWriter, r *http.Request, id int64) {
	if r.Header.Get("Sec-Fetch-Dest") == "empty" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, cameFrom(r).String()+"#"+itoa(id), http.StatusSeeOther)
}

// cameFrom is the page here that a form was sent from.
func cameFrom(r *http.Request) *url.URL {
	if from, err := url.Parse(r.Referer()); err == nil && from.Host == r.Host {
		return &url.URL{Path: from.Path, RawQuery: from.RawQuery}
	}
	return &url.URL{Path: "/"}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
