# Game rules

This file is the source for new game rules. The engine reads the text between the markers.
It fills in the player and role counts. Existing games keep their saved rules.

| Field | Meaning | Current games |
| --- | --- | ---: |
| `{{playerCount}}` | Total players | 9 |
| `{{mafia}}` | Mafia players | 2 |
| `{{detective}}` | Police players | 1 |
| `{{doctor}}` | Doctor players | 1 |
| `{{villager}}` | Villagers | 5 |

The role counts must add up to the player count. Use 3–24 players.
Use at least one mafia player. Town must have more players than mafia at the start.
Police and doctor counts can be zero. More than one player can have each role.

For new full-history games, `allowSelfVoting: true` permits a day vote for the voter.
New games use prompt version `event-history-v4`, whose vote task follows this option. The default remains false.
Existing recordings retain their saved rules. This option does not change night targets.

<!-- rules:start -->
1. Players and roles

{{playerCount}} players: {{mafia}} mafia, {{detective}} police/detective, {{doctor}} doctor, {{villager}} villagers.
Mafia know each other. Only players who are still alive can act.

2. Team victory

Town wins when all mafia are eliminated. Mafia win when their count equals or exceeds the town count.
There is no day limit. Play continues until town or mafia wins.
A request budget can pause play without declaring a winner.

3. Day discussion and votes

Each day starts with discussion. Players then submit secret votes at the same time.
All votes are revealed together. Everyone sees exactly who voted for whom.
The full named voting history remains available on later turns.
The player with the most votes is eliminated. If the highest vote count is tied, nobody is eliminated.

4. Mafia preferences

At night, when more than one mafia survives, each privately points once to a living town player.
Each mafia chooses without seeing the other current choices.
The choices are shared with surviving mafia only after all mafia have pointed.
These preferences are nonbinding. They do not decide the final kill vote.
A single surviving mafia skips this step and votes directly.

5. Final night vote

After the preferences are shared, each mafia submits a secret vote to kill one living town player.
The mafia submit their final votes at the same time.
The target with the most votes is selected. A seeded random choice breaks a tie for the highest count.
Resolve this vote and any tie before checking doctor protection.

6. Police investigations

Each police/detective checks one other living player each night.
Only that police player gets the result: mafia or not mafia.
The result does not give the exact town role.
Each police player acts independently. Police and doctors do not know each other's identities.

7. Doctor protection

Each doctor secretly protects one living player each night, including themselves.
The doctor can protect the same player on consecutive nights.
If the mafia target is protected by any doctor, nobody dies.
Protection lasts for that night only. Each doctor acts independently.
Doctors remember their own choices. They receive no private confirmation of an attack.

8. Night resolution

All night actions resolve simultaneously, including actions submitted by a player killed that night.
The public hears only who died or that nobody died.

9. Information and limits

Roles are not revealed when a player dies or is eliminated.
Public announcements identify only who was eliminated, never their role.
There are no further powers, free-form private chat, or tools.
<!-- rules:end -->

Change only this file to edit the rules template. Regenerate the prompt pages after a change.
New games use the new text after the server restarts. Saved prompts and game rules do not change.

## Optional rules for new games

The engine applies these options only when you create a game. Saved games keep their rules.

- Opening phase: day (default), or an opening night before Day 1. The opening night
  uses the same mafia, police and doctor actions as later nights. It is stored as night 0.
- Vote abstention: off (default), or allowed. `{"target":null}` means no ballot.
  Abstaining players still count as living players. If everyone abstains, nobody is eliminated.
- Elimination threshold: most votes (default), or at least half of living players,
  rounded up. A player must also have the unique highest count. A tie eliminates nobody.

With abstention enabled, the vote instruction is:

> Vote for another living player or abstain. Return {"target":"player ID"} or {"target":null} to abstain.
