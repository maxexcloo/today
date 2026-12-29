// Measure says how well stories are ranked, by the reader's own past choices in a copy of the database. It is run by
// hand, never by the app, only reads the copy and prints only totals. With the settings of a model, it asks that too.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"

	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integrations/ai"
	"github.com/maxexcloo/today/internal/store"
)

func main() {
	log.SetFlags(0)
	if len(os.Args) != 2 {
		log.Fatal("usage: go run ./cmd/measure copy.db")
	}
	conf, err := config.LoadOpenAI(os.Getenv)
	if err != nil {
		log.Fatal(err)
	}
	st, err := store.OpenCopy(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := ai.Measure(ctx, conf, st, os.Stdout); err != nil {
		log.Print(err)
	}
}
