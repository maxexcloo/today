# AGENTS.md

## Scope

A single-user daily reading page: one Go program with server-rendered pages and SQLite. Miniflux
owns feeds, Redlib the subreddit list, BookOrbit the books, Pocket Casts the shows followed and Stremio what is watched on TV; read them at runtime rather than copying
them here.

## Layout

`main.go` only wires: `internal/config` reads the environment, `internal/store` has all the SQL, `internal/web` has the
pages, and each service is a package in `internal/integrations`, registered once in `integrations.go`. What services
have in common is in `internal/integration`; `web` finds what one can do by the small interfaces there, never by
importing it. `cmd/measure` tests ranking on a copy of the database, by hand. `internal/apptest` runs the whole app against made-up services for tests. `tests/` runs the scripts in `static/`
against a made-up page. `koreader/` has the KOReader plugin, and its tests, which run inside KOReader.

## Invariants

- Live databases open as they are: never alter a table or rename a stored value, such as a service's ID.
- An error never holds a key, a token or a service's answer that quotes one.
- This repository is public: keep subscriptions, ratings, private addresses and captured pages out
  of it. Files in `testdata/` are made up.
- The app has no sign-in of its own: keep public access behind an external sign-in and internal access
  limited to the private network and authorised services.
- Pass every comment or post body through `clean` before it reaches a page.
- Fetching an item again must never change what the reader did with it, except to take in what they did
  in a connected service since it was last asked. A press here still to be sent wins, and an error or
  an empty or partial answer clears nothing.
- Only pressing Save off here may delete a Karakeep bookmark that wasn't added here. Never delete one that a
  list holds, or when Karakeep didn't say which lists do.
- Keep it feeling like Hacker News, Redlib and YouTube: server-rendered cards, a list or thumbnails, with a
  template for each, and real links, which work without JavaScript. Use Title Case for labels and detail lines,
  and plain CSS and JavaScript without a build step.

## Verification

Run `mise run check`, then look at the page at desktop and phone widths.
