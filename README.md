# Unseen

Unseen answers "what do we watch tonight?" from your [Plex](https://www.plex.tv/) library: it suggests three movies that nobody watching has seen yet, and you pick one. Choose who is watching, and, if you like, the genres you feel like and how long the movie may be. Each suggestion shows its poster with its [IMDb](https://www.imdb.com/) rating, what it is about, and a button that opens it on Plex.

## How it works

**Who's watching.** The household is the [Plex Home](https://support.plex.tv/articles/203815766-what-is-plex-home/) of the server's owner, as plex.tv tells. On the page you choose who of them is watching tonight; the settings say who it is unless you choose otherwise, by default the owner alone.

**What counts as seen.** Plex's own watched state, of each person watching: a movie they played to the end, marked as watched by hand, or started. A movie any of them has seen isn't suggested.

**What is suggested.** Three movies at a time, at random, from those that:

1. Nobody watching has seen.
2. Come first in their saga, among those not seen: of the three *Lord of the Rings*, only the first, until it is seen. The sagas are the collections Plex makes from The Movie Database; those you make by hand don't count.
3. Have one of the genres chosen, if any, and are no longer than the length chosen, if any.
4. Weren't suggested in the last 7 days, unless too few others are left: those suggested longest ago then fill in.
5. You didn't mark **Never**. The **Hidden** page lists them, to let them be suggested again.

The better rated a movie is on IMDb, the likelier it is to come up: a movie rated 8 is about four times as likely as one rated 6. A rating of few votes counts for less, so that an obscure movie rated 9 by a hundred people doesn't outweigh a classic. Without genres chosen, the three are of different genres as far as the library allows.

**The library.** Unseen reads Plex's movie libraries when it starts, every hour, and when you press **Read now**: only the movies that changed, in full. What each person has seen is read from Plex each time you ask for suggestions, so a movie watched last night is never suggested this morning.

**Ratings.** IMDb's ratings, and their votes, are read from IMDb once a day, for every movie with an IMDb ID. When IMDb can't be reached, the ratings read before stand in, or else the IMDb rating Plex holds, without its votes. IMDb's data is for personal, non-commercial use: see [IMDb's conditions](https://help.imdb.com/article/imdb/general-information/can-i-use-imdb-data-in-my-software/G5JTRESSHJBBHTGX).

**Watch on Plex** opens the movie on [app.plex.tv](https://app.plex.tv/), from which you play it, or cast it to the TV. Nothing needs telling Unseen which one you picked: it is seen once you watch it.

> [!IMPORTANT]
> The web page has no authentication: it is meant for your local network. To reach it away from home, connect through a VPN rather than exposing it to the internet.

## Getting started

### What you need

- Plex Media Server, and the Plex account that owns it, to sign in with. Only the owner may ask plex.tv for the tokens of the others in the Plex Home, with which the server tells what each of them has seen. **Sign in with Plex**, on the settings page, gives Unseen a token of its own, which plex.tv lists among the account's devices as Unseen, to revoke apart from other apps.
- The server shared with each member of the Plex Home, as it is by default.

### Docker Compose

```yaml
services:
  unseen:
    image: rrvieir4/unseen:latest
    container_name: unseen
    restart: unless-stopped
    user: "1000:1000"
    ports:
      - "7881:7881"
    environment:
      - TZ=Europe/Lisbon
    volumes:
      - ./unseen:/data
    read_only: true
    cap_drop:
      - ALL
    security_opt:
      - no-new-privileges:true
```

The `./unseen` folder must exist and be writable by the `user` set, which owns the database. Then open `http://<host>:7881/settings`: enter Plex's address and **Sign in with Plex**, test the connection, which checks the account owns the server and lists the household, and save. The library is read in a few seconds, and the suggestions page is ready.

### Configuration

Everything is set on the web page and kept in the database:

| Setting                                 | Default         | What                                                                          |
| --------------------------------------- | --------------- | ----------------------------------------------------------------------------- |
| Plex address and token                  |                 | The server, and the owner's token, which **Sign in with Plex** fills in.      |
| Who's watching, unless chosen otherwise | The owner alone | Who the page starts with.                                                     |
| Keep a movie suggested away for         | 7 days          | How long before it may come up again, unless too few others are left. 0 for no wait. |

Only how Unseen runs is set with environment variables:

| Variable        | Default     | What                                                   |
| --------------- | ----------- | ------------------------------------------------------ |
| `TZ`            | UTC         | The time zone of the log's times.                      |
| `DATABASE_PATH` | `unseen.db` | The SQLite database. The image sets `/data/unseen.db`. |
| `LOG_LEVEL`     | `info`      | `debug`, `info`, `warn` or `error`.                    |

## Development

It needs Go and Node. `make` lists the tasks:

```console
make run      # build and run at http://localhost:7881, configured by .env (see .env.example)
make dev      # the same, with a live-reloading UI at http://localhost:5173
make check    # the Go tests, go vet, gofmt, golangci-lint, and the UI's type check and lint
make image    # the Docker image, into the local Docker
go test -v -run TestEndToEnd ./cmd/unseen    # the whole app against fake Plex, plex.tv and IMDb
```

## License

[MIT](LICENSE)
