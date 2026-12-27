package main

import (
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// These are the paths under which Redlib serves Reddit's media. No part may start with a dot or be
// encoded.
var mediaPath = regexp.MustCompile(`^/(emoji|emote|hls|img|preview|static|style|thumb|vid)(/[\w=~+@:-][\w.=~+@:-]*)+$`)

// SVGs are left out because they can hold scripts.
var mediaType = regexp.MustCompile(`(?i)^(image/(avif|gif|jpeg|png|webp)|video/[\w.-]+|audio/[\w.-]+|application/(x-mpegurl|vnd\.apple\.mpegurl))\s*(;|$)`)

// mediaClient has no limit on the whole response, as a long video is fetched as it plays.
var mediaClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport:     &http.Transport{Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: true, IdleConnTimeout: 90 * time.Second, ResponseHeaderTimeout: 30 * time.Second},
}

// local is where this app serves media held with Redlib's full address.
func local(address string) string {
	link, err := url.Parse(address)
	if err != nil || address == "" {
		return ""
	}
	return "/media" + link.RequestURI()
}

// serveMedia passes on Reddit's media from Redlib, which may have a sign-in the reader hasn't used.
func (r redlib) serveMedia(w http.ResponseWriter, req *http.Request) {
	path := strings.TrimPrefix(req.URL.EscapedPath(), "/media")
	if !mediaPath.MatchString(path) {
		http.NotFound(w, req)
		return
	}
	out, err := http.NewRequestWithContext(req.Context(), req.Method, r.url+path, nil)
	if err != nil {
		fail(w, err)
		return
	}
	out.URL.RawQuery = req.URL.RawQuery
	out.Header.Set("Accept-Encoding", "identity") // Keeps lengths and ranges as they are.
	for _, name := range []string{"If-Match", "If-Modified-Since", "If-None-Match", "If-Range", "If-Unmodified-Since", "Range"} {
		if value := req.Header.Get(name); value != "" {
			out.Header.Set(name, value)
		}
	}
	res, err := mediaClient.Do(out)
	if err != nil {
		if req.Context().Err() == nil {
			log.Printf("Media: %v", err)
		}
		http.Error(w, "Redlib didn't answer", http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusOK || res.StatusCode == http.StatusPartialContent:
		if !mediaType.MatchString(res.Header.Get("Content-Type")) {
			http.Error(w, "Not media", http.StatusBadGateway)
			return
		}
	case res.StatusCode == http.StatusNotModified:
	case res.StatusCode >= 400:
		if value := res.Header.Get("Content-Range"); value != "" {
			w.Header().Set("Content-Range", value)
		}
		http.Error(w, http.StatusText(res.StatusCode), res.StatusCode)
		return
	default:
		http.Error(w, "Redlib sent something else", http.StatusBadGateway)
		return
	}
	for _, name := range []string{"Accept-Ranges", "Cache-Control", "Content-Length", "Content-Range", "Content-Type", "Etag", "Expires", "Last-Modified"} {
		if value := res.Header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	w.WriteHeader(res.StatusCode)
	io.Copy(w, res.Body)
}
