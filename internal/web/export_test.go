package web

import (
	"time"

	"github.com/maxexcloo/today/internal/store"
)

const AllHackerNews = allHackerNews

var Settings = settings

// Origin is where an item's section links to.
func Origin(i store.Item) string { return story{i}.Origin() }

// WaitForThreads sets how long a page waits for comments, and gives how to set it back.
func WaitForThreads(d time.Duration) (restore func()) {
	usual := threadWait
	threadWait = d
	return func() { threadWait = usual }
}
