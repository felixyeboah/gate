Run checks with `gate`, not GitHub Actions. It tests commits, so commit first.

- To fix one failing check, use `gate --only <check>`. It never counts as a pass.
- To open or update a PR, use `gate pr --title "…" --body-file <file>`.
- To merge a PR, use `gate merge <number>`, and only when asked.
- Exit code 1 means a check failed: read the log whose path it prints. 2 means `gate` couldn't run: read the message.
- A run can take many minutes and wait for another one first. Don't stop it for being quiet.
- If it says other work was using the processor and a check timed out, run it again before changing code.
- Never remove or weaken a check in `gate.toml` to get a pass.
