# Model pickers show only models an agent can use

Status: implemented in #67 (27f1528).

- Date: 2026-12-03
- Status: approved by the user ("ja, plane beides danach ein"). The metadata
  filter is superseded - see "Superseded" below.

## Why

mlx-server lists `Runpod/FLUX.2-klein-4B-mflux-4bit`, an image model, in the
Home and harness model pickers. The user rejected guessing by name ("eine
Namens-Heuristik ist schwer. Woher weißt du in zukunft was was ist?").

## Approaches

1. Name heuristic: rejected by the user.
2. **Server metadata where it exists + a hide list the user keeps (picked).**
3. Probe each model with a tiny chat call: slow, costs tokens; rejected.

## Design

- **Metadata:** when listing a connection's models, the Control Center reads
  the type where the server reports it and drops models that are clearly
  not chat models:
  - LiteLLM `/model/info`: `model_info.mode` other than `chat`/`completion`
    (e.g. `image_generation`, `embedding`, `audio_transcription`).
  - Ollama `/api/show`: `capabilities` without `completion`.
  - OpenRouter `/models`: `architecture.output_modalities` without `text`.
  - Anything unknown or missing: keep the model (never hide by guess).
  Fetching is best effort with the existing timeouts; a failing metadata call
  keeps the plain list.
- **Hide list:** Settings > Connections > a connection > "Models": the
  fetched list with a "Hide" toggle per model (and the ones metadata dropped,
  shown greyed with the reason "the server says this is an image model",
  unhideable). Stored in the connection's config as `hiddenModels: [..]`.
  Hidden models vanish from every picker (Home, harness form); a harness that
  already uses one keeps working and its form shows the name with "(hidden)".
- Free text entry of a model name stays possible (servers that list
  nothing).

## Left to the builder

Where the metadata calls live, caching (per connection, a few minutes), exact
copy.

## Superseded (2026-12-19)

The metadata filter above is removed. Every model the server lists (sane id,
deduplicated, capped as before) is shown and offered, and no extra metadata
calls are made - no `/model/info`, no `/api/show`, no OpenRouter lookup. The
only metadata left is the "capabilities" word the `/v1/models` listing already
carries, shown as a small muted chip beside the name ("image", "audio" …); it
never hides or switches anything.

The hide list stays (`hiddenModels` in the connection's config) but is owned
by the Models tab: a "Show in model picker" switch per row that saves at once.
A hidden model the server no longer lists wears a quiet "no longer offered"
row whose switch cleans it up. The Edit connection dialog's "Models" section
(Show models, the list, "Not chat models") is gone; the dialog keeps type,
URL, own-network, auth and Advanced, and saving a connection round-trips the
hide list untouched. The pickers (Home, harness form) offer exactly the shown
models, plus a model an agent already uses even if it is hidden.

Why: the kept/dropped machinery this design introduced is where the reported
blank rows appeared, and an investigation (2026-12-19) could not attribute
them to any provider answer the current code accepts - the filter's
transient reclassification (the same models moving between "offered" and
"not chat models" as the metadata cache turned over) was the observable
confusion. Showing everything the server lists and letting the person switch
what they want is the simpler, more honest rule.
