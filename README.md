# Today

A daily reading page for Hacker News, Reddit, YouTube, Pocket Casts, BookOrbit, Stremio and any other feed, for one
person to host themselves.

- **Daily Briefing:** the home page has your day in one place, and leaves out whatever there is none of:
  - The date, then with Home Assistant today's weather, events and due reminders.
  - Highlights, with an AI model: a few sentences on the new stories you will probably like most, from every news source but no
    videos or podcasts, each linked to its story.
  - Continue Reading, Continue Listening and Continue Watching, with the books, episodes, shows and films in progress, then the
    newest of the rest of Queue. Each is a row of small tiles, whose heading leads to all of them.

  Hide Read leaves out the highlights you opened, and what you read in Queue. Hacker News is at `/hn`, where the old addresses
  of its filters at `/` still lead.

- **News & Media:** the Daily Briefing, Feeds, Hacker News and Reddit are under News, and BookOrbit, Pocket Casts, Stremio and YouTube are under Media, so videos,
  episodes and books don't mix with stories. The sidebar lists one or the other, and both on Search and Settings, each from
  A to Z.
- **Progress & Time Left:** a line along the bottom of a cover, poster or thumbnail shows how far you are, and its length becomes
  the time left once it is started, whichever service it is from.
- **By Day:** a page for each source, with every Hacker News front page story and each
  subreddit's top posts, and Top 10, Top 20 and Top 50% filters. Hacker News has [hckrnews](https://hckrnews.com)'s
  others too: Homepage is what is on its front page now, and All is every story that was. Reddit's All is every post.
- **More While Scrolling:** near the end of a page, the next one is added below, and the days before after that,
  without those that have nothing.
  Without JavaScript, or when that fails, More does it.
- **No Reloading:** links, filters, search, the View menu and Settings change the page in place, so an episode plays on.
  They are ordinary links and forms, and work as those without JavaScript.
- **Sort & Filter:** every page of items has its choices in one row at the top, and phones have them behind a button that says
  what is chosen. All have some, even with nothing on them, but Stremio's own page and its other groups:
  - Hacker News: Newest or Most Points, and its tops. Reddit: Balanced, Most Points or Newest, its tops and longer periods.
  - Feeds, YouTube and Pocket Casts: Newest or Balanced, and with all but Feeds Shortest. A channel or show has no Balanced.
  - BookOrbit: Newest, Oldest or Title. Stremio's Shows and Films: Last Watched or Title, and Unwatched or Watched.
  - Queue: Newest, Oldest, Shortest or Title, without Shortest for books and Stremio. Playlists have their own order too.
  - Saved and Karakeep's lists: Newest, Oldest or Title. Search: Best Match, Newest or Oldest, and where to look.
  - Pocket Casts, BookOrbit and their parts of Queue, and Stremio's: In Progress or Not Started.
- **Shortest:** goes through all there is from a source rather than by day, with lengths that aren't known last. An episode archived in
  Pocket Casts is neither In Progress nor Not Started.
- **Hide Read:** the eye at the top leaves out what you have read, and played episodes, until you press it again. It stays on
  as you go between News, Media, Saved and Queue.
- **Longer Periods:** Reddit's top posts of the week, month, year or all time, as one list.
- **For You:** with an AI model, Hacker News, YouTube, Pocket Casts, Feeds and Reddit open with what you will probably like
  first and what you probably won't last, within each day or Reddit's week. Stories with nearly the same score
  keep the order the page has without a model: Newest, Balanced on Reddit and Most Points in a subreddit. Those are
  there to choose too. Reddit's longer periods keep them, as few of those posts were scored while new.
- **Balanced:** on Reddit, shows the best post of every subreddit, then every
  second-best and so on, so small subreddits aren't buried. Feeds, YouTube and Pocket Casts take the newest of each feed, channel
  or show in turn, within each day.
- **Cards, List or Thumbnails:** each source opens as its own site does: Hacker News as a list
  like hckrnews', with Save, then comments and points as one link to the thread before each title, Reddit as cards
  like Redlib's, Pocket Casts as a podcast app's list of episodes, and YouTube, Stremio, BookOrbit, Queue and playlists as a grid of thumbnails. Everything else opens as cards. The menu
  at the top changes the view and the size of its cards, pictures and titles from 75 to 150%, both remembered on each device for
  Hacker News, for Reddit, for YouTube, Pocket Casts, Stremio and BookOrbit, each with its part of Queue, for the whole of Queue
  and for the rest.
  Cards show Reddit's pictures and videos large, except those marked NSFW or spoiler, and in every view a post's flair, and
  play videos in place. YouTube's player loads only when you press play. A video shows how long it is beside its
  channel, except a live one.
  Thumbnails have a thumbs up and down below the picture, except Stremio's, which isn't ranked, and on it a video's Playlists, or an episode's Play and Queue.
  Whatever else there is, by name, is in the menu beside the title, or below it for a book.
  A list of episodes is like a podcast app's instead of Hacker News's, with each show's artwork, Play, Queue, Star and
  the same menu.
- **Since Your Last Visit:** on Hacker News by Newest, a line marks where you were up to when you last had it open, on any device.
- **Top Stories:** on Hacker News, the comments and points of each day's Top 10 are on a solid colour, the rest of its Top 20
  on a tint and the rest of its Top 50% in bold, whichever filter or order is chosen.
- **Width, Theme & Colour:** the same menu makes every page a fixed width or as wide as the window, light, dark or as
  the device is, and red, orange, green, blue or purple. These are remembered on each device too.
- **Settings:** at the end of the same menu, lists every service with how its syncs are going. Each opens to sync it now, connect
  it, disconnect it, which deletes nothing, or change its own settings: AI Ranking, the Daily Briefing and its hours under AI, and
  the entities to show under Home Assistant. One that isn't updating is open already. The order of subscriptions on a new device
  and the playlists to keep apart from Queue are below them. All of these are for every device. The end of each page shows only
  the syncs it is made from.
- **Shortcuts & Swipes:** press `?`, or the keyboard at the top, for the keyboard shortcuts, such as M to mark a story as read, or J and K to go between stories, or between threads on a page of comments. On a phone, swipe a story right to
  save it, or star an episode, or anything left to mark it as read, which can be undone.
- **Select:** on every page of stories, chooses several to change at once. Press each card, or Shift and click for a run, or
  Select All for those shown, up to 200. The bar below offers only what all of them can do: Mark as Read, which can be
  undone, Like, Add to List or Playlist, Move and Remove From This List or Playlist on a list's page, and Remove From Queue or Saved. Removing several
  asks first, and what leaves a list stays in Saved and Karakeep. Each follows the same
  rules as its own button on one story, but Like here saves nothing. Any that didn't change stay selected, with how many. Done or Esc leaves it.
- **Retry:** when a press isn't saved, or comments don't load, the page says so and Retry tries again.
- **Podcasts:** new episodes of the shows you follow in [Pocket Casts](https://pocketcasts.com), with each show's
  artwork and how long each episode is. An episode opens in Pocket Casts, and Play plays it here, with Up Next and the speed, remembered on each device, in the player. Its Queue, Played and Star buttons are
  your Up Next, what you have played and your stars there.
- **Books:** the eBooks and audiobooks you are reading, want to read or added lately in
  [BookOrbit](https://github.com/bookorbit/bookorbit), with their covers, authors and how far you are. A book opens in BookOrbit.
  Your libraries there are under BookOrbit in the sidebar, each with a page of those of these books that are in it.
- **Stremio:** what you are watching, new and upcoming episodes, and the shows and films in your
  [Stremio](https://www.stremio.com) library. Its page opens with some of each, with a show in Upcoming once, by its next episode, and each has a page of its own under Stremio
  in the sidebar, with how many are in it, once there are any. They fold away there, remembered on each device. Each opens
  in Stremio, and a show in progress at the episode to go on from, which it names.
- **Subreddits:** each has its own page, and the sidebar lists every one Redlib follows with its unread
  posts. They fold away there, remembered on each device.
- **Channels & Shows:** each channel you subscribe to on YouTube and each show you follow in Pocket Casts has a page
  too, and they are listed under YouTube and Pocket Casts in the same way.
- **Most Liked or A–Z:** the top of the sidebar changes the order of subreddits, channels and shows, remembered on
  each device. Most Liked goes by the last 90 days: a like counts most, then saving, adding to a list or playlist, queueing
  and playing, then opening a post or visiting the page. A dislike takes away as much as a like adds. Those
  liked the same are from A to Z.
- **More from Here:** a story's subreddit, channel or show links to its page, and its site or feed to a search for it. So
  does a channel or show Today can't identify.
- **Comments:** Hacker News and Reddit threads, on a page of their own, with whoever posted it marked OP. Press a comment's
  name to fold it with its replies, which are then counted. Opening the page likes a story you haven't rated, without
  saving it. A like you take back stays off until you press Like again.
- **Short Addresses:** pages have the same addresses as on Hacker News, Reddit and YouTube where those have
  one, such as `/item?id=1`, `/r/name/top?t=week`, `/channel/ID` and `/playlist?list=ID`, so you can swap the site's name for
  this one's. A thread that isn't held here links to the original.
- **Saved:** stories and feed entries you save are bookmarked in
  [Karakeep](https://karakeep.app), and Save is on for every link there, whether or not Today added it.
  Everything saved starts liked, even when it was saved in Karakeep, until you take the like back or
  dislike it. Pressing Like on a Hacker News, Reddit or feed story, or a saved link, saves it too, and taking the like back
  leaves it saved. Turning Saved off leaves the like, and deletes the link from Karakeep, but it stays on
  while one of your lists holds the link: take it out of those first. Unstarring
  an entry in Miniflux deletes only a bookmark Today added. Sort any page of Saved, or any
  Karakeep list, by newest or oldest added, or by title.
  An episode has Star instead of Save, which stars it in Pocket Casts and never adds it to Karakeep. With Karakeep, starred
  episodes are in Saved too. A video has Playlists instead, and those saved before stay in Saved until you delete their
  bookmarks in Karakeep.
- **Saved by Source:** the sidebar on Saved has All, with everything, and then from A to Z:
  Feeds, Hacker News, Karakeep, Pocket Casts and Reddit. All but Karakeep show only once something is in them. Each looks as its
  source does: Hacker News has its rows, Reddit its cards and Pocket Casts, with your starred episodes, its list. Karakeep has every
  bookmark there, with Unsorted and then your lists under it, which fold away except on a page of theirs. Unsorted has the
  bookmarks in none of the lists you can add to, and shows only once something is in it. Being in a smart list doesn't count as
  sorted. One you add to a list leaves Unsorted the next time you open it. A
  Hacker News or Reddit thread bookmarked in Karakeep is under its source too, and any other link that came from none of them is only in
  All and Karakeep. Those have the title Karakeep has, even once you change it there.
- **Add to List:** on each story in Saved, puts it in your Karakeep lists or takes it out of them.
- **Add Link:** on Saved, keeps any link there and in Karakeep, and on one of your Karakeep
  lists adds it to that too. A Hacker News thread's link saves its story, with its comments. The comments of
  a thread saved in Karakeep itself open here too, and its points and comment count are read from Hacker News about once a month.
- **Queue:** a video's Playlists has every YouTube playlist of yours. Everything in them starts liked, even when it was
  added on YouTube, until you take the like back or dislike it. Take videos out there, or on YouTube once
  watched, such as on a TV, which leaves the like. Until YouTube is connected, videos have Queue instead, which keeps them here. One queued
  that way, or starred in Miniflux, stays in Queue and keeps that button until you take it out. Episodes you queue go to the end of Up Next in Pocket Casts, and leave it once played. The
  sidebar there has All, then BookOrbit with the books you are reading and want to read, Pocket Casts with
  your playlists there, Stremio with what you are watching or haven't watched yet, and YouTube with your
  playlists under it. All shows what is in all of them, and YouTube and Pocket Casts each show
  their own. The playlists fold away, remembered on each device. Sort them by newest or oldest, going by when each
  video or episode was published, or by length or title. A playlist keeps its own order unless you choose another.
- **Music:** playlists called Music are kept apart from the rest of Queue. They stay in its sidebar, but a video or
  episode only in them is left out of All and its service's page and count. It still shows there if it is also
  queued or in another playlist. Settings has the names of the playlists to keep apart, if any. Videos in a YouTube
  playlist called Music open in YouTube Music.
- **Lists:** every video can go in your YouTube playlists, from Playlists. Save only saves a story: Add to List on
  Saved puts it in a Karakeep list, as do Add Link on the list's page and Karakeep itself. Add List and Add Playlist also show every list you have, to rename or delete, as
  does each list's own page. Deleting asks first: a Karakeep list's bookmarks stay in Karakeep, and lists
  nested in it move to the top, while a YouTube playlist is gone for good. You can't add to Karakeep's smart
  lists, or shared ones you can't edit. Reordering lists stays in YouTube and Karakeep, as do a list's
  notes and files. Playlists in Pocket Casts are only shown here, and changed there. A list's page, count and search also cover
  the lists nested in it, which have no place of their own in the sidebar. On a list's page,
  Move takes a story or video to another list, leaving the old one only once the new one has it. It names a
  nested list with those it is in, such as `Bookmarks / Other Bookmarks`.
- **Search:** every story stored here and everything in your lists, by title, site, subreddit,
  channel or show, best matches first. Narrow it to a source, Saved or a list. Searching doesn't affect
  ranking. All of Hacker News searches every story there, and only choosing it sends
  your words to [Algolia](https://hn.algolia.com).
- **Older Stories:** to like a Hacker News story that isn't stored here, post `source=hn`, `value=1` and its thread's address
  as `url` to `/item/0/rating`. Today fetches and stores it, dated when it was posted. `/item/0/read` marks one read in
  the same way.
- **Ranking:** an AI model learns from what you like, dislike, open, play, save,
  queue and add to lists or playlists. It judges each story, video and episode by itself, as you may like only some of a
  creator's. Whatever the order but Shortest, stories you probably won't like sort below the rest of their day or longer period;
  nothing is hidden, and nothing moves at once because you read or press something.
- **Summaries:** opening a thread with ten or more comments adds a summary above them.
- **No Shorts:** YouTube Shorts are left out of your feeds.

## Setup

Run `ghcr.io/maxexcloo/today` with a volume it can write to as user 568, **behind
something that signs people in**: the app has no sign-in of its own.

| Variable                                   | Purpose                                                                                                       |
| ------------------------------------------ | ------------------------------------------------------------------------------------------------------------- |
| `DATA_DIR`                                 | Where the database lives                                                                                      |
| `REDLIB_URL`                               | [Redlib](https://github.com/redlib-org/redlib), as the app reaches it                                         |
| `REDLIB_PUBLIC_URL`                        | Redlib, as your browser reaches it, for links                                                                 |
| `TZ`                                       | Decides when a day starts, such as `Australia/Sydney`                                                         |
| `BOOKORBIT_URL`, `BOOKORBIT_API_KEY`       | Optional: [BookOrbit](https://github.com/bookorbit/bookorbit) 3.14 or later, for books, as the app reaches it |
| `BOOKORBIT_PUBLIC_URL`                     | BookOrbit, as your browser reaches it, needed with `BOOKORBIT_URL`                                            |
| `HOME_ASSISTANT_URL`                       | Optional: [Home Assistant](https://www.home-assistant.io), for your day in the Daily Briefing                 |
| `HOME_ASSISTANT_TOKEN`                     | A long-lived access token there, needed with `HOME_ASSISTANT_URL`                                             |
| `KARAKEEP_URL`, `KARAKEEP_API_KEY`         | Optional: [Karakeep](https://karakeep.app) 0.31 or later, for bookmarks                                       |
| `KARAKEEP_TABS_API_KEY`                    | Optional: a second account's key there, to mark what is open in synced tabs as read                           |
| `MINIFLUX_URL`, `MINIFLUX_API_KEY`         | Optional: [Miniflux](https://miniflux.app), for YouTube and other feeds                                       |
| `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` | Optional: YouTube sign-in                                                                                     |
| `OPENAI_BASE_URL`                          | Optional: an OpenAI-compatible API, for ranking and summaries                                                 |
| `OPENAI_API_KEY`, `OPENAI_MODEL`           | Its key and model, needed with `OPENAI_BASE_URL`                                                              |
| `PUBLIC_URL`                               | This app's address, needed for YouTube sign-in                                                                |
| `PORT`                                     | Defaults to 8080                                                                                              |

Reddit posts come from the subreddits in Redlib's `REDLIB_DEFAULT_SUBSCRIPTIONS`, and their
pictures and videos are passed on from Redlib, so browsers needn't reach it for them. Reddit
videos have sound only through HLS, so set `REDLIB_DEFAULT_USE_HLS=on` in Redlib. Browsers that
can't play HLS, such as Firefox on a computer, play them without sound and link to the post.

The day's posts are fetched hourly, the week's every six hours and the rest daily, with at most one
of these longer periods an hour. One that fails is tried again after any others that are due. With N subreddits, each
fetch takes N/6 requests, and one more for each subreddit that had no posts among them.

### AI

Ranking starts once you have acted on five stories. It learns most from dislikes, from stories saved, listed, queued
or played, and from likes, a little from stories opened, and least from those marked as read without opening them, as many
are only skimmed past. It sends the titles, sources and sections of new stories, with their points, comment counts and, for Hacker News, site. With them go
the titles, sources and sections of the newest few of each kind, and of up to 150 more that share words, a site or a section with
the new ones, from all you voted on or saved and the newest 2,000 each you opened or passed over.

A request holds up to 50 new stories in at most 50 KB, and up to four are made every 15 minutes, with every source taking turns. Fewer than 25 new
stories wait up to an hour for more. Each counts as 50 of 100 until it is scored, and one a reply leaves out is asked about again. Once you have
voted on or saved 20 more, or a tenth more when that is higher, the last two days' unread stories are scored again: in the room left in those requests, or in
one an hour without new stories.

Summaries send the story's title and the comments that are liked and answered most, at any depth, with those they answer.
Without `OPENAI_BASE_URL`, nothing is sent and all of this is off.

The briefing is one request, made within an hour of each time chosen in Settings: 5 am, 11 am and 5 pm at first. It
picks from ranked stories, so it stops soon after AI Ranking is turned off. It never tells a story twice, and leaves out a sentence that has a
number its title doesn't. A failed one is tried again hourly, keeping the last briefing until then. It sends what the last one said, and the titles, sources, sections,
points, comment counts and scores of up to 12 stories from each news source and three from each subreddit or feed. It needs five from the
last day that you haven't touched, will probably like and weren't told of, and keeps the last briefing until there are.

### Karakeep

An API key with limited scopes needs to read and write both bookmarks and lists. Changes made in
Karakeep, including deleted bookmarks, show up within five minutes.

If you sync your browser's tabs to a second account on the same server, set `KARAKEEP_TABS_API_KEY` to a key of that
account's, which only needs to read bookmarks. Every five minutes, anything here whose link or comments page is in
that account is marked as read, as opening it here does, so it counts towards For You and reaches Miniflux. So are
stories that arrive after their tab. Each bookmark counts once for a story, so one marked as unread afterwards stays
so, and closing a tab changes nothing. Today only ever reads that account, and never shows, saves or likes its links.
Settings has when it was last read, under Karakeep.

### BookOrbit

A read-only API key is enough, as nothing is sent there: what you press here on a book stays here. Books are read every
30 minutes: all those you are reading, rereading or want to read, and the last 50 added, with the names of your
libraries. Covers are passed on from BookOrbit, so your browser never has the key. The AI model isn't sent your books,
and they aren't ranked.

A book leaves Queue once BookOrbit no longer lists it as being read or to read. An error or an empty answer changes
nothing, so the last book in Queue can stay after you finish it, until you choose another there, unless it is among
the last 50 added.

### Home Assistant

Create a long-lived access token under Security in your Home Assistant profile, then choose a weather entity, calendars
and to-do lists in Settings. Calendars can include public holidays. They are read every 15 minutes, and nothing is
changed there. Only reminders due today or overdue are shown, with up to five of them and five events. When one
entity can't be read, the others still show, and when none can, today's last summary stays. The AI model
isn't sent any of it.

### Miniflux

What you read or star in Miniflux shows here within five minutes, and what you do here is sent
straight away. A starred entry is saved, and a starred video is queued. Reading there
says nothing about what you like. Sending stars needs Miniflux 2.3.2 or later.

### YouTube

1. In [Google Cloud](https://console.cloud.google.com), create a project and enable the
   **YouTube Data API v3**.
2. Set up the OAuth consent screen for external users, then publish the app. While it is
   in testing, Google ends each sign-in after seven days.
3. Create an OAuth client for a **web application**, with
   `<PUBLIC_URL>/youtube/callback` as its redirect address.
4. Set the client's ID and secret, then choose **Connect YouTube** on the YouTube page. Google
   warns that the app is unverified, as it is your own.

Changes to playlists and Queue are sent straight away, each costing 50 of the 10,000 units Google
allows a day, or about 100 for a move, and retried if they fail. Changes made on YouTube show up within ten minutes, or a day when
a playlist still has as many videos. Looking for changes takes about 700 units a day, and asking how long videos are one more
for every 50 new ones. YouTube shows apps nothing in its own Watch Later.
Earlier versions made a private playlist called Today for Queue. It isn't among your playlists here, but videos in it
still show in Queue. No new one is made.

**Like** and **Dislike** stay here, for For You and Most Liked, and are never sent to YouTube. Those you press on YouTube
are taken in: likes within ten minutes, and dislikes within an hour, for videos of the last two days or rated before. They
don't change what you chose here until you change them there again.

Subscriptions are read every hour and kept in a Miniflux category called YouTube Subscriptions. Channels
you unsubscribe from are removed from it. The sidebar lists them, and any other channel whose YouTube feed is in
Miniflux, which is read every five minutes.

### Pocket Casts

Choose **Connect Pocket Casts** on the Pocket Casts page, then open the link there and enter the code within 30 minutes.
Today never sees your password, and keeps only what it needs to stay signed in. There is nothing to set up. Pocket
Casts has no public API for this, so Today uses the one its own apps use, which could change or stop working at any
time. When that happens, everything already here stays.

New episodes, the shows you follow and stars are read every 30 minutes, and Up Next, what is in progress, playlists and
what you listened to every ten. What you press here is sent straight away:

- **Queue** adds the episode to the end of Up Next, or takes it out. Nothing else in Up Next is moved or removed.
- **Played** marks the episode as played, or not, and keeps your place in it. One you have started is neither. An
  episode marked in Pocket Casts without being listened to can take six hours to show, or longer if it is over two
  weeks old and not in Queue.
- **Star** stars the episode, or takes its star off, and works without Karakeep. Starring one likes it here too, and
  turning Star off leaves the like. A star added or removed in Pocket Casts shows here. An episode Today saved to
  Karakeep before is deleted there once you turn Star off, unless a list holds it.
- **Like** and **Dislike** stay here, for For You and Most Liked.

Play opens a small player at the bottom of the page, starting where you left off in Pocket Casts. It sends your place
there every 30 seconds, and when you pause, close it or leave the page, and at the end marks the episode as played, which
takes it out of Up Next, In Progress and Unplayed. It carries on when you open another page in the same tab, or waits for Play where the browser
won't start sound by itself. The audio comes straight from each show's own host to your browser, and only from `https`
addresses: an episode without one has no Play. Its Queue button shows the episodes in Up Next, the newest first, to play one or
take it out. Speed, chapters, downloads and playing the next episode are left to
Pocket Casts.

Under Pocket Casts, Queue has your playlists there. Until it is connected, it has these two instead, whose pages stay at
`/queue/in-progress` and `/queue/unplayed`:

- **In Progress:** those you started, here or there, and haven't finished.
- **Unplayed:** the new episodes, those in progress in Pocket Casts and those in Up Next, until you play them.

Pocket Casts itself shows what is in all of them, each episode once and the newest first. Playing an episode to its end or marking it as
played takes it out of all but your playlists. Archiving one in Pocket Casts takes it out of In Progress and Unplayed,
the next time Today reads it there.

An episode taken out of Up Next elsewhere leaves Queue here too, but emptying Up Next altogether doesn't empty Queue,
as an empty answer could also be a mistake: each episode leaves once it is played, or you press Queue off.

Every playlist is shown. Those you fill yourself have all their episodes, with those you archived among them. Smart
playlists go by their rules for shows, play status, stars, release date and length, but only over the episodes Today
holds that you haven't archived, so an older one that was never new or in a list here is missing. Rules for downloads
and for audio or video are ignored, as Today doesn't know either.
Files you uploaded are left out, as they have no page to open.

### Stremio

It needs no setting up, only signing in: choose **Connect Stremio** on the Stremio page or in Settings, and enter your
email and password. Today sends the password only to Stremio, never keeps it, and keeps the key it gets for it.

An account that signs in with Apple or Facebook has no password, so give its key instead:

1. Sign in at https://web.stremio.com, and open the browser's developer console there.
2. Copy what `JSON.parse(localStorage.getItem("profile")).auth.key` gives, and paste it as the **Auth Key**. It works like a
   password, so don't share it.

Stremio has no documented API for accounts, so Today uses the one its own apps use, which can change without notice. It only reads:
what you press here stays here. The AI model isn't sent any of it, and it isn't ranked. Every 30 minutes, Today reads:

- **Continue Watching:** shows and films in progress, even those you never added to your library. The last watched comes first.
- **New Episodes:** those of your library's shows that came out in the last 30 days, without specials.
- **Upcoming:** episodes of those shows with a date ahead, and films you haven't watched, soonest first. Until one is out
  it isn't unread, and isn't in Queue, Search or the briefing. A film you added is in Queue all the same.
- **Shows** and **Films:** all of your library, the last watched or added first, with what you watched marked. As in Stremio, a
  show is once you watched any of it and have no episode to go on to.

Queue has what is in progress, and what is in your library and unwatched. An episode you watched in Stremio counts as read
here. Stremio has no lists of your own beyond the library, so there are none here.

Dates come from Stremio's catalogue, Cinemeta, for the 50 shows and 50 unwatched films you watched or changed last that have
an ID at IMDb. Each show is read every three hours, and each film once a day until it is out. A film's date is the
day it opens in cinemas, and one without a date isn't in Upcoming.

A show or film leaves Queue once it is watched there or taken out of the library. An error or an empty answer changes
nothing. Disconnecting keeps everything already here. Posters and stills come straight to your browser from Stremio's
`metahub.space`, which passes stills on to TMDB's `image.tmdb.org`.

Links open Stremio's web app at `web.stremio.com`.

## JSON API

Dashboards, displays such as TRMNL and the [KOReader plugin](#koreader) can read Today as JSON. Every address only takes
`GET`, changes nothing and counts no visits. They give what is stored here, but for a thread, whose comments are asked for
from Hacker News or Redlib each time, as its page does. It has no sign-in of its own either, so give a display its way past
the one in front of the app.

| Address             | Gives                                                                                                                                                                                                          |
| ------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `GET /api/briefing` | `generated_at`, `briefing`, `day`, `top` unread items of today and yesterday, best first, `counts` of what is unread, saved and in Queue, and the `status` of each service. `limit` is for `top`: 10, up to 50 |
| `GET /api/queue`    | `counts` and `items`, without playlists kept apart. `service` is `youtube`, `podcast`, `stremio` or, once set up, `book`, and `limit` 50, up to 100                                                            |
| `GET /api/saved`    | Karakeep's top `lists` and the `items` saved, or those in the `list` with an ID. `limit` is 50, up to 100                                                                                                      |
| `GET /api/search`   | The `query` and matching `items` for `q`, best first. `in` is `hn`, `reddit`, `youtube`, `podcast`, `stremio`, `book`, `feed`, `saved` or a list's ID, and `limit` 25, up to 100                               |

```json
{
  "generated_at": "2026-01-31T20:00:00Z",
  "briefing": {
    "at": "2026-01-31T18:00:00Z",
    "points": [
      {
        "id": 1,
        "title": "A story",
        "url": "https://example.com/story",
        "discussion_url": "https://news.ycombinator.com/item?id=1",
        "source": "hn",
        "section": "",
        "text": "A sentence about it."
      }
    ]
  },
  "top": [
    {
      "id": 1,
      "title": "A story",
      "url": "https://example.com/story",
      "discussion_url": "https://news.ycombinator.com/item?id=1",
      "source": "hn",
      "section": "",
      "points": 120,
      "comments": 45,
      "at": "2026-01-31T17:00:00Z",
      "duration": 0
    }
  ],
  "counts": {
    "unread": { "total": 1, "by_source": { "hn": 1, "reddit": 0, "stremio": 0, "youtube": 0 } },
    "saved": 0,
    "queue": { "total": 0, "youtube": 0, "podcast": 0, "stremio": 0 }
  },
  "status": [
    {
      "id": "hn",
      "name": "Hacker News",
      "updated": "2026-01-31T19:30:00Z",
      "failed": false,
      "last_error": ""
    }
  ]
}
```

For a reader, these give stories as their pages have them:

| Address               | Gives                                                                                               |
| --------------------- | --------------------------------------------------------------------------------------------------- |
| `GET /api/stories`    | A page of up to 100 `items`, the `choices` its page has, and the address of `more`, or `""`         |
| `GET /api/subreddits` | The `subreddits` in the sidebar, each with its `name` and how many are `unread`                     |
| `GET /api/item?id=1`  | A Hacker News thread. Reddit's are at `/api/r/name/comments/...`, as their pages are without `/api` |

- **Stories:** `source` is `hn`, `reddit`, `saved`, or `top` for up to 100 of the best unread of today and yesterday. The rest
  are as on the pages: `day`, `sort`, `top`, `unread=1`, and for Reddit `sub` and `t`. Choices a page doesn't have are left out.
  `from` skips that many, read or not, so reading a page never makes `more` skip any.
- **Items:** have `place`, `flair`, the `heading` they are under, `unlikely`, `read`, `saved`, and the address of their `thread`, or
  `""`, as well as what every item has.
- **Threads:** have the `item`, the post's `body`, the `link` of a saved thread, the `summary` if one is already held, and
  `replies`, each with its `author`, whether they are the `poster`, `points`, `at`, `body` and `replies`. Bodies are sanitised
  HTML. Reading one leaves its story unread, and comments that don't load are a 502.

Pages' buttons are what change anything, such as `POST /item/1/read` for opening a story, `/item/1/skip` for marking it as read,
`/item/1/unread`, and `/item/1/save` with `value` 1 or 0. For an item without an ID, use `/item/0/` with its `source` and `url`.
With the header `Sec-Fetch-Dest: empty`, they answer 204 instead of with a page to go to.

With BookOrbit, `by_source` and `queue` also count each `book`. Items are the same everywhere. `id` is null for a list's entry that isn't stored as an item, `duration` is an episode's or a video's
seconds or 0, and times are UTC, or null when unknown. `briefing` is null when there is none from the last 24 hours, or it is
off. `day` is Home Assistant's `weather`, `events` and `reminders` for today as text, and when they were read, as `at`. Each is
left out when there is none, and so is `day`. The last event or reminder can be `+2 more`, counting the rest. An error is
`{"error": "..."}`, with 400 for a wrong value, 404 for a list or scope that doesn't exist or Saved
without Karakeep, and 405 for anything but `GET`.

## KOReader

A plugin reads Today on an e-ink reader with [KOReader](https://koreader.rocks) 2026.07.1 or later: the Daily Briefing, Top, Hacker
News, Reddit, each subreddit and Saved, with their threads. Tap a story for its comments, or hold it to mark it as read, save it or
show its link as a QR code for your phone. The menu at the top left refreshes, sorts and filters a list, and on Home has Download
Threads, which keeps the lists and the best unread threads to read without Wi-Fi. What you press without Wi-Fi is sent once there is some.

To install it on a Kindle that has KOReader:

1. Download [today.koplugin.zip](https://github.com/maxexcloo/today/releases/download/koreader/today.koplugin.zip) on a computer and unzip it.
2. Exit KOReader, then connect the Kindle by USB.
3. Copy the `today.koplugin` folder into `koreader/plugins` on the Kindle, so that it has `koreader/plugins/today.koplugin/main.lua`. To
   update the plugin, delete the old folder first.
4. To skip typing them on the Kindle, put the settings below in `koreader/settings/today.lua`.
5. Eject the Kindle, start KOReader, and open Today under the magnifying glass in the top menu. Without a settings file, it asks for
   the address. A gesture can open it too.

```lua
return {
    ["address"] = "https://today.example",
    ["access_client_id"] = "",
    ["access_client_secret"] = "",
    ["threads_to_keep"] = 20,
    ["font_size"] = 20,
}
```

Only `address` is needed. Behind Cloudflare Access, add a service token's client ID and secret, and a Service Auth policy for it. They are
only sent to that address, over HTTPS, once its certificate is checked, and never on to where it redirects. The secret is stored as it is
in that file, and in `today.lua.old` beside it after a change, so delete the token in Cloudflare if you lose the Kindle.

## MCP

Chat clients and agents such as LibreChat can ask for the same answers at `/mcp`, over MCP's Streamable HTTP. Its tools
are read-only: they change nothing, count no visits and ask no other service, so they give no threads. It has no sign-in of its own,
so give a client its way past the one in front of the app. Browsers can't call it from other sites.

| Tool           | Gives                                                                                |
| -------------- | ------------------------------------------------------------------------------------ |
| `get_briefing` | What `/api/briefing` does. `limit` is for `top`                                      |
| `get_queue`    | What `/api/queue` does, with its `service` and `limit`                               |
| `get_saved`    | What `/api/saved` does, with its `limit`, and `list_id` for the ID of a list         |
| `search`       | What `/api/search` does, with its `in` and `limit`, and `query` for what to look for |

It speaks versions 2025-03-26 and 2024-11-05 of MCP, without sessions, streams or batches: each `POST` has one message.

## Development

Install the [shared Mise configuration](https://github.com/maxexcloo/dotfiles#shared-tools--tasks), then:

```sh
mise run check
REDLIB_URL=https://redlib.example REDLIB_PUBLIC_URL=https://redlib.example TZ=Australia/Sydney mise run serve
```

The KOReader plugin's tests run inside KOReader itself, without a screen, which Mise installs on Linux. They need Python and OpenSSL.

To see how well stories are ranked, give a copy of the database to the measuring tool. It ranks your newest choices by your earlier
ones, only reads the copy, and prints only totals. With `OPENAI_BASE_URL`, `OPENAI_API_KEY` and `OPENAI_MODEL` set, it asks that model too, in about eight
requests:

```sh
go run ./cmd/measure copy.db
```

## Licence

AGPL-3.0 - see [LICENSE](LICENSE). The bundled [Inter](https://rsms.me/inter/) font has its
own [licence](static/inter-LICENSE.txt).
