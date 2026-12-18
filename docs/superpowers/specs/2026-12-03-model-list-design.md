# Model pickers show only models an agent can use

Status: implemented in #67 (27f1528).

- Date: 2026-12-03
- Status: approved by the user ("ja, plane beides danach ein")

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
