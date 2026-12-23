# Writing a task

A task tells the sandbox which commit to start from, what a patch may touch, how to run the project and which checks decide. Whoever writes it is trusted. The patch is not.

`bash run init -repo ../project -image python:3.14-alpine -allow src -dir ../project-task` writes a starter pair of files with the current commit and the image digest filled in. Its only check fails until you replace it. Keep the directory outside the repository.

## task.json

| Field | Meaning |
|---|---|
| `source.repo`, `source.commit` | Local Git repository and full commit id. Only committed blobs are read, and each one is verified against its id. |
| `source.fetch` or `source.project` | Optional. An https URL that serves the pinned commit, or a bundled directory to commit. |
| `image` | Toolchain as `name@sha256:…`. Dependencies must already be inside, because nothing can be downloaded later. |
| `allow` | Directories or exact files a patch may change. |
| `protect` | Paths that stay closed even inside `allow`. Test, CI, build and dependency file names are always protected. |
| `allow_add_remove` | Permit new and deleted files inside `allow`. Off by default. |
| `env` | Extra variables for commands. Nothing is inherited from your shell. |
| `build`, `test` | Commands as argument arrays, no shell. `build` runs in both stages. `test` runs the project's own suite in the first stage only. |
| `checks` | Path to the checks file. It is refused if the snapshot contains a copy. |
| `limits` | Per stage: `cpu_millis`, `memory_mib`, `disk_mib`, `pids`, `stage_seconds`, `command_seconds`, `output_kib`, `exec`. Disk is memory-backed and counts toward memory. Set `exec` for compiled languages. |

Commands start in the checkout. `/work/out`, `$HOME` and `$TMPDIR` are writable. The rest of the filesystem is read-only.

## checks.json

```json
{
  "drivers": { "sandbox_checks/main.go": "_drivers/ordinal.go" },
  "prepare": [["go", "build", "-o", "/work/out/ordinal", "./sandbox_checks"]],
  "cases": [
    { "name": "negative teens keep th", "argv": ["/work/out/ordinal", "-11"], "want": "-11th\n" }
  ]
}
```

- `cases` run one command each. Standard output and the exit code (`exit`, default 0) must match exactly. `stdin` is optional.
- `drivers` are small programs for libraries that have no command line. They print what the library returned. **Never put an expected value in a driver**, because it runs next to the patched code.
- `prepare` compiles drivers after the project build.

Good checks include the reported case, its neighbors and behavior that must not change. See [more-itertools](../tasks/more-itertools/checks.json) (Python) and [go-humanize](../tasks/go-humanize/checks.json) (Go).

## Accepted diffs

Output of `git diff --no-ext-diff --no-textconv`, or a plain unified diff with `a/` and `b/` prefixes. UTF-8 with LF endings, up to 1 MiB. Renames, copies, mode changes, symlinks, submodules, binary data, hidden names, spaces in names and mail headers are refused with a line number. The error never repeats diff contents.

Hunks must match at their exact position. There is no fuzz. When the diff has an `index` line, the old and new Git object ids must match too, so a stale base cannot apply by luck.

## In CI

`bash run check -task FILE -patch change.diff -json` prints the report and exits with:

| Code | Meaning |
|---:|---|
| 0 | Every check passed. A person decides next. |
| 1 | The patch ran and failed, timed out or was stopped. |
| 2 | Bad options or task file. |
| 3 | Refused before launch. Nothing ran. |
| 4 | Engine, image or cleanup problem. No verdict. |

Run the tool from a trusted checkout, never from the branch under review.
