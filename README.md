# Today

A daily reading page for Hacker News, Reddit, YouTube and any other feed, for one
person to host themselves.

- **By Day:** every Hacker News front page story and each subreddit's top posts, with
  top 10, 20 and 50% filters ranked within each source.
- **Comments:** Hacker News and Reddit threads, on a page of their own.
- **Watch Later:** saved videos go to a private YouTube playlist called Today, and
  leave it once watched.
- **Likes & Dislikes:** kept for ranking stories later.

## Setup

Run `ghcr.io/maxexcloo/today` with a volume it can write to as user 568, **behind
something that signs people in**: the app has no sign-in of its own.

| Variable                                   | Purpose                                                                 |
| ------------------------------------------ | ----------------------------------------------------------------------- |
| `DATA_DIR`                                 | Where the database lives                                                |
| `REDLIB_URL`                               | [Redlib](https://github.com/redlib-org/redlib), as the app reaches it   |
| `REDLIB_PUBLIC_URL`                        | Redlib, as your browser reaches it                                      |
| `MINIFLUX_URL`, `MINIFLUX_API_KEY`         | Optional: [Miniflux](https://miniflux.app), for YouTube and other feeds |
| `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` | Optional: YouTube sign-in                                               |
| `PUBLIC_URL`                               | This app's address, needed for YouTube sign-in                          |
| `PORT`                                     | Defaults to 8080                                                        |
| `TZ`                                       | Decides when a day starts                                               |

Reddit posts come from the subreddits in Redlib's `REDLIB_DEFAULT_SUBSCRIPTIONS`.

### YouTube

1. In [Google Cloud](https://console.cloud.google.com), create a project and enable the
   **YouTube Data API v3**.
2. Set up the OAuth consent screen for external users, then publish the app. While it is
   in testing, Google ends each sign-in after seven days.
3. Create an OAuth client for a **web application**, with
   `<PUBLIC_URL>/youtube/callback` as its redirect address.
4. Set the client's ID and secret, then choose **Connect YouTube** on the page. Google
   warns that the app is unverified, as it is your own.

Subscriptions are kept in a Miniflux category called YouTube Subscriptions. Channels
you unsubscribe from are removed from it.

## Development

Install the [shared Mise configuration](https://github.com/maxexcloo/dotfiles#shared-tools--tasks), then:

```sh
mise run check
REDLIB_URL=https://redlib.example REDLIB_PUBLIC_URL=https://redlib.example mise run serve
```

## Licence

AGPL-3.0 - see [LICENSE](LICENSE).
