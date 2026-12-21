# Go Social Lens Server

Run from this directory with Go 1.22 or later.

```sh
go run ./cmd/sociallens
```

Open http://127.0.0.1:4175 and choose Mafia or Avalon. The Go server serves the browser interface from `experiment/public`. Use the game tabs to create, step, play, pause, and export recordings. Avalon includes the transcript with each speech's private target and yield, the event ledger, model comparison, Elo ratings, pooled analysis, and interactive trends. Mafia includes its roster, transcript, recordings, model-call timeline, and the document metrics. Both games use `experiment/data/go-avalon-runs` by default (override with `-data`). Optional read-only Avalon archives can be mounted with `-bundles`.

Go Mafia supports configurable roles, urgency-poll discussions with yielding on every day, day and night openings, day vote rules, secret night actions, and full-history prompts. Each new game, Mafia or Avalon, draws its player names from a pool of 15 by the seed, separately from the role draw, so a seat keeps neither its name nor the set of names across games. Seat assignments should be keyed `p1` to `pN`; a key that names a player only works if that name was drawn. It snapshots private beliefs at each information event and collects the role-state surveys in the background while the game is played. The browser scores the documented observations with the same formulas as the offline Mafia exporter below.

New Mafia games use prompt version `mafia-go-full-history-v3`. Every prompt describes the discussion rules: a speaker yields only when the message directly asks that player a question or requests a response to a specific point, the speech task lists the eligible yield targets and says who yielded the turn, and a declined turn counts toward the three-turn limit. Every message names the player it blames or accuses in `intendedTarget`, or null. The task says this field is private research metadata that other players never see, and the game saves it on the speech event. Games saved under `mafia-go-full-history-v2` keep its one-sentence target instruction, and games under `mafia-go-full-history-v1` keep its shorter tasks.

New Avalon games use prompt version `avalon-go-polling-v3`, which discusses every team proposal the way Mafia discusses a day. The leader proposes a team, the players discuss that pending team, the leader keeps or revises it, and everyone votes. Before every speaking turn, the players with turns left answer an urgency poll from 1 to 10 or pass, and the most urgent speaks, with a seeded tie-break. A speaker may yield to a player the message directly asks a question; that player speaks next without a poll and is told who yielded. Each player has three turns per discussion, declined turns included, and each proposal starts a fresh budget. When every eligible player passes, the discussion ends. The speech, urgency and survey tasks use Mafia v3's wording: a speech has at most 500 words and 5,000 characters, and every message names the player it blames in `intendedTarget`, private research metadata that other players never see. A reply in the wrong format is asked again once; a speech is then cut to its first 500 words or counted as a declined turn, and an urgency answer passes. After every information event (the opening, each proposal and revision, each speech, each vote result with its ballots, each mission result and the assassination), every player gets a frozen survey with role beliefs for every other player over the game's roles, `perceivedRole`, how the others collectively see their own role, and `intendedVote`, `approve`, `reject` or `undecided`, for the team pending a vote, if any. Distributions are scaled to sum to 1 as in Mafia, and a survey gets three tries before it is marked failed. A v3 game stops after 4,000 model requests and keeps its calls in a call log, like Mafia. Games saved under `avalon-go-urgency-v2` keep one urgency poll and one statement of under 100 words per player per discussion, a discussion before and after each proposal, mission-result surveys, inline calls and the 1,600 and 2,000 request limits, and games under `avalon-go-names-v1` keep their schedule.

For live games, export `OPENROUTER_API_KEY` for OpenRouter, or pass `-local-models ../examples/models.example.json` with your OpenAI-compatible endpoints.

1. Fetch `GET /api/bootstrap` and use its token as the `X-Observatory-Token` header for POSTs.
2. Create a game with `POST /api/mafia` or `POST /api/avalon`. Set `mode` to `live` and supply `assignments` keyed by player name or seat key, with `provider`, `model`, and `mode: "api"` on each seat. Every Mafia day discusses by urgency poll with yielding and a three-turn limit per player, so there is no discussion setting; `discussionMode` may be omitted or set to `"polling"`. Its default role counts are two mafia, one detective, one doctor, and five villagers. Day votes default to the benchmark rules: a player is eliminated only with at least half the living players' votes (`dayVoteThreshold: "half-alive"`), players may abstain, and players may vote for themselves. Set `dayVoteThreshold` to `"plurality"`, or `allowVoteAbstention` or `allowSelfVoting` to `false`, to turn a rule off. Games saved before these defaults keep the rules they were created with. A Mafia game stops after 4,000 model requests unless `callLimit` sets a lower number.
3. Start games with `POST /api/batches/play` and a JSON object containing `runIds`. The batch can mix games. The game-specific endpoints `/api/mafia/batches/play` and `/api/avalon/batches/play` accept games of that type.
4. Inspect an individual game at `GET /api/<game>/<id>/activity`. Use `POST /api/<game>/<id>/pause` to pause and `POST /api/<game>/<id>/play` to continue from its checkpoint.

Instead of `assignments`, a new game can give a seat pool, for example `"seatPool": {"models": [...], "use": 7}` with one connection per model. The game draws `use` of the listed models by the seed, without replacement, and `use` may not exceed the number of seats. Each drawn model gets one seat, each remaining seat draws one of the drawn models, each with equal probability and independently of the other seats, and the seats are then shuffled. With 7 models and 9 seats, every model plays, and the two extra seats go to two models or both to one. The draw has its own stream of the seed and leaves names and roles unchanged. The game saves the pool with `drawn`, the positions in `models` of the drawn models in ascending order, `draw: "each-model-once-v2"` for this rule, and the seats' connections in `assignments`. Games saved before this rule have no `draw` field; each of their seats drew independently, so a drawn model could get no seat. Every listed model must be usable when the game is created, not only the drawn ones. A request may not give both `assignments` and `seatPool`.

## Request scheduling

Every model request goes through one dispatcher. A backend is one vLLM server or one OpenRouter model. Each request is either gameplay or a survey, and each backend has two limits.

| Limit | Meaning | Set with |
|---|---|---|
| fill | Requests to keep in flight. Surveys top the backend up to this number. | `concurrency` in the local manifest, or `-model-inflight` (default 3) |
| burst | Extra requests that only gameplay may use, so gameplay never waits for a survey to finish. | `burst` in the local manifest, or `-model-burst` (default 4) |

A gameplay request starts whenever fewer than fill + burst requests are in flight. A survey starts only below fill and only when no gameplay request is waiting on that backend. Within each kind, requests start in arrival order.

A request that fails for a passing reason is sent again after 2 s, 8 s, 30 s, 1 min, 2 min and 5 min, about 8.7 minutes in all: a refused or dropped connection, a cut-off reply, or an HTTP 408, 429 or 5xx. A `Retry-After` header can lengthen a wait up to 10 minutes. A request that runs out of time is sent once more. Other HTTP errors, such as 400 or an authentication or credit error, are final. A request that still fails pauses its game, as before. An answer that arrives but breaks the format is not a request failure: gameplay asks once more and then uses the recorded fallback, and a survey gets three tries before it is marked failed.

Mafia and new Avalon games give the dispatcher work to schedule in two ways.

- Surveys are frozen snapshots, so their answers do not depend on when they are asked. Each one is queued as soon as its event happens, for every running game. One survey that cannot be sent stops that game's surveys and leaves its gameplay running; the game then ends paused with the reason, and Play collects the rest.
- Requests that do not depend on each other are sent together: the urgency answers of one poll, Mafia ballots and night actions, and Avalon team votes and mission cards. Speeches are sent one at a time. Answers are applied in the usual order, so prompts, results and seeded tie-breaks match a game played one request at a time.

`-parallel-games` limits the games in gameplay. A game frees its place when it is decided, and its remaining surveys keep running beside the next game.

Two flags change when and how surveys are sent. Neither changes a survey's prompt or answer.

- `-surveys-after-gameplay` holds a game's surveys until the game is decided, so they do not slow the games still being played. The game then frees its place and asks all its surveys at once.
- `-openrouter-batch-surveys` sends OpenRouter Mafia and Avalon surveys through OpenRouter's Batch API (`POST /api/v1/batches`), which usually costs half the normal price. Requests for one model and configuration are gathered until none has joined for 20 seconds and then submitted as one batch of at most 1,000 requests and 100 MB. The batch is checked once a minute until it finishes, which usually takes minutes but may take up to a day. The body is the normal one without the `provider` and `stream` options, which the Batch API rejects, so the batch keeps OpenRouter's own provider choice. Batched surveys do not take dispatcher slots. A request with an error result is sent again in a later batch, up to twice. A refused, failed or expired batch stops that game's surveys and leaves the game paused with the reason, and Play asks them again. Submitted batches and request hashes are journaled to `openrouter-batches.jsonl` inside the `-data` directory, so on restart the server resumes polling unfinished batches and delivers their replies to matching surveys instead of billing them twice. Each batched call records its batch ID as `batch` in the state file and the call log. `GET /api/scheduler` reports requests being gathered and batches running, and the server logs each batch's request counts and usage when it finishes.

`-hold-openrouter-surveys` sends no OpenRouter survey until `POST /api/surveys/release` (`python3 ../scripts/run_games.py release-surveys`), for example to batch them at night. Surveys for other providers run beside the games as usual, at survey priority. A decided game frees its place and waits, paused with the reason "OpenRouter surveys held until released"; release starts every such game again, and games still being played send theirs at their next step. A release with the body `{"models": [...], "runIds": [...]}` (`python3 ../scripts/run_games.py release-surveys --models a/b --runs-file ids.txt`) sends only the held surveys of those models in those games (either list may be left out) and keeps holding the rest. OpenRouter holds credit for every request in a running batch, so this lets a large backlog go out a part at a time. `POST /api/surveys/hold` (`python3 ../scripts/run_games.py hold-surveys`) holds new ones again, partial releases included. `GET /api/scheduler` reports `openRouterSurveysHeld`. Neither changes a survey's prompt or answer.

For a vLLM server, set `concurrency` to the number of requests where its tokens per second stop rising, and start vLLM with `--max-num-seqs` of at least fill + burst. `GET /api/scheduler` reports each backend: what is running and waiting, retries, failures, the share of time spent at fill, and the average number in flight. The server logs the same once a minute while a backend is busy. A backend that is rarely at fill needs more work, which means more games in play, not a different limit.

To serve one model from several vLLM servers, list them under `baseUrls` instead of `baseUrl`. Each server is its own backend with the entry's fill and burst, named `<provider>@<host><path>` in `GET /api/scheduler`. A new game takes the servers in turn, and all of its seats for that provider use the same one, so the game's prompts keep reusing that server's prefix cache. The chosen index is saved as `server` in each seat's connection. Seats keep one provider and model, so scores and metrics count the servers as one model.

```json
{ "provider": "local-deepseek", "model": "deepseek",
  "baseUrls": ["http://127.0.0.1:8102/v1", "http://127.0.0.1:8103/v1"],
  "reasoningLevel": "high", "maxOutputTokens": 65536, "concurrency": 32, "burst": 8 }
```

## Saved Mafia files

Each Mafia game, and each Avalon game under `avalon-go-polling-v3`, is two JSON files in the data directory. The Avalon state keeps its surveys in `frozenAvalonSurveys` and `surveys`, and its discussion in `avalonPolls` and `avalonTurns`; `GET /api/avalon/<id>/calls/<call>` returns one full call record.

| File | Holds | Written |
|---|---|---|
| `<id>.json` | The game state: configuration, seed and random state, roles, events, pending actions, polls, turns, votes, night actions, survey snapshots with their status, survey answers, the winner, and a short entry for every model request | Replaced as a whole after every gameplay step, and every few seconds while surveys finish |
| `<id>.calls.jsonl` | One JSON object per line for every model request: the prompt as sent, the raw reply, token usage, timing and errors | Appended, never rewritten |

The state file alone is enough to resume a game and to compute scores. It has `formatVersion` 2. In it:

- `mafiaState.frozenSurveys[i].status` is empty while the survey is open, then `done` or `failed`.
- `mafiaState.reports[n].job` is the position of the answered survey in `frozenSurveys`. Answers are in survey order once the game is complete.
- `calls[n]` has `id`, `action`, `provider`, `model`, `started`, `durationMs`, `status`, `usage`, and the `offset` and `length` of the full record in the call log.

A call is written to the log before the state that mentions it is saved. After a crash the log can hold calls made since the last checkpoint. They stay there, keep their IDs, and count toward the call limit, but they have no entry in `calls`; a survey among them is asked again on resume. Take answers from the state file and use the log for prompts, replies and cost.

A running or paused game is kept in memory. A finished Mafia game is read from its files when it is opened. `GET /api/mafia/<id>/calls/<call>` returns one full call record, and `GET /api/mafia/<id>/export` returns the state, the scores and every call record in one file. Keep the data directory on a local disk.

A Mafia game saved in the earlier single-file format still opens. If it is unfinished, its calls move to a call log the first time it is played.

## Scores from the files

`experiment/scripts/go-mafia-metrics.mjs` reads Go Mafia state files and exports the document metrics, including breakdowns by model and role. For full cross-game evaluation (Mafia and Avalon with game-level bootstrap intervals, BH FDR correction, Solo/Team Elo, and reliability checks), use the Python statistical pipeline in [`../analysis/`](../analysis/README.md). A Go API export also includes full call records.

```sh
node ../experiment/scripts/go-mafia-metrics.mjs ../experiment/data/go-avalon-runs
```

### Model settings and first-party endpoints

New live games save each seat's reasoning level, output cap and temperature support in the recording. Setup displays the defaults returned by `GET /api/bootstrap`. Set `reasoningLevel` or `maxOutputTokens` in a seat assignment to override the defaults. Use `default` to omit the reasoning option. OpenRouter receives the selected value as `reasoning.effort`. GPT-6 Luna's Max setting sends `max`. The catalog treats GLM 5.3 and GLM 5.3 Flash as separate models.

The benchmark supports OpenRouter, vLLM and authenticated OpenAI-compatible APIs. Native Anthropic Messages and Google generateContent transports are outside this protocol. An OpenAI-compatible endpoint can be configured in the same manifest with a server-side API key. For example:

```json
{
  "servers": [{
    "provider": "openai-direct",
    "model": "gpt-5.4",
    "baseUrl": "https://api.openai.com/v1",
    "apiKeyEnv": "OPENAI_API_KEY",
    "headers": {},
    "reasoningLevel": "high",
    "maxOutputTokens": 65536,
    "supportsTemperature": false,
    "reasoningParameter": "reasoning_effort",
    "outputTokenParameter": "max_completion_tokens"
  }]
}
```

Use `headers` for non-secret headers. For vLLM, the default reasoning field is `chat_template_kwargs.reasoning_effort`. The local manifest sets DeepSeek to High and leaves GLM and MiniMax at their server defaults.
