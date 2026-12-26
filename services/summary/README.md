# pi provider (summary/1)

A summary provider for `op service`: one report as `text/plain` in, one short line as `text/plain` out. Pulse shows these lines ([FEATURES.md](../../docs/FEATURES.md)).
It wraps [pi](https://pi.dev) with a model you choose, such as one on a local model server. The report text goes to that model. The prompt is in `run.sh`.

## Install

On the node that holds the topics, from a checkout of this repo. `<server>`, `<provider>` and `<model>` are yours:

```sh
mkdir -p ~/summary/pi
install -m 0755 services/summary/run.sh ~/summary/run.sh
cat > ~/summary/pi/models.json <<'JSON'
{"providers":{"<provider>":{"baseUrl":"http://<server>/v1","api":"openai-completions","apiKey":"none","models":[{"id":"<model>","reasoning":true,"contextWindow":262144,"maxTokens":4096}]}}}
JSON
```

## Register

```sh
op service add summary/1 --in text/plain --out text/plain --note "pi, local model" --max-input 1 --timeout 30 \
  --cmd $HOME/summary/run.sh --arg --pi --arg "$(command -v pi)" --arg --config --arg $HOME/summary/pi \
  --arg --model --arg <provider>/<model>
```

The shell expands `$HOME`; the command path must be absolute. Run it on the node's own machine: registration is local only.

## Check it

```sh
printf 'DONE review acme#7 abc123 no-blocking\n' > report.txt
op service test summary/1 report.txt
```

prints one line and exits 0. If pi refuses a flag, compare `pi --help`.

## Power door

- Another voice: write one line to a file and add `--arg --voice --arg <file>`. It replaces the default voice line only; the rules of the prompt stay. **Regenerate** in Pulse makes a topic's lines again with it.
- `op project set <name> --no-summary` keeps a project's reports from the service.
