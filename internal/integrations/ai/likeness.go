package ai

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/maxexcloo/today/internal/store"
)

// words are a text's different words in lower case, without the s of a plural.
func words(text string) []string {
	var found []string
	for _, word := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }) {
		if len(word) > 3 {
			word = strings.TrimSuffix(word, "s")
		}
		if !slices.Contains(found, word) {
			found = append(found, word)
		}
	}
	return found
}

// telling are the words that say what a text is about: the longer ones and numbers.
func telling(text string) []string {
	return slices.DeleteFunc(words(text), func(word string) bool {
		return utf8.RuneCountInString(word) < 4 && !strings.ContainsFunc(word, unicode.IsNumber)
	})
}

// alike is whether two texts are probably about the same news.
func alike(x, y string) bool {
	a, b := telling(x), telling(y)
	shared := 0
	for _, word := range a {
		if slices.Contains(b, word) {
			shared++
		}
	}
	return shared >= 3 && shared*5 >= min(len(a), len(b))*3
}

// place is where an item is from: its source, with its subreddit, channel, feed or show when it has one.
func place(i store.Item) string {
	if i.Section == "" {
		return i.Source
	}
	return i.Source + "/" + strings.ToLower(clip(i.Section, maxSectionRunes))
}

// site is the site a Hacker News story or saved link is on, or "". The others' sections say where they are from.
func site(i store.Item) string {
	if i.Source != "hn" && i.Source != "link" || i.URL == i.DiscussionURL {
		return ""
	}
	return store.Domain(i.URL)
}

// features are what makes an item like another: its words, site and section. None of a word's is the same as the others'.
func features(i store.Item) []string {
	found := words(clip(i.Title, maxTitleRunes))
	if s := site(i); s != "" {
		found = append(found, "site "+s)
	}
	if i.Section != "" {
		found = append(found, "place "+place(i))
	}
	return found
}

// past is what the reader did with earlier stories, ready to find those like a new one.
type past struct {
	items   []did // Those of each kind together, newest first.
	kinds   [][]int
	holders map[string][]int // The items with each feature.
	lengths []float64
}

type did struct {
	store.Item
	kind int // Its place in signals.
}

// recall takes the items of each signal, newest first.
func recall(acted [][]store.Item) *past {
	p := &past{holders: map[string][]int{}, kinds: make([][]int, len(signals))}
	for kind, items := range acted {
		for _, i := range items {
			n, all := len(p.items), features(i)
			p.items = append(p.items, did{i, kind})
			p.kinds[kind] = append(p.kinds[kind], n)
			p.lengths = append(p.lengths, math.Sqrt(float64(len(all))))
			for _, f := range all {
				p.holders[f] = append(p.holders[f], n)
			}
		}
	}
	// A word in many titles says nothing of what they are about.
	for f, holders := range p.holders {
		if !strings.Contains(f, " ") && len(holders) > max(10, len(p.items)/10) {
			delete(p.holders, f)
		}
	}
	return p
}

// likeness is how like a new story each earlier one is that shares anything with it. The rarer what they share, the
// more it counts.
func (p *past) likeness(i store.Item) map[int]float64 {
	found := map[int]float64{}
	for _, f := range features(i) {
		holders := p.holders[f]
		for _, n := range holders {
			found[n] += math.Log(1+float64(len(p.items))/float64(len(holders))) / p.lengths[n]
		}
	}
	return found
}

// likest are the earlier stories of each kind most like a new one, the likest first and then the newest.
func (p *past) likest(i store.Item) [][]int {
	found := p.likeness(i)
	kinds := make([][]int, len(signals))
	for n := range found {
		kinds[p.items[n].kind] = append(kinds[p.items[n].kind], n)
	}
	for kind, all := range kinds {
		slices.SortFunc(all, func(x, y int) int { return cmp.Or(cmp.Compare(found[y], found[x]), cmp.Compare(x, y)) })
		kinds[kind] = all[:min(signals[kind].similar, len(all))]
	}
	return kinds
}
