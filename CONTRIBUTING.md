# Write clear text and code

Use the main ideas from [ASD-STE100](https://www.asd-ste100.org/assets/files/ASD-STE100_ISSUE9.pdf).
Use these ideas as a writing guide. Formal compliance is not required.
Keep technical names when a simpler word would change their meaning.

## Write for the reader

- Use common words and active verbs.
- Keep most sentences below 20–25 words.
- Put one instruction in each sentence.
- Keep one topic in each paragraph.
- Use the same name for the same thing.
- Define a technical term when the reader first needs it.
- Use numbered steps for a procedure.
- Use a table to compare settings or fields.
- State a result or action before its explanation.
- Remove repeated text when a short link is enough.

For example, use “Start the server. Open the local page.”
Avoid “Initialize the application and subsequently navigate to the interface.”

## Edit model prompts with care

The shared rules templates are [game-rules.md](experiment/prompts/game-rules.md) (Mafia) and [avalon-rules.md](experiment/prompts/avalon-rules.md) (Avalon). Both files must keep their `<!-- rules:start -->` and `<!-- rules:end -->` markers because `server/cmd/sociallens` loads them at startup.

- Do not edit accepted surveys, saved model responses, or frozen prompts.
- Do not add strategy advice while clarifying a task.
- Keep private results and public announcements as separate information events.
- When participant instructions or response schemas change in `server/cmd/sociallens/`, assign a new prompt version.
- Keep older prompt-version handling intact for saved recordings; never relabel an old recording with a new version.

## Format source code

- Keep one statement on each line.
- Use clear names for shared state and long-lived values.
- Add a short comment when timing, privacy, or persistence rules are hard to see.
- Explain why the code exists; do not repeat the code in a comment.

For Go code, run `gofmt -w .` inside `server/`.

For JavaScript/HTML/CSS assets in `experiment/`, use the pinned formatter when needed:

```sh
npx --yes prettier@3.6.2 --write "experiment/public/*.{js,html,css}" "experiment/scripts/*.mjs" "experiment/test/*.mjs" "experiment/package.json"
```

The formatter settings are in [`.prettierrc.json`](.prettierrc.json).

## Before a commit

Run the same offline checks as [`.github/workflows/test.yml`](.github/workflows/test.yml) (no API keys or model calls required):

1. Go engine tests:
   ```sh
   (cd server && go test ./...)
   ```
2. Node tests (`experiment/`):
   ```sh
   npm --prefix experiment test
   ```
3. Python tests (`analysis/` and `scripts/`) and syntax check:
   ```sh
   python3 -m unittest discover -s analysis -p "test_*.py" -v
   python3 -m unittest discover -s scripts -p "test_*.py" -v
   python3 -m compileall -q analysis scripts
   ```
4. Test changed browser screens with scripted demo runs (`--demo`).
5. Review `git status` and `git diff`. Keep recordings, credentials, `__pycache__/`, and local output out of commits.

Do not make live model requests just to check text or layout.
