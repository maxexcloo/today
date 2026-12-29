package web

import (
	"cmp"
	"fmt"
	"hash/fnv"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/maxexcloo/today/internal/store"
)

// story is an item with what a page says of it.
type story struct{ store.Item }

// card is an item in a list, numbered within its day.
type card struct {
	story
	Again  bool     // Whether the page has the item already, in another group.
	Files  bool     // Whether its menu is Add to List, for Karakeep's lists.
	Lists  bool     // Whether it has a menu of lists, which has them once it is opened.
	Eager  bool     // Whether its thumbnail is likely in sight when the page opens.
	From   int64    // The list shown, when the card can move from it.
	Held   bool     // Whether a Karakeep list holds its link, so that it stays saved.
	Kept   bool     // Whether its link is saved here or in Karakeep, or an episode is starred.
	Moves  []choice // The lists it can move to.
	Music  bool     // Whether it is a song, which opens in YouTube Music.
	Number int
	Tier   string // The smallest top of its day it is in on Hacker News: 10, 20 or half, or "" for none.
	Picks  bool   // Whether it is a video that goes in playlists on YouTube instead of Queue.
}

// Entry names a card without an ID, which its place can't as that changes once those before it are read and hidden.
func (c card) Entry() string {
	name := fnv.New64a()
	name.Write([]byte(c.Source + " " + c.URL))
	return "entry-" + strconv.FormatUint(name.Sum64(), 36)
}

// Numbers is what a Hacker News row's numbers say, in words.
func (c card) Numbers() string {
	if !c.Counted() {
		return "Comments"
	}
	words := []string{plural(c.Comments, "Comment"), plural(c.Points, "Point")}
	if tier := map[string]string{"10": "Top 10", "20": "Top 20", "half": "Top 50%"}[c.Tier]; tier != "" {
		words = append(words, tier)
	}
	if c.Homepage {
		words = append(words, "on the Homepage")
	}
	return strings.Join(words, ", ")
}

// Counted is whether its comments and points are known. A saved thread that isn't a story here has none.
func (c card) Counted() bool { return c.Source == "hn" || c.Comments != 0 || c.Points != 0 }

// Extras is whether its thumbnail has anything for a menu, beyond the votes and what is on the picture.
func (c card) Extras(karakeep bool) bool {
	if !c.Known() {
		return c.DiscussionURL != ""
	}
	if len(c.Moves) > 0 || c.Page() != "" {
		return true
	}
	return c.Leaves() || c.Source != "youtube" && (karakeep || c.Queues())
}

// Filing is where its menu's lists come from, which is a page of them without the script.
func (c card) Filing() string {
	address := "/item/" + itoa(c.ID) + "/lists"
	if c.ID == 0 {
		address += "?" + url.Values{"source": {c.Source}, "url": {c.URL}}.Encode()
	}
	return address
}

// Leaves is whether it is a video still in Queue from before YouTube was connected, or starred in Miniflux, which
// only Queue takes out.
func (c card) Leaves() bool { return c.Picks && c.Watch == "later" }

// Known is whether the card has a story's buttons: it is an item, or a list's entry, which becomes
// one once a button is pressed. Others are all of Hacker News's, or upcoming in Stremio.
func (c card) Known() bool { return c.ID != 0 || c.Source != "hn" && !c.Upcoming() }

// Link is where the card's title goes. Forms still name it by its own address.
func (c card) Link() string {
	if id := c.Video(); c.Music && id != "" {
		return "https://music.youtube.com/watch?" + url.Values{"v": {id}}.Encode()
	}
	return c.story.Link()
}

// Link is where the item's title goes: for a show in progress in Stremio, the episode to go on from.
func (i story) Link() string { return cmp.Or(i.Resume, i.URL) }

// Artwork is the address of a book's cover, a poster or still from Stremio or an episode's show's square picture, or "".
func (i story) Artwork() string {
	if i.Source == "book" || i.Source == "stremio" {
		return i.Picture
	}
	if i.Show == "" {
		return ""
	}
	return "https://static.pocketcasts.com/discover/images/webp/480/" + i.Show + ".webp"
}

// Sound is the address of an episode's audio for the player, or "" when it has none that is safe to play.
func (i story) Sound() string {
	link, err := url.Parse(i.Audio)
	if err != nil || i.Source != "podcast" || link.Scheme != "https" || link.Hostname() == "" || link.User != nil {
		return ""
	}
	return link.String()
}

// Reading is a book's status and how far the reader is in it, such as Reading · 42%, or "" when neither says much.
func (i story) Reading() string {
	var parts []string
	begun := false // Whether how far they are is worth showing.
	switch i.BookStatus {
	case "", "unread":
		begun = true
	case store.WantToRead:
		parts = append(parts, "Want to Read")
	case "completed", "finished", "read":
		parts = append(parts, "Finished")
	default:
		begun = true
		var words []string
		for _, word := range strings.FieldsFunc(i.BookStatus, func(r rune) bool { return r == '_' || r == ' ' }) {
			words = append(words, capital(word))
		}
		parts = append(parts, strings.Join(words, " "))
	}
	if begun && i.BookProgress > 0 {
		parts = append(parts, strconv.Itoa(i.BookProgress)+"%")
	}
	return strings.Join(parts, " · ")
}

// Duration is an episode's or a video's length in hours and minutes, or "" when it isn't known.
func (i story) Duration() string {
	minutes := (i.Length + 30) / 60
	switch {
	case i.Length <= 0:
		return ""
	case minutes < 60:
		return strconv.Itoa(max(1, minutes)) + " Min"
	case minutes%60 == 0:
		return strconv.Itoa(minutes/60) + " Hr"
	}
	return fmt.Sprintf("%d Hr %d Min", minutes/60, minutes%60)
}

// Stamp is a video's or episode's length as a clock (such as 12:34 or 1:02:03), or "" when it isn't known.
func (i story) Stamp() string {
	if i.Length <= 0 {
		return ""
	}
	hours, minutes, seconds := i.Length/3600, (i.Length%3600)/60, i.Length%60
	if hours > 0 {
		return fmt.Sprintf("%d:%02d:%02d", hours, minutes, seconds)
	}
	return fmt.Sprintf("%d:%02d", minutes, seconds)
}

// Cover is whether its artwork is tall: a book's cover, or a show's or film's poster, which an upcoming episode has too.
func (i story) Cover() bool {
	return i.Source == "book" || i.Upcoming() || i.Source == "stremio" && !strings.HasPrefix(i.ExternalID, store.StremioEpisode+":")
}

// Large is whether the item's picture or video is shown large.
func (i story) Large() bool { return i.Source == "youtube" || i.Media.Kind != "" }

// Page is where the item's comments are shown here, at Hacker News's or Reddit's own address where
// they have one. It is "" when they can't be.
func (i story) Page() string {
	if id := i.Thread(); id != "" {
		return "/item?id=" + url.QueryEscape(id)
	} else if i.Source != "reddit" {
		return ""
	}
	if link, err := url.Parse(i.DiscussionURL); err == nil {
		if parts := strings.Split(link.Path, "/"); len(parts) > 4 && parts[1] == "r" && parts[3] == "comments" && parts[4] == i.ExternalID {
			return link.EscapedPath()
		}
	}
	return "/item/" + itoa(i.ID) // Posts on a profile, for one.
}

// Keeps is whether liking the item saves it too: news and links, but not what is watched, heard or read elsewhere.
func (i story) Keeps() bool {
	return slices.Contains([]string{"feed", "hn", "link", "reddit"}, i.Source)
}

// Likes is whether opening the item's comments likes it.
func (i story) Likes() bool { return i.Rating == 0 && !i.Unliked && i.Page() != "" }

// Kind is the source whose icon the item has. A saved link, or a Karakeep entry that isn't an item,
// came from no feed, so it has its site's. What Trakt brought opens in Stremio, which took its place.
func (i story) Kind() string {
	switch {
	case i.Source == "trakt":
		return "stremio"
	case i.Source != "link" && (i.Source != "feed" || i.ID != 0):
		return i.Source
	case i.Thread() != "":
		return "hn"
	case i.Video() != "":
		return "youtube"
	case strings.HasPrefix(i.URL, store.EpisodeURL):
		return "podcast"
	case store.IsRedditPost(i.URL):
		return "reddit"
	}
	return "link"
}

// Headline is the item's title as shown here, without the site's name after a saved thread's.
func (i story) Headline() string {
	if i.Source != "hn" && i.Thread() != "" {
		return cmp.Or(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(i.Title), "| Hacker News")), i.Title)
	}
	return i.Title
}

// Origin is the page of the item's subreddit, channel or show, or a search here for more from its site or
// feed, or from a channel or show whose ID isn't known. It is "" when there is none, as for a Hacker News story that isn't stored.
func (i story) Origin() string {
	name, in := i.Section, i.Source
	if in == "trakt" {
		in = "stremio"
	}
	page := map[string]string{"podcast": i.Show, "reddit": name, "youtube": i.Channel}[in]
	switch {
	case page != "":
		return view{Source: in, Sub: page}.address()
	case i.Source == "hn" && i.ID != 0:
		name = store.Domain(i.URL)
	case i.Source == "link" || i.Source == "feed" && i.ID == 0:
		in = "saved"
	}
	if name == "" {
		return ""
	}
	return "/search?" + url.Values{"in": {in}, "q": {name}}.Encode()
}

// sourceNames are what the source icons are called.
var sourceNames = map[string]string{"book": "Book", "feed": "Feed", "hn": "Hacker News", "link": "Saved Link", "podcast": "Podcast", "reddit": "Reddit", "stremio": "Stremio", "youtube": "YouTube"}

// choice is a list in an item's menu.
type choice struct {
	store.List
	In bool
}

// listsFor are the lists in an item's menu: every playlist for a video, only those that hold it for an episode, and
// Karakeep's for anything else.
func listsFor(lists []store.List, in map[store.Filing]bool, i store.Item) (found []choice) {
	for _, l := range lists {
		if in := in[store.Filing{List: l.ID, URL: i.URL}]; l.Service == i.Shelf() && (l.Editable || l.Service == "youtube" || in && l.Service == "podcast") {
			found = append(found, choice{l, in})
		}
	}
	return found
}
