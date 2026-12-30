# Set up gate in a repo

Instructions for a coding agent. `gate` runs a repo's checks on this machine instead of on GitHub Actions, and opens or merges a PR only if they pass. Follow the steps in order, from inside the repo you were asked to set up.

**Ask the user before you:** merge anything, turn off a GitHub workflow, change branch rules, install system software other than `gate`, or leave out a check that GitHub runs today.

## 1. Check the machine

`gate` needs macOS or Linux, `git` 2.38 or later, and `gh`. The repo's `origin` has to be on GitHub.

```sh
git --version; gh auth status; git remote get-url origin
```

If `gh` isn't logged in, ask the user to run `gh auth login`. You can't do that for them.

## 2. Install gate

```sh
curl -fsSL https://raw.githubusercontent.com/felixyeboah/gate/main/install.sh | sh
gate --version
```

It goes in `~/.local/bin`. If that isn't on the `PATH`, call it as `~/.local/bin/gate` and tell the user which line to add to their shell's settings.

## 3. Write gate.toml

Start from the default branch, without disturbing uncommitted work. If there is any, use a new worktree.

```sh
git fetch origin && git remote set-head origin --auto
git switch --no-track -c add-gate origin/HEAD
gate init
```

`gate init` writes a first `gate.toml` and adds rules for coding agents to `AGENTS.md` or `CLAUDE.md`. It then lists what GitHub Actions runs that it didn't add. Finish the file:

- **Go through that list.** Add every command that checks something. Skip the ones that install tools, wait for a database, upload results or deploy.
- **Read how the tests start.** If they need a database, set `[services]` and `[env]`. Checks see no variables from the shell and no `.env`, so put harmless test values in `[env]`. Never put a real secret there.
- **If `gate init` couldn't tell how the repo is tested,** write the file from the README, the scripts and the workflows.

Every setting is in [the README](https://github.com/felixyeboah/gate#gatetoml), with full examples for Python, Go and Node.

## 4. Make it pass

`gate` tests commits, so commit before each run.

```sh
git add gate.toml AGENTS.md    # or CLAUDE.md, whichever gate init changed
git commit -m "ci: run checks with gate"
gate
```

A run can take many minutes. Use a long timeout, or run it in the background. For each failure, read the log it names:

| Cause | What to do |
| --- | --- |
| A missing variable, service, file or tool | Fix `gate.toml`, or ask the user to install the tool. |
| It fails the same way without `gate` | The repo was already broken. Tell the user; don't hide it. |
| It passes alone but not with the others | Give it its own port or folder, or lower `jobs`. |
| It ran out of time | Raise `timeout`, or split it with `shards`. |

`gate --only <check>` runs one check while you fix it. Don't remove or weaken a check to get a pass.

## 5. Open the PR

```sh
gate pr --title "ci: run checks with gate" --body "Runs this repo's checks locally with gate. GitHub Actions is unchanged."
```

## 6. Tell the user

- The PR's address, and which checks run and how long they took.
- Anything GitHub runs that `gate` doesn't, and why.
- What they can choose next: merge with `gate merge <number>`, run `gate` before every push with `gate init --hook`, or [turn off GitHub Actions](https://github.com/felixyeboah/gate#moving-off-github-actions).

From then on, follow the rules `gate init` added to the repo.
