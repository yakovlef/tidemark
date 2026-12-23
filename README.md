# tidemark

Searchable memory from the history your AI agents already wrote.

Every Claude Code session starts from zero. The agent doesn't know that last month you already fixed the same flaky test, picked a library and rejected two others, or found out why the deploy breaks on Fridays. All of that is on your disk, in `~/.claude/projects`, and nobody can search it.

tidemark indexes that history locally and gives your agent a search tool for it.

## What you get

- **The agent remembers past work.** Ask "how did we fix the webhook retries last time?" and it finds the session, reads the turn and carries on from there.
- **Less re-explaining.** Decisions, errors and commands from old sessions come back on their own, so you don't paste context into every new chat.
- **Fast and local.** SQLite full-text search with BM25 ranking. No vectors, no cloud, no API keys. A search over a few thousand turns takes milliseconds.
- **Secrets stay out.** API keys, tokens, passwords and connection strings are masked before anything is written to the index.

## Quick start

Download a binary for macOS, Linux or Windows from [Releases](https://github.com/yakovlef/tidemark/releases) and put it on your `PATH`. The macOS binary is not signed; if macOS blocks it, run `xattr -d com.apple.quarantine tidemark`.

Or build it with Go 1.26+:

```sh
go install github.com/yakovlef/tidemark/cmd/tidemark@latest
```

Then:

```sh
tidemark init
claude mcp add tidemark -- tidemark mcp
```

`init` creates the config, finds your Claude Code history and builds the index. The last line connects tidemark to Claude Code. Now just ask the agent about earlier work:

> what did we decide about retries in the payment webhook?

The agent calls `search`, then `get` to read the matching turn. The index is brought up to date before every search, so there is nothing to run by hand.

## Search from the terminal

```sh
tidemark search webhook retry
tidemark search "connection refused" --project ~/code/shop --since 2026-10-01
tidemark search migration -n 3 --json
```

```
1. Fix webhook retries
   ~/code/shop · 2026-10-14 16:02 · claudecode
   …retry with backoff only on 5xx, a 4xx means the payload is wrong and retrying won't help…
   id 3f9c…
```

## Session start context

```sh
tidemark init --install claude
```

Adds a `SessionStart` hook to `~/.claude/settings.json` (`$CLAUDE_CONFIG_DIR/settings.json` if set). Each new Claude Code session then starts with the titles of the last 5 sessions and the current notes of the same project, so the agent knows what to look up with `search` and `get`. Other settings and hooks are kept, and running it twice changes nothing. To see the text yourself, run `tidemark context` in a project folder.

## Notes

Ask the agent to remember something ("remember that thumbnails use the Inter font") and it saves a note with the `note` tool. Or do it yourself:

```sh
tidemark note "thumbnails use the Inter font" --vault youtube --tags design
tidemark notes --vault youtube
tidemark note "thumbnails use the Manrope font" --replaces <id>
```

A note belongs to the folder it was saved in, ranks above history in search and appears in the session start context. A replaced note stays searchable, ranks below current ones and shows what replaced it. Secrets are masked as everywhere else.

## Commands

| Command | What it does |
|---------|--------------|
| `tidemark init` | create the config, find sources, run the first sync (`--install claude` adds the start hook) |
| `tidemark sync` | index new and changed sessions (`--reindex` rebuilds everything) |
| `tidemark context` | print recent sessions and notes of the current project for the start hook (`--project`) |
| `tidemark note <text>` | save a note and print its id (`--vault`, `--tags`, `--replaces`) |
| `tidemark notes` | list current notes; `--vault`, `--project`, `--all`, `--json`, `--delete ID` |
| `tidemark search <query>` | search; flags `-n`, `--project`, `--since`, `--source`, `--json` |
| `tidemark mcp` | run the MCP server (stdin/stdout) with the `search`, `get` and `note` tools |
| `tidemark doctor` | check config, redaction, database and sources |
| `tidemark version` | print the version |

## Other agents

Any MCP client can use the server. For Codex, add to `~/.codex/config.toml`:

```toml
[mcp_servers.tidemark]
command = "tidemark"
args = ["mcp"]
```

v0.1 indexes Claude Code history only. Codex sessions come in v0.2.

## Privacy

- Everything stays on your machine. tidemark makes no network calls.
- Secrets are masked with [gitleaks](https://github.com/gitleaks/gitleaks) rules plus built-in rules for env files and connection strings, before indexing.
- Add your own patterns in `~/.config/tidemark/config.toml`:

  ```toml
  [redact]
  patterns = ['acme-\w+']
  ```

- The index lives in `~/.local/share/tidemark/tidemark.db`. `tidemark sync` rebuilds the history part if you delete it, but notes live only there and would be lost.
- Results from the session you are in right now are skipped, so a search never finds itself.

## Paths

| What | Default | Override |
|------|---------|----------|
| config | `~/.config/tidemark/config.toml` | `TIDEMARK_CONFIG_DIR` |
| index | `~/.local/share/tidemark/tidemark.db` | `TIDEMARK_DATA_DIR` |
| Claude Code history | `~/.claude/projects` | `CLAUDE_CONFIG_DIR` |

## Roadmap

- **v0.2**: Codex source, background sync, notes, session context injected at start
- **v0.3**: LLM-written session cards, public eval with baselines

Details in the [spec](docs/spec.md) and [design decisions](docs/decisions.md).

## License

MIT
