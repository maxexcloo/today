package ai

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"text/tabwriter"
	"time"

	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/store"
)

const maxHeld = 100 // Of each kind.

// trial is a way of ranking to compare with the others.
type trial struct {
	name   string
	scores map[int64]float64
}

// Measure ranks the reader's newest choices by their earlier ones, and writes how well those they liked come above
// the rest. It writes only totals, and only reads the store. A model is asked too when one is given.
//
// When a choice was made isn't kept, so the story's own date stands for it. The line between earlier and newest goes
// by the stories disliked and passed over, as likes brought in from elsewhere can have any date.
func Measure(ctx context.Context, conf config.OpenAI, st *store.Store, w io.Writer) error {
	s := New(conf, st, nil)
	acted, err := s.acted(ctx)
	if err != nil {
		return err
	}
	var against []time.Time
	for kind, items := range acted {
		if signals[kind].worth < 0 {
			for _, i := range items {
				against = append(against, i.At)
			}
		}
	}
	if len(against) < 4 {
		return errors.New("too few stories were disliked or passed over to measure by")
	}
	slices.SortFunc(against, time.Time.Compare)
	line := against[len(against)*3/4]

	earlier, held, total := make([][]store.Item, len(acted)), make([][]store.Item, len(acted)), 0
	var all []store.Item
	kinds := map[int64]store.Signal{}
	for kind, items := range acted {
		for _, i := range items {
			if i.At.Before(line) {
				earlier[kind] = append(earlier[kind], i)
				total++
			} else {
				held[kind] = append(held[kind], i)
			}
		}
		if signals[kind].signal == store.Opened {
			continue // Opening one says too little to judge by, but it is still an example.
		}
		held[kind] = spread(held[kind], maxHeld)
		for _, i := range held[kind] {
			kinds[i.ID] = signals[kind].signal
		}
		all = append(all, held[kind]...)
	}
	if total < minExamples {
		return errors.New("too few earlier choices to learn from")
	}
	slices.SortStableFunc(all, func(x, y store.Item) int { return cmp.Compare(place(x), place(y)) })

	p := recall(earlier)
	trials := []trial{{"Points & Section", baseline(earlier, all)}, {"Newest Examples Alone", map[int64]float64{}}, {"Chosen Examples Alone", map[int64]float64{}}}
	sent, batches := 0, 0
	for batch := range slices.Chunk(all, batchSize) {
		input, used := rank(p, batch)
		sent += len(rankingPrompt) + len(encode(input))
		batches++
		for _, i := range batch {
			found := p.likeness(i)
			trials[1].scores[i.ID], trials[2].scores[i.ID] = p.lean(found, p.newest()), p.lean(found, used)
		}
	}
	unscored := 0
	if conf.URL != "" {
		model := trial{"Model", map[int64]float64{}}
		for batch := range slices.Chunk(all, batchSize) {
			if _, err := s.score(ctx, p, batch, func(scores map[int64]int) error {
				for id, score := range scores {
					model.scores[id] = float64(score)
				}
				return nil
			}); err != nil {
				return err
			}
		}
		for _, i := range all {
			if _, ok := model.scores[i.ID]; !ok {
				model.scores[i.ID] = 50 // As the app counts it.
				unscored++
			}
		}
		trials = append(trials, model)
	}

	fmt.Fprintf(w, "Held back from the last %d days: %d disliked, %d saved, %d liked and %d passed over. Earlier choices: %d.\n",
		int(time.Since(line).Hours()/24)+1, len(held[0]), len(held[1]), len(held[2]), len(held[4]), total)
	fmt.Fprintf(w, "Requests of %d stories: %d, of about %d tokens each. Left unscored: %d.\n\n", batchSize, batches, sent/4/max(1, batches), unscored)
	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(table, "Pairs in the Right Order\tLiked/Disliked\tSaved/Disliked\tLiked/Passed\tSaved/Passed\tYes in Top Fifth\t")
	for _, t := range trials {
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\t\n", t.name,
			ordered(t.scores, all, kinds, store.Liked, store.Disliked), ordered(t.scores, all, kinds, store.Saved, store.Disliked),
			ordered(t.scores, all, kinds, store.Liked, store.Passed), ordered(t.scores, all, kinds, store.Saved, store.Passed), top(t.scores, all, kinds))
	}
	yes := len(held[1]) + len(held[2])
	fmt.Fprintf(table, "By Chance\t50%%\t50%%\t50%%\t50%%\t%s\t\n", percent(float64(yes), float64(len(all))))
	return table.Flush()
}

// spread is up to limit of the items, evenly spaced.
func spread(items []store.Item, limit int) []store.Item {
	if len(items) <= limit {
		return items
	}
	var some []store.Item
	for n := range limit {
		some = append(some, items[n*len(items)/limit])
	}
	return some
}

// baseline scores items by how often the reader said yes to their section before, and by where their points come
// among those of the same source.
func baseline(earlier [][]store.Item, items []store.Item) map[int64]float64 {
	yes, count := map[string]float64{}, map[string]float64{}
	for kind, all := range earlier {
		for _, i := range all {
			count[place(i)]++
			if signals[kind].worth > 0 {
				yes[place(i)]++
			}
		}
	}
	scores := map[int64]float64{}
	for _, i := range items {
		below, all := 0.0, 0.0
		for _, other := range items {
			if other.Source == i.Source {
				all++
				if other.Points < i.Points {
					below++
				}
			}
		}
		scores[i.ID] = (yes[place(i)]+1)/(count[place(i)]+2) + below/all
	}
	return scores
}

// lean is which way some examples point for a story, by how like it each is, as a stand-in for a model.
func (p *past) lean(likeness map[int]float64, examples []int) (score float64) {
	for _, n := range examples {
		score += likeness[n] * signals[p.items[n].kind].worth
	}
	return score
}

// ordered is how many pairs of a better and a worse kind from the same source are in that order. One of the same score
// counts half.
func ordered(scores map[int64]float64, items []store.Item, kinds map[int64]store.Signal, better, worse store.Signal) string {
	right, pairs := 0.0, 0.0
	for _, x := range items {
		for _, y := range items {
			if x.Source != y.Source || kinds[x.ID] != better || kinds[y.ID] != worse {
				continue
			}
			pairs++
			switch {
			case scores[x.ID] > scores[y.ID]:
				right++
			case scores[x.ID] == scores[y.ID]:
				right += 0.5
			}
		}
	}
	return percent(right, pairs)
}

// top is how many of the best fifth of each source the reader said yes to.
func top(scores map[int64]float64, items []store.Item, kinds map[int64]store.Signal) string {
	sources := map[string][]store.Item{}
	for _, i := range items {
		sources[i.Source] = append(sources[i.Source], i)
	}
	yes, count := 0.0, 0.0
	for _, all := range sources {
		// Those of the same score are in an order that says nothing of the reader's choice.
		slices.SortFunc(all, func(x, y store.Item) int {
			return cmp.Or(cmp.Compare(scores[y.ID], scores[x.ID]), cmp.Compare(x.Title, y.Title), cmp.Compare(x.ID, y.ID))
		})
		for _, i := range all[:(len(all)+4)/5] {
			count++
			if kinds[i.ID] == store.Liked || kinds[i.ID] == store.Saved {
				yes++
			}
		}
	}
	return percent(yes, count)
}

func percent(part, whole float64) string {
	if whole == 0 {
		return "-"
	}
	return fmt.Sprintf("%.0f%%", part/whole*100)
}
