// Package ai asks an OpenAI-compatible model which stories the reader will like, for a briefing on them and
// for summaries of their comments.
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// Service is the model and what it is asked for.
type Service struct {
	briefings, scores *integration.Job

	ranked atomic.Int64 // When stories were last ranked without a failure, in seconds, or 0 to rank any soon.

	client  *http.Client
	conf    config.OpenAI
	section func(source string) string // The sidebar's section a source is in.
	store   *store.Store
}

// New is one that isn't started yet.
func New(conf config.OpenAI, st *store.Store, section func(source string) string) *Service {
	// Models can take longer to answer than other sources.
	s := &Service{client: integration.KeyClient(&http.Client{Timeout: 2 * time.Minute}), conf: conf, section: section, store: st}
	s.briefings = integration.NewJob(integration.AI, integration.BriefingJob, time.Hour, s.UpdateBriefing)
	s.scores = integration.NewJob(integration.AI, integration.RankingJob, 15*time.Minute, s.UpdateScores)
	return s
}

// Meta describes it.
func (s *Service) Meta() integration.Meta {
	return integration.Meta{ID: integration.AI, Name: "AI", Configured: s.conf.URL != "", Env: []string{"OPENAI_BASE_URL", "OPENAI_API_KEY", "OPENAI_MODEL"}}
}

// Connected is whether it is set up, as its key is its sign-in.
func (s *Service) Connected(context.Context) bool { return s.conf.URL != "" }

// Start ranks stories and writes briefings in the background.
func (s *Service) Start(ctx context.Context) {
	s.scores.Start(ctx)
	s.briefings.Start(ctx)
}

// SyncNow asks for both soon. A briefing is still only made when one is due.
func (s *Service) SyncNow() {
	s.ranked.Store(0)
	s.scores.SyncNow()
	s.briefings.SyncNow()
}

// Status is that of both together.
func (s *Service) Status() integration.Status {
	return integration.Together(integration.AI, "AI", s.briefings.Status(), s.scores.Status())
}

// Reports are the statuses for the footer of each that is on.
func (s *Service) Reports() []integration.Status {
	p, err := s.store.Preferences(context.Background())
	if err != nil {
		log.Printf("Preferences: %v", err)
	}
	var on []integration.Status
	if p.Briefing {
		on = append(on, s.briefings.Status())
	}
	if p.Ranking {
		on = append(on, s.scores.Status())
	}
	return on
}

// ask gives the model's reply. No error of it holds an answer, as one can quote what was sent.
func (s *Service) ask(ctx context.Context, prompt string, input any) (string, error) {
	type message struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	content, err := integration.Request(ctx, s.client, http.MethodPost, s.conf.URL+"/chat/completions", http.Header{"Authorization": {"Bearer " + s.conf.Key}},
		map[string]any{"model": s.conf.Model, "messages": []message{{"system", prompt}, {"user", encode(input)}}})
	if status, ok := errors.AsType[*integration.StatusError](err); ok {
		return "", &integration.StatusError{Code: status.Code, Message: fmt.Sprintf("the model answered %d %s", status.Code, http.StatusText(status.Code))}
	}
	if err != nil {
		return "", err
	}
	var reply struct{ Choices []struct{ Message message } }
	if err := json.Unmarshal(content, &reply); err != nil {
		return "", errors.New("the model's answer isn't in the usual form")
	}
	if len(reply.Choices) == 0 || strings.TrimSpace(reply.Choices[0].Message.Content) == "" {
		return "", errors.New("the model's reply is empty")
	}
	return strings.TrimSpace(reply.Choices[0].Message.Content), nil
}

// encode is a value as JSON for a prompt, without the longer forms of &, < and > that only a page needs.
func encode(value any) string {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	encoder.Encode(value) // Only text, numbers, lists and maps are given.
	return strings.TrimSpace(b.String())
}

func clip(text string, limit int) string {
	runes := []rune(text)
	return string(runes[:min(limit, len(runes))])
}
