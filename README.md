# gate

Runs a repo's checks on this machine, and merges only what passed. No GitHub Actions.

```sh
gate                 # test the current commit, merged with its base
gate pr              # test, then push and open a PR (extra flags go to gh pr create)
gate merge 39        # merge a PR, only if it passes with the latest base
```

`--base <branch>` picks another base. `--fresh` tests again even if these files already passed.

Exit codes: `0` passed, `1` a check failed, `2` gate couldn't run, `130` stopped.

## Install

Needs Go, `git` and a logged-in `gh`. Postgres and Redis are only for repos that ask for them.

```sh
go build -o ~/.local/bin/gate .
brew install postgresql@16 redis@8.2   # don't start them; gate runs its own
```

## Add a repo

Commit a `gate.toml`:

```toml
base = "dev"                     # default: GitHub's default branch
bases = ["dev"]                  # refuse merges into any other branch. Default: any
node = "24"                      # only if the repo has no .node-version or .nvmrc
jobs = 2                         # checks and shards at a time, in this order. Default: one per core

[setup]                          # runs first, in the clean copy
run = "uv venv -q --python 3.12 && uv pip install -q -r requirements.txt"

[services]
postgres = "16"                  # empty server, one database per check and shard. psql is on the PATH
redis = "8"                      # one empty server per check and shard

[env]                            # ${PGHOST} ${PGPORT} ${PGUSER} ${PGDATABASE} come from gate
                                 # with Redis: ${REDIS_HOST} ${REDIS_PORT}
TEST_DATABASE_URL = "postgresql+asyncpg://${PGUSER}@${PGHOST}:${PGPORT}/${PGDATABASE}"

[checks.test]                    # as many as you like
run = ".venv/bin/python -m pytest -q {files}"
files = "tests/test_*.py"        # shared between the shards
shards = 3                       # or put {shard} and {shards} in run
timeout = "10m"                  # default 20m

[checks.browser]
run = "pnpm test:e2e"
bases = ["main"]                 # only for merges into these branches

[merge]
method = "squash"                # default merge
into.main = "merge"              # another method for one branch
```

A repo with a `.node-version` or `.nvmrc` gets that Node, from nvm, fnm, mise, Homebrew or your `PATH`.

## What a pass means

- It tests the committed files **merged with the latest base**, in a separate clone. Uncommitted files and
  ignored ones, such as `.env`, aren't there.
- Each check and shard works in its own copy of the folder `setup` prepared.
- Checks get `PATH`, `HOME` and a few basics from your shell, never its secrets.
- Every check has to finish and exit `0`. A crash, a timeout or a file pattern that matches nothing is not a pass.
- A pass for one branch counts for another only if it ran every check that one needs.
- A pass belongs to those exact files. The same files aren't tested twice; any change is.
- One run at a time on this machine. Others wait.

The result goes on the commit in GitHub as the status `gate`.

## Limits

- Checks can still read your home folder, so only run code you trust. `gate merge` refuses PRs from forks.
- It tests on this machine's system. A Linux-only problem won't show on a Mac.
- GitHub doesn't enforce it. Someone can still press Merge on a red PR.
- Only runs started with `gate` queue. Other heavy work on the machine slows a run and can push it past a timeout.
- A process that moves itself to a new session (`setsid`) can outlive its check.

Logs are kept for 14 days in `~/Library/Caches/gate/logs`.
