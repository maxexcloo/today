// Package ai asks an OpenAI-compatible model which stories the reader will like, for a briefing on them and
// for summaries of their comments.
package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// Service is the model and what it is asked for.
type Service struct {
	briefings, scores *integration.Job

	client  *http.Client
	conf    config.OpenAI
	section func(source string) string // The sidebar's section a source is in.
	store   *store.Store
}

// New is one that isn't started yet.
func New(conf config.OpenAI, st *store.Store, section func(source string) string) *Service {
	// Models can take longer to answer than other sources.
	s := &Service{client: &http.Client{Timeout: 2 * time.Minute}, conf: conf, section: section, store: st}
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

func (s *Service) ask(ctx context.Context, prompt string, input any) (string, error) {
	encoded, err := json.Marshal(input)
	if err != nil {
		return "", err
	}
	type message struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	content, err := integration.Request(ctx, s.client, http.MethodPost, s.conf.URL+"/chat/completions", http.Header{"Authorization": {"Bearer " + s.conf.Key}},
		map[string]any{"model": s.conf.Model, "messages": []message{{"system", prompt}, {"user", string(encoded)}}})
	if err != nil {
		return "", err
	}
	var reply struct{ Choices []struct{ Message message } }
	if err := json.Unmarshal(content, &reply); err != nil {
		return "", err
	}
	if len(reply.Choices) == 0 || strings.TrimSpace(reply.Choices[0].Message.Content) == "" {
		return "", errors.New("the model's reply is empty")
	}
	return strings.TrimSpace(reply.Choices[0].Message.Content), nil
}

// decodeReply reads a reply's JSON, which may be in a code block.
func decodeReply(reply string, into any) error {
	start, end := strings.Index(reply, "{"), strings.LastIndex(reply, "}")
	if start < 0 || end < start {
		return errors.New("the model's reply has no JSON")
	}
	if err := json.Unmarshal([]byte(reply[start:end+1]), into); err != nil {
		return fmt.Errorf("the model's reply: %w", err)
	}
	return nil
}

// size is how many bytes a value takes in a list in the prompt.
func size(value any) int {
	encoded, _ := json.Marshal(value) // Only text, numbers, lists and maps are given.
	return len(encoded) + 1
}

func clip(text string, limit int) string {
	runes := []rune(text)
	return string(runes[:min(limit, len(runes))])
}
