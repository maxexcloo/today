package ai_test

import (
	"fmt"
	"html/template"
	"strings"
	"testing"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/integrations/ai"
	"github.com/maxexcloo/today/internal/store"
)

func TestSummariesWeighWholeThreads(t *testing.T) {
	long := template.HTML(strings.Repeat("word ", 100))
	deep := integration.Comment{Points: 400, Body: "The deepest, " + long}
	for n := range 6 {
		deep = integration.Comment{Points: 1, Body: template.HTML(fmt.Sprint("Answer ", 5-n)), Replies: []integration.Comment{deep}}
	}
	var replies []integration.Comment
	for n := range 60 {
		replies = append(replies, integration.Comment{Points: 1, Body: template.HTML(fmt.Sprint("Outer ", n, " ")) + long})
	}
	replies = append(replies, integration.Comment{Points: -20, Body: "Disliked, " + long}, deep, integration.Comment{Points: 90, Body: "<p>Well <b>liked</b></p>"})
	got := ai.Excerpts(replies)
	size, all := 0, ""
	for _, each := range got {
		size += len(each[len(each)-1].(string))
		all += fmt.Sprintln(each...)
	}
	if size > ai.MaxSummaryRunes || size < ai.MaxSummaryRunes-700 {
		t.Errorf("sent %d", size)
	}
	// The deepest comes with each it answers, in order, though later in the page than what is left out.
	if want := "0 1 Answer 0\n1 1 Answer 1\n2 1 Answer 2\n3 1 Answer 3\n4 1 Answer 4\n5 1 Answer 5\n6 400 The deepest, word"; !strings.Contains(all, want) || !strings.Contains(all, "0 90 Well liked\n") {
		t.Errorf("got %s", all)
	}
	if strings.Contains(all, "Disliked") || !strings.Contains(all, "Outer 0 ") || strings.Contains(all, "Outer 59 ") {
		t.Errorf("got %s", all)
	}
	if got := ai.Excerpts(nil); got == nil || len(got) != 0 {
		t.Errorf("got %v", got)
	}
	// Hacker News gives no points.
	if got := fmt.Sprint(ai.Excerpts([]integration.Comment{{Body: "One", Replies: []integration.Comment{{Body: "Two"}}}, {Body: ""}})); got != "[[0 One] [1 Two]]" {
		t.Errorf("got %s", got)
	}
}

func TestSummariesAreKept(t *testing.T) {
	l, m := testModel(t)
	add(l, 1, "hn", "", "Story", 0, "")
	m.reply = func(string) string { return "They agree." }
	thread := integration.Thread{Replies: []integration.Comment{{Body: "One"}}}
	if text, err := l.App.AI.Summarise(t.Context(), store.Item{ID: 1, Title: "Story"}, thread); err != nil || text != "They agree." || m.inputs[0] != `{"comments":[[0,"One"]],"title":"Story"}` {
		t.Errorf("got %q for %s, %v", text, m.inputs, err)
	}
	if text, err := l.App.AI.Summary(t.Context(), store.Item{ID: 1}, thread); err != nil || text != "They agree." {
		t.Errorf("got %q, %v", text, err)
	}
}
