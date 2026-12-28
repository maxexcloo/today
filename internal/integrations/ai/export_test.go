package ai

type (
	Candidate = candidate
	Ranking   = ranking
)

const (
	BatchSize       = batchSize
	BriefingStories = briefingStories
	MaxBatches      = maxBatches
	MaxExamples     = maxExamples
	MaxHistory      = maxHistory
	MaxPrompt       = maxPrompt
)

var (
	Acted       = (*Service).acted
	BriefingDue = briefingDue
	Rank        = rank
)
