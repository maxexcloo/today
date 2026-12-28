package store

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// Preferences are what the reader chooses on the Settings page. They are kept as one setting, whose names
// here never change.
type Preferences struct {
	Ranking       bool     `json:"ranking"`        // Whether a model scores stories, for For You.
	Briefing      bool     `json:"briefing"`       // Whether it writes the Daily Briefing.
	BriefingHours []int    `json:"briefing_hours"` // When, in order. There is always one.
	FollowsOrder  string   `json:"follows_order"`  // The sidebar's order on a device that hasn't chosen one: liked or title.
	KeptApart     []string `json:"kept_apart"`     // The names of playlists whose entries only their own pages in Queue show.
}

// Preferences that can't be kept.
var (
	ErrHours = errors.New("a briefing's hours are from 0 to 23, with at least one")
	ErrOrder = errors.New("the order of subscriptions is liked or title")
)

const preferences = "preferences"

// MusicTitle is the name, in any case, of a playlist of songs.
const MusicTitle = "Music"

// Preferences are those chosen, with the defaults for the rest. No playlists are kept apart only when that was
// saved as an empty list: null is from before Queue left any out.
func (s *Store) Preferences(ctx context.Context) (Preferences, error) {
	p := Preferences{Ranking: true, Briefing: true, BriefingHours: []int{5, 11, 17}, FollowsOrder: "liked", KeptApart: []string{MusicTitle}}
	value, err := s.Setting(ctx, preferences)
	if err != nil || value == "" {
		return p, err
	}
	if err := json.Unmarshal([]byte(value), &p); err != nil {
		return p, err
	}
	if p.KeptApart == nil {
		p.KeptApart = []string{MusicTitle}
	}
	return p.tidy()
}

// SavePreferences keeps them all, or none when one is wrong.
func (s *Store) SavePreferences(ctx context.Context, p Preferences) error {
	p, err := p.tidy()
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return s.SetSetting(ctx, preferences, string(encoded))
}

// tidy sorts the hours and has each hour and playlist only once.
func (p Preferences) tidy() (Preferences, error) {
	p.BriefingHours = slices.Compact(slices.Sorted(slices.Values(p.BriefingHours)))
	if n := len(p.BriefingHours); n == 0 || p.BriefingHours[0] < 0 || p.BriefingHours[n-1] > 23 {
		return p, ErrHours
	}
	if p.FollowsOrder != "liked" && p.FollowsOrder != "title" {
		return p, ErrOrder
	}
	apart := []string{}
	for _, name := range p.KeptApart {
		if name = strings.TrimSpace(name); name != "" {
			apart = append(apart, name)
		}
	}
	slices.SortFunc(apart, func(x, y string) int {
		return cmp.Or(cmp.Compare(strings.ToLower(x), strings.ToLower(y)), cmp.Compare(x, y))
	})
	p.KeptApart = slices.CompactFunc(apart, strings.EqualFold)
	return p, nil
}
