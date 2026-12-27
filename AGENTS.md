# Contributor guide

One Go package, modelled on `deaddrop` (rooms, polling, timer) and `scruples` (majority votes,
player-written prompts).

- `game.go`: all the rules, pure functions on `State`. No database or HTTP.
- `db.go`: one row per room, with `State` as JSON. `Mutate` is the only way to change a room.
- `handlers.go`, `http_helpers.go`, `routes.go`: HTTP, cookies, CSRF and rate limiting.
- `view.go`: what one player is allowed to see.
- `categories.go`: the built-in list.

## Things to keep true

- **Never redraw `#game` while people are typing.** Pages poll `/state` and redraw when the room
  version changes. Anything that happens during writing (autosave, done, joining) sets
  `rm.Quiet` so the version stays put; `#progress` polls separately.
- **Answers are secret until review.** Only `buildView` decides what is shown.
- **`Player.ID` is the login cookie.** Never render it; use `Player.Num`.
- **The server owns the clock.** Every poll and action calls `expire`. Saves are accepted for
  `deadlineGrace` after the buzzer.
- **Guard shared buttons.** Forms post the round or category the player was looking at, so two
  people tapping Next at once only advance once.
- `State` is stored as JSON: new fields must work when missing from an old row.
- No inline styles or scripts (the CSP blocks them). Design for a 390px phone first.
