// Package bookorbit brings the eBooks and audiobooks the reader is reading, wants to read or added lately in
// BookOrbit. It only reads: nothing pressed here is sent there.
package bookorbit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

const (
	every     = 30 * time.Minute
	maxPages  = 10 // Of books being read or to read.
	pageSize  = 100
	recentTop = 50 // How many of the last books added are read.
)

// Service is the reader's BookOrbit.
type Service struct {
	*integration.Job
	client *http.Client
	conf   config.BookOrbit
	store  *store.Store
}

// New is one that isn't started yet.
func New(conf config.BookOrbit, client *http.Client, st *store.Store) *Service {
	own := *client
	// BookOrbit has no reason to send the key anywhere else.
	own.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	s := &Service{client: &own, conf: conf, store: st}
	s.Job = integration.NewJob(integration.BookOrbit, "BookOrbit", every, s.Update)
	return s
}

// Meta describes it.
func (s *Service) Meta() integration.Meta {
	return integration.Meta{ID: integration.BookOrbit, Name: "BookOrbit", Section: "Media", Source: "book", Label: "Books", Follows: "Libraries", Configured: s.conf.URL != "",
		Env: []string{"BOOKORBIT_URL", "BOOKORBIT_PUBLIC_URL", "BOOKORBIT_API_KEY"}}
}

// Connected is whether it is set up, as its key is its sign-in.
func (s *Service) Connected(context.Context) bool { return s.conf.URL != "" }

// Routes serve the books' covers.
func (s *Service) Routes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{"GET " + coverPath + "{id}": s.serveCover}
}

func (s *Service) header() http.Header {
	return http.Header{"Authorization": {"Bearer " + s.conf.Key}}
}

// book is one as BookOrbit gives it. Anything but its ID can be missing or null.
type book struct {
	ID              int64
	LibraryID       int64
	Title           string
	Authors         []string
	ReadingProgress *float64
	ReadStatus      struct{ Status string }
	AddedAt         string
	HasCover        bool
	CoverVersion    string
}

// Update saves the libraries, the books being read or to read and those added lately. When only some of them
// answer, those are still saved.
func (s *Service) Update(ctx context.Context) error {
	active, whole, failed := s.active(ctx)
	recent, _, _, err := s.query(ctx, integration.Object{"pagination": integration.Object{"page": 0, "size": recentTop}})
	// Of a book in both, the later answer is saved last.
	return errors.Join(failed, err, s.store.SaveBooks(ctx, append(active, recent...), whole), s.libraries(ctx))
}

// libraries saves the names of the libraries. Ones missing are kept unless every one in the answer could be read.
func (s *Service) libraries(ctx context.Context) error {
	content, err := integration.Request(ctx, s.client, http.MethodGet, s.conf.URL+"/api/v1/libraries", s.header(), nil)
	if err != nil {
		return err
	}
	var answer []json.RawMessage
	if json.Unmarshal(content, &answer) != nil || answer == nil {
		return errors.New("BookOrbit's answer has no libraries in it")
	}
	var follows []store.Follow
	for _, each := range answer {
		var library struct {
			ID   int64
			Name string
		}
		if json.Unmarshal(each, &library) != nil || library.ID <= 0 {
			continue
		}
		if name := strings.TrimSpace(library.Name); name != "" {
			follows = append(follows, store.Follow{ID: strconv.FormatInt(library.ID, 10), Title: name})
		}
	}
	if len(follows) == 0 && len(answer) > 0 {
		return fmt.Errorf("none of BookOrbit's %d libraries could be read", len(answer))
	}
	return s.store.SetFollows(ctx, integration.BookOrbit, follows, len(follows) == len(answer))
}

// active are the books being read or to read, and whether those are surely all of them.
func (s *Service) active(ctx context.Context) (books []store.Book, whole bool, err error) {
	filter := integration.Object{"type": "group", "join": "AND", "rules": []integration.Object{
		{"type": "rule", "field": "readStatus", "operator": "includesAny", "value": store.ActiveBooks},
	}}
	whole = true
	for page := range maxPages {
		found, given, total, err := s.query(ctx, integration.Object{"filter": filter, "pagination": integration.Object{"page": page, "size": pageSize}})
		books = append(books, found...)
		if err != nil {
			return books, false, err
		}
		whole = whole && len(found) == given
		if given < pageSize {
			return books, whole && len(books) > 0 && len(books) >= total, nil
		}
	}
	return books, false, nil
}

// query asks for books, the last added first, and gives how many were in the answer and match in
// all. Those without an ID, or
// that can't be read, are left out.
func (s *Service) query(ctx context.Context, body integration.Object) (books []store.Book, given, total int, err error) {
	body["sort"] = []integration.Object{{"field": "addedAt", "dir": "desc"}}
	content, err := integration.Request(ctx, s.client, http.MethodPost, s.conf.URL+"/api/v1/books/query", s.header(), body)
	if err != nil {
		return nil, 0, 0, err
	}
	var answer struct {
		Items []json.RawMessage
		Total int // Zero when it doesn't say.
	}
	if json.Unmarshal(content, &answer) != nil || answer.Items == nil {
		return nil, 0, 0, errors.New("BookOrbit's answer has no books in it")
	}
	for _, item := range answer.Items {
		var b book
		if json.Unmarshal(item, &b) == nil && b.ID > 0 {
			books = append(books, s.stored(b))
		}
	}
	if len(books) == 0 && len(answer.Items) > 0 {
		return nil, 0, 0, fmt.Errorf("none of BookOrbit's %d books could be read", len(answer.Items))
	}
	return books, len(answer.Items), answer.Total, nil
}

// stored is a book as it is kept here.
func (s *Service) stored(b book) store.Book {
	id := strconv.FormatInt(b.ID, 10)
	var authors []string
	for _, author := range b.Authors {
		if author = strings.TrimSpace(author); author != "" {
			authors = append(authors, author)
		}
	}
	added, _ := time.Parse(time.RFC3339, b.AddedAt) // Zero when it isn't known.
	kept := store.Book{
		ID: id, Title: strings.TrimSpace(b.Title), Authors: strings.Join(authors, ", "), URL: s.conf.PublicURL + "/book/" + id,
		At: added, Status: b.ReadStatus.Status, Progress: percent(b.ReadingProgress),
	}
	if b.LibraryID > 0 {
		kept.Library = strconv.FormatInt(b.LibraryID, 10)
	}
	if b.HasCover {
		kept.Picture = cover(id, b.CoverVersion)
	}
	return kept
}

// percent is how far the reader is in a book, given as a fraction or already from 0 to 100.
func percent(progress *float64) int {
	if progress == nil {
		return 0
	}
	p := *progress
	if p > 0 && p <= 1 {
		p *= 100
	}
	return int(math.Round(min(max(p, 0), 100)))
}
