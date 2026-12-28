# AGENTS.md

## Scope

A single-user daily reading page: one Go program with server-rendered pages and SQLite. Miniflux
owns feeds, Redlib the subreddit list and Pocket Casts the shows followed; read them at runtime rather than copying
them here.

## Invariants

- This repository is public: keep subscriptions, ratings, private addresses and captured pages out
  of it. Files in `testdata/` are made up.
- The app has no sign-in of its own and must stay behind one.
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
