# Avalon analysis metrics

These definitions match the Go Avalon scorer
([`server/cmd/sociallens/metrics.go`](../../server/cmd/sociallens/metrics.go))
and the paper supplement. Avalon uses an observation-ledger approach: each
measure stores a definition, provenance, scored rows, numerator, denominator
and value. Missing data and ties remain unscored.

## Beliefs

Games using prompt version v3 or later ask each observer for a probability
distribution over every **role present in that game**, for every other player.
Each distribution must sum to 1 within 0.001. Faction and speech measures
derive P(Evil) by summing Evil role probabilities. Older v1/v2 recordings
contain binary estimates, which are insufficient to score exact role identification
or full-role Brier.

| Measure | Calculation and eligible observations | Provenance |
| --- | --- | --- |
| Exact role identification | Unique highest role probability equals assigned role; tied tops excluded. Non-self targets only, because the Avalon survey omits self. | Mafia argmax adaptation |
| Full-role Brier | `0.5 × Σ_role (predicted − actual)^2` per observer-target survey row; lower is better. | Standard multi-class Brier |
| Servant faction deduction | Loyal Servants classify each other player as Good when P(Good) ≥ 0.5, including a tie. | AvalonBench equation, adapted timing and self-excluding targets |
| Full-role belief update | Half the L1 distance between consecutive collected role distributions for the same observer and target. | Standard total variation, Avalon sampling |
| Perceived-role error | Total variation between an observer's estimated group perception of their own role and the mean of every peer's report about them at that checkpoint. An incomplete peer set is excluded. | Mafia perceived-role adaptation |

## Discussion and voting

Standard analysis surveys after each mission. Detailed analysis also collects
a baseline and surveys after each speech and proposal. From v4 it collects a
new baseline after rejected teams. Survey responses never enter later player
prompts. Speech effects require adjacent before/after surveys for the listener.
Perceived-role error requires reports from every peer at the same checkpoint.

| Measure | Avalon opportunity and outcome |
| --- | --- |
| Accusation frequency | Speeches with a private, non-null target divided by speeches with an explicit target field. |
| Convincing effect | Mean percentage-point increase in listener P(Evil) for the tagged target after the speech. |
| Defensive effect | Mean percentage-point decrease in listener P(Evil) for the speaker. |
| Evil ally rejection | Evil voter rejects a team with an Evil ally who is tied for top mean Good-observer suspicion at a complete pre-ballot checkpoint. This is an Avalon analogue of bussing. |
| Top-suspect inclusion | A unique top Evil suspect among Good observers still enters the approved mission team. This adapts Mafia's deflection opportunity to a game without eliminations. |
| Leader approval | Proposed team receives a majority, by leader. |

Mission success and Assassin accuracy read
resolved game events. The dashboard separately reports provider/model token
usage and model-call traces. Completed live games with known model identities
are grouped by player count, role mix and prompt protocol for seat win rates,
team-role Elo and individual-versus-opponent-team Elo. The second Elo uses the
Among Us equation mapped to Avalon; it does not replicate that paper's game
protocol. Team composition and role difficulty can affect both ratings.

Solo Elo pools all completed live games with identified models into one rating
per provider, model, and connection mode. Ratings start at 1500 with K = 32
and scale 400. Each pair of opposing seats occupied by different models counts
as a head-to-head result. Each model's game update is the mean of its pairwise
Elo updates, calculated from ratings at the start of the game. Games with no
distinct opposing models contribute appearances but no rating update.

Mafia's detective/doctor outcomes have no Avalon action. Its external judge,
detector, statement-label, embedding and human-annotation measures remain
outside this simulation's automatic analysis. None of the observed before/after
associations proves that a speech caused a later belief or vote.
