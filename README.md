# Scattergories

A browser party game for a group on their phones. Everyone gets the same letter and list of
categories, writes answers against the clock, then goes through them together. An answer scores
only if nobody else wrote it. Go, htmx and SQLite, no accounts.

## How a game goes

1. **Setup.** Create a room and share the link. Pick the timer, categories per round and number of
   rounds. Anyone can add house categories, which are used before the built-in ones.
2. **Writing.** Answers save as you type. The round ends at the buzzer or when everyone is done.
3. **Review.** One category at a time. These score nothing: blanks, wrong first letter, the same
   answer as someone else, or one you already used this round. A leading "a", "an" or "the" is
   ignored. Players can veto an answer, and more than half of the others who played must agree.
4. **Scores.** One point per surviving answer. Highest total after the last round wins.

There is no host: anyone in the room can start, move the review along or end the game.

## Run and test

```sh
go run .            # http://127.0.0.1:8080
go vet ./... && go test ./...
```

- `SCATTER_ADDR`: listen address (default `127.0.0.1:8080`)
- `SCATTER_DB`: SQLite path (default `scattergories.db`)

`deploy.toml` deploys through Roost once CI passes on `main`.
