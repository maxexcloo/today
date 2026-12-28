package bookorbit

import (
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"

	"github.com/maxexcloo/today/internal/integration"
)

const (
	coverPath = "/bookorbit/cover/"
	maxCover  = 10 << 20
)

var coverID = regexp.MustCompile(`^[0-9]{1,19}$`)

// SVGs are left out because they can hold scripts.
var coverType = regexp.MustCompile(`(?i)^image/(avif|gif|jpeg|png|webp)\s*(;|$)`)

// cover is where a book's cover is served here. The version is only there so that a new cover isn't taken from
// the browser's cache.
func cover(id, version string) string {
	if version == "" {
		return coverPath + id
	}
	return coverPath + id + "?" + url.Values{"v": {version}}.Encode()
}

// serveCover passes on a book's cover, as only this app has the key for it. Nothing of a failure is shown.
func (s *Service) serveCover(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !coverID.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, s.conf.URL+"/api/v1/books/"+id+"/thumbnail", nil)
	if err != nil {
		integration.Fail(w, err)
		return
	}
	req.Header = s.header()
	res, err := s.client.Do(req)
	if err != nil {
		if r.Context().Err() == nil {
			log.Printf("Cover: %v", err)
		}
		http.Error(w, "BookOrbit didn't answer", http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	kind := res.Header.Get("Content-Type")
	switch {
	case res.StatusCode == http.StatusNotFound:
		http.NotFound(w, r)
		return
	case res.StatusCode != http.StatusOK || !coverType.MatchString(kind) || res.ContentLength > maxCover:
		http.Error(w, "BookOrbit sent no cover", http.StatusBadGateway)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("Content-Type", kind)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if n, err := io.Copy(w, io.LimitReader(res.Body, maxCover+1)); n > maxCover || err != nil {
		panic(http.ErrAbortHandler) // Ends the answer early, so that no browser keeps part of a cover.
	}
}
