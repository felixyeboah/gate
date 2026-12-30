# gate

`gate` is a command-line tool that runs a repo's tests, linters and builds on your own machine instead of on GitHub Actions. It pushes, opens or merges a pull request only if they all pass.

You list the checks in one file, `gate.toml`. They can be any commands in any language, and `gate` can give them a temporary Postgres and Redis. It then tests your commit merged with the latest base branch, in a clean copy of the repo, and puts the result on the commit in GitHub.

```console
$ gate --base main
acme/api  1dae9ac1 + main@54d275fa
  ✓ generated    14.9s
  ✓ alerts       20.9s
  ✓ vulnerabilities 41.7s
  ✓ lint         1m7.3s
  ✓ test         2m2.9s
passed in 2m6s
```

## Why use it

- **Less waiting.** There's no runner to wait for, and files that already passed aren't tested again.
- **No Actions minutes.** Checks still run when Actions is down or blocked by billing.
- **Safer merges.** What gets tested is the merged result. If the base branch moves during a run, `gate merge` tests again.
- **Failures you can look into.** The logs, the tools and the code are all on your machine.

| Full set of checks | GitHub Actions | `gate` | |
| --- | ---: | ---: | --- |
| Go API, PR | 11m30s | 2m14s | 5.1× faster |
| React site, PR | 10m12s | 2m27s | 4.2× faster |
| Online shop, PR | 17m54s | 5m40s | 3.2× faster |
| Go API, release | 5m12s | 2m06s | 2.5× faster |
| React site, release | 12m06s | 18m34s | 1.5× slower |

The last one runs over 1,000 browser tests, which GitHub spreads over many machines.

<sub>Three private projects, December 2026. GitHub: median of the last 20 successful runs of each kind. `gate`: a 10-core M5 Mac with 24 GB, median of three runs for the first two rows and one run for the rest. For the API and the site, GitHub also ran a few small jobs that `gate` doesn't.</sub>

`gate` runs on one machine and doesn't do scheduled jobs, deploys or stored secrets. See [Limits](#limits).

## Contents

- **Start:** [Quick start](#quick-start) · [Everyday use](#everyday-use) · [Moving off GitHub Actions](#moving-off-github-actions) · [With a coding agent](#with-a-coding-agent)
- **Set up checks:** [`gate.toml`](#gatetoml) · [What a check can use](#what-a-check-can-use) · [Examples](#examples) · [Making a run faster](#making-a-run-faster)
- **Understand it:** [What a pass means](#what-a-pass-means) · [How a run works](#how-a-run-works) · [When something goes wrong](#when-something-goes-wrong) · [Limits](#limits) · [Working on gate](#working-on-gate)

## Quick start

You need macOS or Linux, `git` 2.38 or later, and [`gh`](https://cli.github.com), logged in.

### Let your coding agent do it

Open the repo in your agent and say:

```text
Set up gate in this repo by following https://raw.githubusercontent.com/felixyeboah/gate/main/SETUP.md
```

It installs `gate`, works out the checks, gets them passing and opens a PR for you to look at. It leaves GitHub Actions on.

### Do it yourself

1. Install `gate`:

   ```sh
   curl -fsSL https://raw.githubusercontent.com/felixyeboah/gate/main/install.sh | sh
   ```

2. In the repo, make a branch and write a first `gate.toml`:

   ```sh
   gate init
   ```

3. Read it, add what's missing and commit it, because `gate` tests commits. Then run the checks:

   ```sh
   gate
   ```

4. When they pass, open the PR:

   ```sh
   gate pr
   ```

To update `gate`, run the install command again. With Go 1.27.5 or later, `go install github.com/felixyeboah/gate@latest` works too.

If your checks need Postgres or Redis, install them but don't start them. `gate` runs its own copies and stops them afterwards.

```sh
brew install postgresql@16 redis@8.2
```

## Everyday use

| Command | What it does |
| --- | --- |
| `gate init` | Writes a first `gate.toml` from the repo's own files. |
| `gate` | Tests the current commit, merged with its base branch. |
| `gate pr` | Does the same. If it passes, pushes the branch and opens a PR. |
| `gate merge 39` | Tests PR 39 with the latest base. If it passes, merges it. |

| Option | Works with | What it does |
| --- | --- | --- |
| `--base <branch>` | `gate`, `gate pr` | Uses another base branch. |
| `--fresh` | `gate`, `gate pr`, `gate merge` | Tests again, even if these files already passed. |
| `--only <checks>` | `gate` | Runs just these checks, such as `lint,test`. |
| `--hook` | `gate init` | Also runs `gate` before every `git push` from this clone. |
| `--version` | `gate` | Prints the version. |

They work from any folder or worktree of the repo. Only `gate init` changes your files. `gate --help` prints this list.

### Set up a repo

```sh
gate init
gate init --hook
```

- It reads `package.json`, `go.mod`, `Cargo.toml` and Python's `pyproject.toml` and `requirements.txt`, at the top of the repo or one folder down.
- From GitHub workflows that run on pull requests, it takes the Postgres, Redis and Node versions and the database addresses. It then lists the commands it didn't add.
- It adds [these rules](agents.md) for coding agents to `AGENTS.md` or `CLAUDE.md`.
- It never changes an existing `gate.toml`. With `--hook`, it adds only the hook if there is one.
- `git push --no-verify` skips the hook once.

### Fix one failing check

```sh
gate --only browser
```

- It runs the checks you name, even ones that are only for another branch.
- It's never a pass: nothing goes to GitHub, and `gate pr` and `gate merge` still run everything.
- If it fails, an earlier pass on the same files no longer counts.

### Open a PR

```sh
gate pr
gate pr --title "fix: keep the cart after sign-in" --body-file notes.md
gate pr --draft --fill
```

- Other options go to `gh pr create`. Without any, `gate` adds `--fill`, which takes the title and body from your commits.
- Nothing is pushed if a check fails.
- If the branch already has an open PR, `gate pr` updates it and prints its address.
- It never force-pushes. After a rebase, run `git push --force-with-lease` first.

### Merge a PR

```sh
gate merge 39
```

- If the base branch moves while the checks run, `gate` tests again with the new base before merging.
- Afterwards it confirms that GitHub merged exactly the files that were tested.
- It refuses drafts, closed PRs and PRs from forks.
- It doesn't delete the branch.

### Release from one branch to another

With `dev` as the working branch and `main` as production:

```sh
gh pr create --head dev --base main --title "release: …" --body "…"
gate merge 40
```

Give slow checks `bases = ["main"]` so they run only here.

### Exit codes

| Code | Meaning |
| --- | --- |
| `0` | Passed, and for `pr` and `merge`, the rest worked too. |
| `1` | A check failed. |
| `2` | `gate` couldn't do its job, such as a conflict or a mistake in `gate.toml`. |
| `130` | You stopped it. |

## Moving off GitHub Actions

`gate` doesn't read or change `.github/workflows`, so you can run both and compare.

1. Run `gate init`. Add the commands it lists that check something, and leave out the ones that install tools or upload results.
2. Run both for a few PRs. If a check passes in only one of them, find out why before you go on.
3. If the base branch's rules require checks from Actions, require the `gate` status instead. On a private repo, branch rules need a paid GitHub plan.
4. Turn the workflow off with `gh workflow disable <name>`. `gh workflow enable <name>` brings it back.

Keep the workflows that deploy, run on a schedule or need stored secrets.

## With a coding agent

`gate init` adds [a few rules](agents.md) to the repo, so that agents run `gate` before they open a PR and merge only when asked. With `gate init --hook`, the checks run on every push, even if an agent forgets.

Several agents can use `gate` at once, each in its own worktree. Their runs take turns.

## `gate.toml`

A misspelled key is an error, so a typo can't quietly drop a check.

### Top level

| Key | Default | Meaning |
| --- | --- | --- |
| `base` | the repo's default branch | The branch your work merges into. |
| `bases` | any | Refuse to test for or merge into any other branch. |
| `node` | your `PATH` | Node version, such as `"24"` or `"24.1"`. Only for repos with no `.node-version` or `.nvmrc`. |
| `jobs` | one per CPU core | How many checks and shards run at a time. They start in the order written. |

### `[setup]`

Runs once, before the checks. Every check starts from a copy of what it leaves behind.

| Key | Default | Meaning |
| --- | --- | --- |
| `run` | required | The command. |
| `timeout` | `"20m"` | Stop it after this long. |

### `[checks.<name>]`

One for each check. Names use lowercase letters, numbers, `-` and `_`.

| Key | Default | Meaning |
| --- | --- | --- |
| `run` | required | The command. |
| `timeout` | `"20m"` | Stop it after this long. Each shard gets the full time. |
| `bases` | all | Run only for merges into these branches. |
| `shards` | `1` | Split the check into this many parts that run at the same time. |
| `files` | none | A pattern such as `"tests/**/test_*.py"`. The matching committed files replace `{files}` in `run`. |

There are two ways to split a check:

- **By file.** Set `files` and put `{files}` in `run`. `gate` shares the files out by size, and each runs in exactly one shard.
- **By number.** Put `{shard}` and `{shards}` in `run`, for tools that split their own tests. Shard numbers start at 1.

### `[services]`

| Key | Meaning |
| --- | --- |
| `postgres` | Major version, such as `"16"`. One temporary server, with an empty database for each check and shard. |
| `redis` | Major version, such as `"8"`. An empty server for each check and shard. |

`setup` gets its own database too, so a migration it runs doesn't reach the checks. Run migrations in the check that needs them.

### `[env]`

Extra variables for `setup` and every check. `${NAME}` is filled in with any variable from [the list below](#what-a-check-can-use). A name that isn't there is an error.

### `[merge]`

| Key | Default | Meaning |
| --- | --- | --- |
| `method` | `"merge"` | `"merge"`, `"squash"` or `"rebase"`. |
| `into.<branch>` | `method` | Another method for merges into one branch. |

## What a check can use

Commands run in `bash` with `-euo pipefail`: the first failing line, unset variable or broken pipe fails the check. Use `'''` for several lines.

| Variable | When |
| --- | --- |
| `PATH`, `HOME`, `USER`, `LOGNAME`, `SHELL`, `LANG` | always, from your shell |
| `CI`, `GATE` | always, set to `true` |
| `TMPDIR` | always, an empty folder for this check |
| `PGHOST`, `PGPORT`, `PGUSER`, `PGDATABASE` | with `postgres` |
| `REDIS_HOST`, `REDIS_PORT` | with `redis` |

Nothing else from your shell gets through. Uncommitted and ignored files, such as `.env` and `node_modules`, aren't there either.

- **Postgres:** there's no password, `psql` and the other tools are on the `PATH`, and database names end in `_test`.
- **Node:** `gate` picks the newest installed version that fits, from nvm, fnm, mise, Homebrew or your `PATH`.
- **Ports:** checks run at the same time, so a server on a fixed port can clash with another. Ask the system for a free one.
- **Python:** use `.venv/bin/python -m pytest`, not `.venv/bin/pytest`. Scripts in `.venv/bin` point back at the folder `setup` ran in.

## Examples

### Python with Postgres

```toml
[setup]
run = "uv venv -q --python 3.12 && uv pip install -q -r requirements.txt"

[services]
postgres = "16"

[env]
TEST_DATABASE_URL = "postgresql+asyncpg://${PGUSER}@${PGHOST}:${PGPORT}/${PGDATABASE}"

[checks.test]
run = ".venv/bin/python -m pytest -q -p no:cacheprovider {files}"
files = "tests/test_*.py"
shards = 6
timeout = "15m"
```

### Go with Postgres and Redis

```toml
base = "dev"

[services]
postgres = "16"
redis = "8"

[env]
DATABASE_URL = "postgres://${PGUSER}@${PGHOST}:${PGPORT}/${PGDATABASE}?sslmode=disable"
REDIS_ADDR = "${REDIS_HOST}:${REDIS_PORT}"

[checks.test]
timeout = "30m"
run = '''
go run github.com/pressly/goose/v3/cmd/goose@v3.27.3 -dir ./db/migrations postgres "$DATABASE_URL" up
go test -race ./...
'''

[checks.generated]
run = '''
go generate ./...
git diff --exit-code
'''
```

### Node, with browser tests only for releases

```toml
base = "dev"
node = "24"
jobs = 3

[setup]
run = "pnpm install --frozen-lockfile"

[checks.lint]
run = "pnpm lint"

[checks.types]
run = "pnpm typecheck"

[checks.test]
run = "pnpm test"

[checks.browser]
bases = ["main"]
shards = 4
timeout = "40m"
run = '''
pnpm exec playwright install chromium
export PORT="$(node -e 'const s = require("net").createServer().listen(0, () => { console.log(s.address().port); s.close() })')"
pnpm test:e2e --shard={shard}/{shards}
'''

[merge]
method = "squash"
into.main = "merge"
```

## Making a run faster

- **Install once.** Put installs in `[setup]`. Every check starts from a copy of the result.
- **Put the slowest check first.** Checks start in the order written, so a slow one at the end can leave the rest of the machine idle.
- **Split slow checks, but not too far.** Every shard repeats the check's start-up. If a browser test needs a minute to build and start the app, eight shards spend eight minutes on that.
- **Lower `jobs` if checks time out.** Many test tools already use every core, so running several at once can slow them all down.
- **Keep release checks for releases.** Give them `bases = ["main"]`.
- **Fix one thing at a time.** `gate --only <check>` skips the rest.

## What a pass means

- **The merged result was tested.** `gate` tests your commit combined with the latest base, not the branch alone.
- **Every check finished and exited `0`.** A crash, a timeout or a `files` pattern that matches nothing is never a pass.
- **It belongs to those exact files.** The same files aren't tested twice. Any change is tested again.
- **It covers only what ran.** A pass for `dev` counts for `main` only if it ran every check `main` needs.

The result goes on the commit in GitHub as the status `gate`. If the commit isn't pushed yet, `gate` skips that.

## How a run works

```mermaid
flowchart TD
    A[Fetch the base branch] --> B[Merge it with your commit, away from your files]
    B --> C{Did these files pass already?}
    C -- yes --> P[Passed]
    C -- no --> D[Wait for any other run]
    D --> E[Make a clean clone, start the services]
    E --> F[Run setup]
    F --> G[Give each check and shard its own copy]
    G --> H[Run them, up to jobs at a time]
    H --> I[Stop everything, delete the clone]
    I --> J{Did every check pass?}
    J -- yes --> P
    J -- no --> X[Failed]
```

- One run at a time on a machine. Others print who they're waiting for.
- While checks run, a line shows which ones and for how long. Outside a terminal, `gate` prints it once a minute.
- A Mac stays awake until the run ends, as long as its lid is open.
- If one check fails, the others still finish, so you see every failure at once.
- Copies share disk space with the original on a Mac, so a large `node_modules` costs little.
- Stopping `gate` stops everything it started. If `gate` itself is killed, the next run clears what was left.

| Folder in `~/Library/Caches/gate` | What's in it |
| --- | --- |
| `logs` | The output of every check, by repo and run. Kept for 14 days. |
| `passes` | One small file for each pass. |
| `runs` | The run going on now. Empty otherwise. |

| Variable | What it changes |
| --- | --- |
| `GATE_HOME` | Where those folders go. |
| `GATE_POSTGRES_BIN`, `GATE_REDIS_BIN` | Where to look first for Postgres and Redis. |

## When something goes wrong

A failed check prints its last 40 lines and the path of its full log.

| Message | What to do |
| --- | --- |
| `not testing 3 uncommitted files` | Commit them if they should be tested. |
| `… conflicts with main in …` | Merge or rebase onto the base, fix the conflict and commit. |
| `no gate.toml in the commit being tested` | Run `gate init`, then commit `gate.toml`. |
| `can't tell how this repo is tested` | Write `gate.toml` by hand, starting from [an example](#examples). |
| `there's already a pre-push hook` | Add the line `gate` to that hook. |
| `unknown key "…"` | Fix the spelling in `gate.toml`. |
| `these checks only cover merges into dev, not main` | `bases` at the top of `gate.toml` leaves that branch out. |
| `checks.test.files matches nothing` | Fix the pattern. It starts at the top of the repo and sees only committed files. |
| `env.X uses ${Y}, which gate doesn't provide` | Use a name from [the list](#what-a-check-can-use), or add the service. |
| `no result after 20m0s` | Raise `timeout`, add `shards`, or look in the log for where it stuck. |
| `other work was using 60% of this machine's processor` | If a check ran out of time, run `gate` again when the machine is quieter, before you look for a bug. |
| `Postgres 16 isn't installed`, `Redis 8 isn't installed` | Install that version. Don't start it. |
| `Node 24 isn't installed` | `nvm install 24`, or the same in your version manager. |
| `waiting for owner/repo 1a2b3c4d` | Another run is going. This one starts when it ends. |
| `#39 just changed. Try again` | Someone pushed as you ran it. |
| `merged as …, but main changed in the last second` | It merged, with a change that wasn't tested alongside it. Pull the base branch and run `gate` there. |
| `no check called "…"` | `--only` takes the names in `gate.toml`, with commas between them. |
| `couldn't post the result to GitHub` | The result still stands. Check `gh auth status`. |

If a check passes in your folder but not in `gate`, it probably needs a file that isn't committed, a variable from your shell, or a port something else is using.

## Limits

- **Trust:** checks can read your home folder, so only run code you trust. Read a stranger's change before you test it.
- **System:** macOS and Linux, not Windows. Its own tests pass on both, but it's used every day only on a Mac. Checks run on your machine's system, so a Mac won't show a problem that only happens on Linux.
- **Merging elsewhere:** the Merge button on GitHub still works on a red PR, unless the branch's rules require the `gate` status.
- **Load:** other heavy work slows a run, and can push a check past its timeout. When a check fails, `gate` says so if other work used 30% or more of the processor meanwhile. It can't tell whether that was the cause, and it misses checks that end within a few seconds. On Linux the figure is rougher.
- **Sleep:** closing a laptop's lid still puts it to sleep. On Linux, `gate` doesn't prevent sleep at all.
- **Submodules:** they aren't fetched. A check that needs one has to fetch it.
- **Leftovers:** a process that moves itself to a new session (`setsid`) can outlive its check.
- **Not built in:** scheduled jobs, deploys and stored secrets.

## Working on gate

```sh
go test ./...    # needs Postgres 16 and Redis 8
gate pr          # gate tests itself
./release.sh v0.2.0    # from main, once it's merged
```

| File | What's in it |
| --- | --- |
| `main.go` | Commands, options and exit codes |
| `config.go` | Reading and checking `gate.toml` |
| `init.go`, `workflow.go`, `agents.md` | `gate init` and what it reads from GitHub workflows |
| `SETUP.md`, `install.sh` | What agents follow, and the installer |
| `git.go` | Merging without a checkout, and the clean clone |
| `run.go` | The run itself: setup, checks, shards, output |
| `process.go` | Starting, timing out and stopping commands |
| `progress.go` | The line that says what's running |
| `load.go` | Measuring what else the machine was doing |
| `system_darwin.go`, `system_other.go` | What differs between macOS and Linux |
| `server.go`, `postgres.go`, `redis.go` | Temporary services |
| `node.go` | Finding the right Node |
| `store.go` | Passes, logs and the one-run-at-a-time lock |
| `github.go` | Statuses, PRs and merging |
| `copy_darwin.go`, `copy_other.go` | Copying folders |

If a change means older passes shouldn't count, raise `passVersion` in `store.go`.

## Licence

[MIT](LICENSE)
