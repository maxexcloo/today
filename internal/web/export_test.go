package web

import "github.com/maxexcloo/today/internal/store"

const AllHackerNews = allHackerNews

var Settings = settings

// Origin is where an item's section links to.
func Origin(i store.Item) string { return story{i}.Origin() }
