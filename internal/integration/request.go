package integration

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
)

// KeyClient is a client for a service that is sent a key. It never follows a redirect, as a sign-in proxy's would
// pass for the service's own answer, and always has a timeout.
func KeyClient(shared *http.Client) *http.Client {
	own := *shared
	own.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	own.Timeout = cmp.Or(own.Timeout, 45*time.Second)
	return &own
}

// Request sends body as JSON when there is one and returns the response's body. An answer that quotes a
// credential from the header is kept out of the error's text.
func Request(ctx context.Context, client *http.Client, method, address string, header http.Header, body any) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, reader)
	if err != nil {
		return nil, err
	}
	if header != nil {
		req.Header = header.Clone()
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	content, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 {
		message := fmt.Sprintf("%s %s: %s: %.300s", method, req.URL.Path, res.Status, withoutSecrets(string(content), header))
		return nil, &StatusError{Code: res.StatusCode, Message: message, Body: content, Header: res.Header}
	}
	return content, nil
}

// withoutSecrets is text without the credentials sent in a header.
func withoutSecrets(text string, header http.Header) string {
	for name, values := range header {
		if !slices.Contains([]string{"Authorization", "Cookie", "X-Auth-Token"}, http.CanonicalHeaderKey(name)) {
			continue
		}
		for _, value := range values {
			if secret := strings.TrimPrefix(value, "Bearer "); secret != "" {
				text = strings.ReplaceAll(text, secret, "…")
			}
		}
	}
	return text
}

// StatusError is an answer other than success. Its body and header can have anything in them, so they are for
// deciding what to do and are never logged or shown.
type StatusError struct {
	Code    int
	Message string
	Body    []byte
	Header  http.Header
}

func (e *StatusError) Error() string { return e.Message }

// GetJSON reads an address's JSON.
func GetJSON(ctx context.Context, client *http.Client, address string, into any) error {
	content, err := Request(ctx, client, http.MethodGet, address, nil, nil)
	if err != nil {
		return err
	}
	return json.Unmarshal(content, into)
}

// IsStatus is whether an error is an answer with a status.
func IsStatus(err error, code int) bool {
	var status *StatusError
	return errors.As(err, &status) && status.Code == code
}

// Object is JSON to send.
type Object map[string]any

// Fail answers a request that went wrong here, and logs why.
func Fail(w http.ResponseWriter, err error) {
	log.Print(err)
	http.Error(w, "Something went wrong. Try again shortly.", http.StatusInternalServerError)
}
