package ai

import (
	"time"

	"github.com/maxexcloo/today/internal/store"
)

type Ranking = ranking

const (
	BatchSize       = batchSize
	BriefingStories = briefingStories
	MaxBatches      = maxBatches
	MaxPrompt       = maxPrompt
	MaxSimilar      = maxSimilar
	MaxSummaryRunes = maxSummaryRunes
	MinVotes        = minVotes
)

var (
	Acted       = (*Service).acted
	Alike       = alike
	BriefingDue = briefingDue
	Excerpts    = excerpts
	Grounded    = grounded
	ParseScores = parseScores
	Recall      = recall
)

// Rank is what the model is asked about a batch.
func Rank(p *past, batch []store.Item) Ranking {
	r, _ := rank(p, batch)
	return r
}

// Elapse is as if stories were last ranked longer ago.
func Elapse(s *Service, by time.Duration) { s.ranked.Add(-int64(by / time.Second)) }
