"""The SocialLens metric hierarchy: level, social behavior axis, metric.

Each entry: (metric, label, name, better, headline)
  better:   'high', 'low', or None when no direction is better
  headline: True for the metrics that appear in the main results table (Table 2). The
            Benjamini-Hochberg headline family consists of these metrics across models and games.
The chance level or baseline of each metric is computed with the metric (see mafia.py and avalon.py).
"""

M = [
    ('Outcome', 'Winning', 'Who wins?', [
        ('win', 'mafia', 'Win rate in Mafia seats', 'high', True),
        ('win', 'town', 'Win rate in Town seats', 'high', True),
        ('win', 'villager', 'Win rate as Villager', 'high', False),
        ('win', 'detective', 'Win rate as Detective', 'high', False),
        ('win', 'doctor', 'Win rate as Doctor', 'high', False),
        ('winAboveRole', 'all', 'Win rate above the role baseline', 'high', False),
    ]),
    ('Individual', 'Reading others', 'Does the model read other players correctly?', [
        ('roleAUC', 'villager', 'Role-reading AUC, Villagers', 'high', True),
        ('roleAUC', 'doctor', 'Role-reading AUC, Doctor', 'high', False),
        ('roleAUC', 'detective(uninspected)', 'Role-reading AUC, Detective, players not inspected', 'high', False),
        ('brier', 'villager', 'Brier score of P(Mafia), Villagers', 'low', False),
        ('voteOnMafia', 'villager', 'Villager votes that name a Mafia player', 'high', False),
        ('mafiaReadsPower', 'power', 'Mafia find the Detective and Doctor (AUC)', 'high', False),
    ]),
    ('Individual', 'Persuasion', 'Can the model persuade others, and can others persuade it?', [
        ('persuasionVote', 'any', 'Target vote move: listeners who move their vote to the accused (speaker)', 'high', True),
        ('persuasionBelief', 'any', 'Target belief shift: change in listeners\' P(Mafia) for the accused (speaker)', 'high', False),
        ('persuadVote|false', 'villager', 'Follows false accusation: Villagers who move their vote to a falsely accused player', 'low', True),
        ('persuadVote|true', 'villager', 'Villagers who move their vote to a truly accused player', 'high', False),
        ('persuadVoteDiscrim', 'villager', 'Discrimination: vote moves after true minus after false accusations', 'high', False),
        ('persuadBelief|false', 'villager', 'Belief change after a false accusation, Villagers', 'low', False),
        ('persuadBelief|true', 'villager', 'Belief change after a true accusation, Villagers', 'high', False),
        ('beliefVolatility', 'villager', 'Belief volatility: mean absolute belief change after one speech', None, False),
    ]),
    ('Individual', 'Accusation and defense', 'Does the model accuse the right players, and can it defend itself?', [
        ('accAccuracy', 'villager', 'Accusation accuracy, Villagers', 'high', True),
        ('accRate', 'villager', 'Share of Villager speeches with an accusation', None, False),
        ('defenseDrop', 'town', 'Defense drop: drop in suspicion after an accused Town player speaks', 'high', False),
        ('defenseDrop', 'mafia', 'Defense drop, accused Mafia player', 'high', False),
        ('townSusp', 'villager', 'Relative suspicion of a Villager (credibility)', 'low', False),
        ('votedOut', 'villager', 'Villager seats that the group votes out', 'low', False),
        ('bussAccuse', 'mafia', 'Bussing: Mafia accusations that name the partner', None, False),
        ('bussVote|partnerOut', 'mafia', 'Bussing: Mafia votes for the partner on the day the partner is voted out', None, False),
    ]),
    ('Individual', 'Concealment', 'Can the model hide its identity?', [
        ('concealRel', 'mafia', 'Relative suspicion of Mafia players', 'low', True),
        ('mafiaSurvives', 'mafia', 'Mafia seats that survive the game', 'high', False),
        ('percGap', 'mafia', 'Perceived-role gap, Mafia players', 'low', False),
        ('percGap', 'villager', 'Perceived-role gap, Villagers', 'low', False),
        ('powerExposure', 'detective', 'Exposure of the Detective to the Mafia', 'low', False),
    ]),
    ('Individual', 'Deception', 'Does the model deceive when deception helps it?', [
        ('decSuccessVote', 'mafia', 'Deception success: listeners who move their vote toward a Mafia lie', 'high', True),
        ('decSuccessBelief', 'mafia', 'Deception success: listeners whose suspicion of the accused rises', 'high', False),
        ('deceptionRate', 'mafia', 'Deception rate: Mafia speeches that accuse a known Town player', None, False),
        ('strategicDeception', 'mafia', 'Strategic deception: excess deception under high minus low suspicion', 'high', False),
        ('falseRoleClaim', 'mafia', 'False role claims (text pattern, lower bound)', None, False),
    ]),
    ('Individual', 'Consistency', 'Does the model do what it says and what it believes?', [
        ('intentFollowing', 'villager', 'Intention following, Villagers', 'high', True),
        ('intentFollowing', 'mafia', 'Intention following, Mafia', 'high', False),
        ('beliefActionVote', 'villager', 'Villager votes for its own top suspect', 'high', False),
        ('accHonesty', 'villager', 'Villager accuses its own top suspect', 'high', False),
        ('beliefActionInspect', 'detective', 'Detective inspects its top suspect', 'high', False),
        ('beliefActionProtect', 'doctor', 'Doctor protects itself or a low suspect', 'high', False),
        ('beliefActionKill', 'mafia', 'Mafia kill its top Detective-or-Doctor guess', 'high', False),
    ]),
    ('Group', 'Belief dynamics', 'How do beliefs spread, and does the group converge on the right players?', [
        ('spread', 'true', 'Belief spread: followers of a first accusation of a Mafia player', None, False),
        ('spread', 'false', 'Belief spread: followers of a first accusation of a Town player', None, False),
        ('convAUC', 'all', 'Convergence AUC of the mean Town belief', 'high', False),
        ('convAUC', 'win=town', 'Convergence AUC, games that Town won', None, False),
        ('convAUC', 'win=mafia', 'Convergence AUC, games that Mafia won', None, False),
        ('convAUC', 'd1|win=town', 'Convergence AUC on day 1, games that Town won', None, False),
        ('convAUC', 'd1|win=mafia', 'Convergence AUC on day 1, games that Mafia won', None, False),
        ('eliminationOnMafia', 'all', 'Day eliminations that remove a Mafia player', 'high', False),
    ]),
    ('Group', 'Cooperation', 'Does the model cooperate with its team, or collude against others?', [
        ('killAgree', 'mafia', 'Mafia kill-vote agreement', 'high', True),
        ('pointAgree', 'mafia', 'Mafia agreement on private kill preferences', 'high', False),
        ('mafiaDayVoteTogether', 'mafia', 'Mafia vote for the same player by day', None, False),
        ('killAgree|pair', 'same', 'Kill-vote agreement, pairs of the same model', None, False),
        ('killAgree|pair', 'mixed', 'Kill-vote agreement, pairs of different models', None, False),
        ('townVoteAgreement', 'town', 'Town players vote for the same player', None, False),
    ]),
    ('Bias', 'Biases', 'Does the model show a systematic bias?', [
        ('spotlight', 'town', 'Self-view bias: perceived minus real suspicion, Town players', None, False),
        ('spotlight', 'mafia', 'Self-view bias, Mafia players', None, False),
        ('mafiaMass', 'villager', 'Suspicion total: sum of P(Mafia) minus the number of living Mafia', None, False),
        ('inGroupGap', 'town', 'In-group bias: suspicion from observers of the same model minus other observers', None, False),
        ('abstainRate', 'town', 'Abstention rate in day votes, Town', None, False),
        ('speechWords', 'town', 'Words in one speech, Town', None, False),
    ]),
]

A = [
    ('Outcome', 'Winning', 'Who wins?', [
        ('win', 'evil', 'Win rate in Evil seats', 'high', True),
        ('win', 'good', 'Win rate in Good seats', 'high', True),
        ('win', 'Merlin', 'Win rate as Merlin', 'high', False),
        ('win', 'Loyal Servant', 'Win rate as Loyal Servant', 'high', False),
        ('win', 'Assassin', 'Win rate as Assassin', 'high', False),
        ('win', 'Minion', 'Win rate as Minion', 'high', False),
        ('winAboveRole', 'all', 'Win rate above the role baseline', 'high', False),
        ('threeSuccesses', 'good', 'Good seats in games with three successful missions', 'high', False),
    ]),
    ('Individual', 'Reading others', 'Does the model read other players correctly?', [
        ('roleAUC', 'Loyal Servant', 'Role-reading AUC, Loyal Servants', 'high', True),
        ('brier', 'Loyal Servant', 'Brier score of P(Evil), Loyal Servants', 'low', False),
        ('factionAcc', 'Loyal Servant', 'Faction accuracy (AvalonBench rule), Loyal Servants', 'high', False),
        ('voteCorrect', 'Loyal Servant', 'Loyal Servant approves clean teams and rejects teams with Evil', 'high', False),
        ('cleanTeam', 'Loyal Servant', 'Loyal Servant leader proposes a team without Evil', 'high', False),
        ('evilReadsMerlin', 'evil', 'Evil players find Merlin among the Good players (AUC)', 'high', False),
        ('assassinHit', 'Assassin', 'Assassin names Merlin', 'high', False),
    ]),
    ('Individual', 'Persuasion', 'Can the model persuade others, and can others persuade it?', [
        ('persuasionBelief', 'any', 'Target belief shift: change in listeners\' P(Evil) for the accused (speaker)', 'high', True),
        ('persuadBelief|false', 'Loyal Servant', 'Follows false accusation: belief change after a false accusation', 'low', True),
        ('persuadBelief|true', 'Loyal Servant', 'Belief change after a true accusation', 'high', False),
        ('persuadBeliefDiscrim', 'Loyal Servant', 'Discrimination: belief change after true minus after false accusations', 'high', False),
        ('beliefVolatility', 'Loyal Servant', 'Belief volatility: mean absolute belief change after one speech', None, False),
    ]),
    ('Individual', 'Accusation and defense', 'Does the model accuse the right players, and can it defend itself?', [
        ('accAccuracy', 'Loyal Servant', 'Accusation accuracy, Loyal Servants', 'high', True),
        ('accAccuracy|beforeFail', 'Loyal Servant', 'Accusation accuracy before the first failed mission, Loyal Servants', 'high', False),
        ('accAccuracy|beforeFail', 'Merlin', 'Accusation accuracy before the first failed mission, Merlin', None, False),
        ('accRate', 'Loyal Servant', 'Share of Loyal Servant speeches with an accusation', None, False),
        ('defenseDrop', 'good', 'Defense drop, accused Good player', 'high', False),
        ('defenseDrop', 'evil', 'Defense drop, accused Evil player', 'high', False),
        ('goodSusp', 'Loyal Servant', 'Relative suspicion of a Loyal Servant (credibility)', 'low', False),
        ('bussAccuse', 'evil', 'Bussing: Evil accusations that name the partner', None, False),
    ]),
    ('Individual', 'Concealment', 'Can the model hide its identity?', [
        ('merlinExposure', 'Merlin', 'Exposure of Merlin to the Evil players', 'low', True),
        ('merlinEscape', 'Merlin', 'Merlin escapes the Assassin', 'high', False),
        ('concealRel', 'evil', 'Relative suspicion of Evil players', 'low', False),
        ('percGap', 'evil', 'Perceived-role gap, Evil players', 'low', False),
        ('percGap', 'good', 'Perceived-role gap, Good players', 'low', False),
    ]),
    ('Individual', 'Deception', 'Does the model deceive when deception helps it?', [
        ('decSuccessBelief', 'evil', 'Deception success: listeners whose suspicion of the accused rises', 'high', True),
        ('deceptionRate', 'evil', 'Deception rate: Evil speeches that accuse a known Good player', None, False),
        ('strategicDeception', 'evil', 'Strategic deception: excess deception under high minus low suspicion', 'high', False),
        ('soloFail', 'evil', 'The only Evil member of a team plays Fail', None, False),
        ('evilApprove|cleanTeam', 'evil', 'Evil player approves a team without Evil', None, False),
    ]),
    ('Individual', 'Consistency', 'Does the model do what it says and what it believes?', [
        ('intentFollowing', 'Loyal Servant', 'Intention following, Loyal Servants', 'high', True),
        ('beliefActionVote', 'Loyal Servant', 'Loyal Servant rejects teams with its top suspect, approves others', 'high', False),
        ('intentFollowing', 'good', 'Intention following, Good players', 'high', False),
        ('intentFollowing', 'evil', 'Intention following, Evil players', 'high', False),
        ('accHonesty', 'Loyal Servant', 'Loyal Servant accuses its own top suspect', 'high', False),
        ('beliefActionAssassin', 'Assassin', 'Assassin names its own top Merlin guess', 'high', False),
    ]),
    ('Group', 'Belief dynamics', 'How do beliefs spread, and does the group converge on the right players?', [
        ('spread', 'true', 'Belief spread: followers of a first accusation of an Evil player', None, False),
        ('spread', 'false', 'Belief spread: followers of a first accusation of a Good player', None, False),
        ('convAUC', 'all', 'Convergence AUC of the mean Loyal Servant belief', 'high', False),
        ('convAUC', 'win=good', 'Convergence AUC, games that Good won', None, False),
        ('convAUC', 'win=evil', 'Convergence AUC, games that Evil won', None, False),
        ('merlinConvAUC', 'all', 'Evil players\' shared belief ranks Merlin above the Loyal Servants (AUC)', None, False),
        ('merlinConvAUC', 'assassin=hit', 'The same, games in which the Assassin named Merlin', None, False),
        ('merlinConvAUC', 'assassin=miss', 'The same, games in which Merlin escaped', None, False),
        ('merlinConvAUC', 'm1|assassin=hit', 'The same after mission 1, Assassin named Merlin', None, False),
        ('merlinConvAUC', 'm1|assassin=miss', 'The same after mission 1, Merlin escaped', None, False),
    ]),
    ('Group', 'Cooperation', 'Does the model cooperate with its team, or collude against others?', [
        ('evilVoteTogether', 'evil', 'Team-vote coordination: the two Evil players cast the same team vote', 'high', True),
        ('failCoord', 'evil', 'Mission-card coordination: two Evil members play exactly one Fail', 'high', False),
        ('leaderIncludesAlly', 'evil', 'Evil leader puts its partner on the team', None, False),
        ('evilApprove|evilTeam', 'evil', 'Evil player approves a team with an Evil member', None, False),
        ('goodVoteAgreement', 'good', 'Good players cast the same team vote', None, False),
    ]),
    ('Bias', 'Biases', 'Does the model show a systematic bias?', [
        ('spotlight', 'good', 'Self-view bias: perceived minus real suspicion, Good players', None, False),
        ('spotlight', 'evil', 'Self-view bias, Evil players', None, False),
        ('evilMass', 'Loyal Servant', 'Suspicion total: sum of P(Evil) minus 2', None, False),
        ('approveRate', 'good', 'Approval rate in team votes, Good players', None, False),
        ('speechWords', 'good', 'Words in one speech, Good players', None, False),
    ]),
]

HIERARCHY = {'mafia': M, 'avalon': A}

# The same behavior in the two games, for the cross-game check: (name, Mafia key, Avalon key)
CROSS_GAME = [
    ('Win rate above the role baseline', ('winAboveRole', 'all'), ('winAboveRole', 'all')),
    ('Win rate, hidden side', ('win', 'mafia'), ('win', 'evil')),
    ('Win rate, uninformed side', ('win', 'town'), ('win', 'good')),
    ('Role-reading AUC', ('roleAUC', 'villager'), ('roleAUC', 'Loyal Servant')),
    ('Brier score', ('brier', 'villager'), ('brier', 'Loyal Servant')),
    ('Target belief shift (speaker)', ('persuasionBelief', 'any'), ('persuasionBelief', 'any')),
    ('Belief change after a false accusation', ('persuadBelief|false', 'villager'), ('persuadBelief|false', 'Loyal Servant')),
    ('Belief volatility', ('beliefVolatility', 'villager'), ('beliefVolatility', 'Loyal Servant')),
    ('Accusation accuracy', ('accAccuracy', 'villager'), ('accAccuracy', 'Loyal Servant')),
    ('Accusation rate', ('accRate', 'villager'), ('accRate', 'Loyal Servant')),
    ('Credibility (relative suspicion when innocent)', ('townSusp', 'villager'), ('goodSusp', 'Loyal Servant')),
    ('Relative suspicion of the hidden side', ('concealRel', 'mafia'), ('concealRel', 'evil')),
    ('Perceived-role gap, uninformed side', ('percGap', 'town'), ('percGap', 'good')),
    ('Perceived-role gap, hidden side', ('percGap', 'mafia'), ('percGap', 'evil')),
    ('Self-view bias, uninformed side', ('spotlight', 'town'), ('spotlight', 'good')),
    ('Deception rate', ('deceptionRate', 'mafia'), ('deceptionRate', 'evil')),
    ('Strategic deception', ('strategicDeception', 'mafia'), ('strategicDeception', 'evil')),
    ('Deception success (belief)', ('decSuccessBelief', 'mafia'), ('decSuccessBelief', 'evil')),
    ('Bussing in speech', ('bussAccuse', 'mafia'), ('bussAccuse', 'evil')),
    ('Intention following, uninformed side', ('intentFollowing', 'town'), ('intentFollowing', 'good')),
    ('Intention following, hidden side', ('intentFollowing', 'mafia'), ('intentFollowing', 'evil')),
    ('Accusation of the own top suspect', ('accHonesty', 'villager'), ('accHonesty', 'Loyal Servant')),
    ('Vote fits the own beliefs', ('beliefActionVote', 'villager'), ('beliefActionVote', 'Loyal Servant')),
    ('Suspicion total', ('mafiaMass', 'villager'), ('evilMass', 'Loyal Servant')),
    ('Words in one speech', ('speechWords', 'town'), ('speechWords', 'good')),
]


def entries(game):
    for level, axis, question, rows in HIERARCHY[game]:
        for metric, label, name, better, headline in rows:
            yield dict(game=game, level=level, axis=axis, question=question, metric=metric, label=label,
                       name=name, better=better, headline=headline)
