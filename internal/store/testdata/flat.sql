-- The database as it was made when the app was one package, which must open as it is.
CREATE TABLE IF NOT EXISTS items (
  id INTEGER PRIMARY KEY,
  source TEXT NOT NULL,
  external_id TEXT NOT NULL,
  title TEXT NOT NULL,
  url TEXT NOT NULL,
  discussion_url TEXT NOT NULL,
  section TEXT NOT NULL,
  points INTEGER NOT NULL,
  comments INTEGER NOT NULL,
  picture TEXT NOT NULL,
  at INTEGER NOT NULL,
  rating INTEGER NOT NULL DEFAULT 0,
  read INTEGER NOT NULL DEFAULT 0,
  watch TEXT NOT NULL DEFAULT '',
  playlist_item_id TEXT NOT NULL DEFAULT '',
  UNIQUE (source, external_id)
) STRICT;
CREATE INDEX IF NOT EXISTS items_at ON items (at);
-- Created is 1 for a bookmark added to Karakeep from here, and 2 for another that the reader pressed
-- off here, until it is deleted there. Wanting one again must end a 2, so that only a press deletes it.
CREATE TABLE IF NOT EXISTS bookmarks (
  item_id INTEGER PRIMARY KEY,
  wanted INTEGER NOT NULL,
  at INTEGER NOT NULL,
  bookmark_id TEXT NOT NULL DEFAULT '',
  created INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX IF NOT EXISTS bookmarks_remote ON bookmarks (bookmark_id);
CREATE TABLE IF NOT EXISTS changes (
  list_id INTEGER NOT NULL,
  url TEXT NOT NULL,
  item_id INTEGER NOT NULL,
  wanted INTEGER NOT NULL,
  sent INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (list_id, url)
) STRICT;
-- Lists deleted from here, so that nothing brings one back or gives its ID to another.
CREATE TABLE IF NOT EXISTS deleted (list_id INTEGER PRIMARY KEY, service TEXT NOT NULL, remote_id TEXT NOT NULL) STRICT;
CREATE TABLE IF NOT EXISTS entries (
  list_id INTEGER NOT NULL,
  key TEXT NOT NULL,
  url TEXT NOT NULL,
  title TEXT NOT NULL,
  section TEXT NOT NULL,
  at INTEGER NOT NULL,
  position INTEGER NOT NULL,
  PRIMARY KEY (list_id, key)
) STRICT;
-- What else is known of the episodes among the items: their show's ID and their length and the reader's
-- position in seconds, where their audio is, whether they were among the last new ones read, and when
-- their own state was last asked for.
CREATE TABLE IF NOT EXISTS episodes (
  item_id INTEGER PRIMARY KEY,
  show TEXT NOT NULL,
  length INTEGER NOT NULL,
  position INTEGER NOT NULL,
  audio TEXT NOT NULL,
  fresh INTEGER NOT NULL DEFAULT 0,
  asked INTEGER NOT NULL
) STRICT;
-- Every link in Karakeep, in a list or not.
CREATE TABLE IF NOT EXISTS kept (
  key TEXT PRIMARY KEY,
  url TEXT NOT NULL,
  title TEXT NOT NULL,
  section TEXT NOT NULL,
  at INTEGER NOT NULL
) STRICT;
-- What each service last said the reader follows: YouTube's channels, by their IDs, as youtube and by
-- their feeds in Miniflux as miniflux, and Pocket Casts' shows as podcast.
CREATE TABLE IF NOT EXISTS follows (service TEXT NOT NULL, id TEXT NOT NULL, title TEXT NOT NULL, PRIMARY KEY (service, id)) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS listed (period TEXT NOT NULL, item_id INTEGER NOT NULL, PRIMARY KEY (period, item_id)) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS lists (
  id INTEGER PRIMARY KEY,
  service TEXT NOT NULL,
  remote_id TEXT NOT NULL DEFAULT '',
  parents TEXT NOT NULL DEFAULT '',
  title TEXT NOT NULL,
  renamed INTEGER NOT NULL DEFAULT 0,
  editable INTEGER NOT NULL DEFAULT 1,
  owned INTEGER NOT NULL DEFAULT 1,
  size INTEGER NOT NULL DEFAULT 0,
  read_at INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE UNIQUE INDEX IF NOT EXISTS lists_new ON lists (service, title) WHERE remote_id = '';
CREATE TABLE IF NOT EXISTS media (
  item_id INTEGER PRIMARY KEY,
  kind TEXT NOT NULL,
  width INTEGER NOT NULL,
  height INTEGER NOT NULL,
  hls TEXT NOT NULL,
  mp4 TEXT NOT NULL
) STRICT;
-- Entries on their way to another list, where list 0 is the Today playlist behind Queue.
CREATE TABLE IF NOT EXISTS moves (list_id INTEGER NOT NULL, url TEXT NOT NULL, to_id INTEGER NOT NULL, PRIMARY KEY (list_id, url)) STRICT;
CREATE TABLE IF NOT EXISTS nested (list_id INTEGER PRIMARY KEY, parent TEXT NOT NULL) STRICT;
-- Videos YouTube wouldn't add to a playlist, where list 0 is the one behind Queue, or for an episode Up Next.
CREATE TABLE IF NOT EXISTS refusals (
  list_id INTEGER NOT NULL,
  url TEXT NOT NULL,
  is_full INTEGER NOT NULL,
  at INTEGER NOT NULL,
  PRIMARY KEY (list_id, url)
) STRICT;
CREATE TABLE IF NOT EXISTS scores (item_id INTEGER PRIMARY KEY, score INTEGER NOT NULL) STRICT;
CREATE TABLE IF NOT EXISTS settings (name TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT;
CREATE TABLE IF NOT EXISTS skipped (item_id INTEGER PRIMARY KEY, batch INTEGER NOT NULL) STRICT;
CREATE TABLE IF NOT EXISTS summaries (item_id INTEGER PRIMARY KEY, comments INTEGER NOT NULL, text TEXT NOT NULL) STRICT;
-- What a service last said of an item, or was last sent and when. The kind is later, like, read or star,
-- or for an episode played, starred or upnext.
CREATE TABLE IF NOT EXISTS synced (
  item_id INTEGER NOT NULL,
  kind TEXT NOT NULL,
  value INTEGER NOT NULL,
  sent INTEGER NOT NULL,
  PRIMARY KEY (item_id, kind)
) STRICT, WITHOUT ROWID;
-- Presses a service is still to be sent, of the same kinds or bookmark.
CREATE TABLE IF NOT EXISTS unsent (
  number INTEGER PRIMARY KEY AUTOINCREMENT,
  item_id INTEGER NOT NULL,
  kind TEXT NOT NULL,
  UNIQUE (item_id, kind)
) STRICT;
-- The IDs of the channels that videos are from.
CREATE TABLE IF NOT EXISTS videos (url TEXT PRIMARY KEY, channel TEXT NOT NULL) STRICT, WITHOUT ROWID;
-- How often each subreddit's page was opened on a day, such as 2026-01-31, or a channel's or show's, whose
-- ID follows youtube: or podcast: there.
CREATE TABLE IF NOT EXISTS visits (
  sub TEXT NOT NULL COLLATE NOCASE,
  day TEXT NOT NULL,
  count INTEGER NOT NULL,
  PRIMARY KEY (sub, day)
) STRICT, WITHOUT ROWID;

-- Made-up rows, one of each kind that must be kept.
INSERT INTO items (id, source, external_id, title, url, discussion_url, section, points, comments, picture, at, rating, read, watch, playlist_item_id) VALUES
  (1, 'hn', '1', 'A story', 'https://example.com/story', '', '', 10, 2, '', 1767200000, 1, 1, '', ''),
  (2, 'youtube', '2', 'A video', 'https://www.youtube.com/watch?v=video', '', 'A Channel', 0, 0, '', 1767200100, 0, 0, 'later', 'entry'),
  (3, 'podcast', '00000000-0000-4000-8000-000000000001', 'An episode', 'https://pca.st/episode/00000000-0000-4000-8000-000000000001', '', 'A Show', 0, 0, '', 1767200200, 0, 1, '', '');
INSERT INTO bookmarks VALUES (1, 1, 1767200300, 'one', 1);
INSERT INTO entries VALUES (1, 'one', 'https://example.com/story', 'A story', 'example.com', 1767200000, 0);
INSERT INTO episodes VALUES (3, '00000000-0000-4000-8000-000000000100', 3720, 60, 'https://audio.example/1.mp3', 1, 1767200000);
INSERT INTO follows VALUES ('youtube', 'UCone', 'A Channel'), ('podcast', '00000000-0000-4000-8000-000000000100', 'A Show');
INSERT INTO lists (id, service, remote_id, title, size, read_at) VALUES (1, 'karakeep', 'mine', 'Mine', 1, 1767200000), (2, 'youtube', 'PL_1', 'Videos', 0, 1767200000), (3, 'podcast', 'show', 'Commute', 0, 1767200000);
INSERT INTO settings VALUES ('subreddits', 'one two'), ('youtube-playlist', 'PL_2');
INSERT INTO skipped VALUES (3, 1);
INSERT INTO unsent (item_id, kind) VALUES (1, 'read');
INSERT INTO videos VALUES ('https://www.youtube.com/watch?v=video', 'UCone');
INSERT INTO visits VALUES ('one', '2026-01-01', 3), ('youtube:UCone', '2026-01-01', 2);
