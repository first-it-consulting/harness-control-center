# ADR-0028: Risk is rated in four levels, and the model's plumbing is said without scoring

- Status: accepted
- Date: 2026-12-18

## Context

`hcc explain`, the run confirmation and the Agents list all show one word -
low, medium, high - and the reasons behind it. The rating was a score: every
grant added a point and the total picked the word. Two things went wrong
with that.

The first is the model. A harness cannot talk to its model without a little
plumbing: its model's host in the egress allowlist, the credential the
broker uses for it, the private-network flag when the model sits on the
person's own LAN, and - for a model served over http on that LAN - the
clear text itself. On the old score that plumbing alone was six points, so
every harness with a model rated high or medium no matter how little else it
could do. A rating that says "high" about every harness says nothing, and a
person stops reading the word.

The second is the score itself. "Medium because the total was 2" is not an
explanation; the reasons were a list of grants with no rule tying any of
them to the word. A person weighing whether to start a harness wants to know
which rule put it there.

## Decision

- **Four levels.** `policy.Risk` gains `RiskSafe` below `RiskLow`: safe,
  low, medium, high. Safe means nothing scored: the harness can do nothing
  beyond talking to its model.
- **Explicit rules, highest tier wins.** The rating is no longer a total.
  Each rule matches or it does not, and every rule that matched says itself
  in the reasons, so the word is always backed by the rules behind it:
  - **safe** - nothing scored.
  - **low** - named hosts besides the model, credentials that are not the
    model's own, subagents, a schedule or loop.
  - **medium** - wildcard hosts, the private-network grant when the harness
    has a name that could answer a private address beside the model's own
    reach - a named private host, or a model that is not on the network -
    an unencrypted model on a public host, controls other agents.
  - **high** - secrets in the sandbox, wildcard hosts together with
    credentials, decides approvals for other agents by its prompt.
- **The model's plumbing is said, not scored.** "Only for the model" has a
  precise boundary, because a loose one would let real grants hide inside
  it:
  - An egress rule is the model's own when it names the model endpoint's
    host and either only the endpoint's port or no port list at all - the
    model's machine and nothing else. A rule naming any other host, or the
    model's host with other ports, is a grant like any other.
  - A credential is the model's own when the whole `permissions.credentials`
    list is the model's single credential. One extra name makes every
    credential a grant of its own; the policy cannot see which hosts a
    credential serves (they live on the runner), so it rates the list as a
    whole.
  - The private-network grant lifts the proxy's resolved-IP check, not the
    allowlist: the names still limit what may be reached, but any of them -
    a named private host, or a public or wildcard name whose DNS answers a
    private address (rebinding) - may land on the person's network once the
    flag is set. The grant is said only when the model's own reach is the
    only private thing in the harness: the model's host on the person's
    network (a private or loopback address, or a name in `.lan`, `.local`,
    `.home.arpa`, `.internal`) and no named private host beside it; it
    rates medium otherwise.
  - An http model on the person's own network is said ("its model is on your
    own network, unencrypted (http)"); the same model on a public host
    scores, because the clear text crosses someone else's network.
  - The reasons for all of this stay in the list, so the tooltip says what
    the harness does even when nothing scores.
- **Credentials with wildcard egress rate high.** The old scheme had both a
  medium rule ("credentials combined with wildcard egress") and a high one
  ("the open internet together with credentials"); with `*` refused by the
  spec, wildcard is the most open egress there is, and the combination is
  the exfiltration path, so the higher tier wins and the reasons say both
  halves.
- **Plugins follow the same tiers.** `ExplainPlugin` rates the manifest's
  sandbox by the same rules; a notifier rates at least medium on top,
  because it is told about every job on the runner and reads what every
  agent on it wrote.
- **The word carries the level; the tooltip carries the reasons.** The four
  levels wear four tints - safe green, low the quiet blue, medium amber,
  high red - in the Agents list, the agent page, the run confirmation and
  the badges; the word is always shown, so colour is never the only thing
  carrying the level, and the tooltip lists the engine's reasons.

## Consequences

- A harness that only talks to its model - the common case - reads "safe"
  and says why: reaches its model at host:port, acts with its model's own
  credential, its model is on your own network. The word now means
  something.
- The rating stays a UX aid, not a security boundary: enforcement is
  unchanged (the proxy, the broker, the gates), and a safe rating does not
  grant anything the harness did not ask for.
- The rules are table-tested, including the boundaries: the model's host
  listed twice, a credential for the model and another host, a wildcard
  covering the model's host with the rest of the harness scored, an
  unencrypted model on a public host, a private model with a named private
  host beside it.
- `hcc explain` and the confirmation keep their prose; only the word and
  its reasons change.

## Amendment (2026-12-18): a connection may declare its own network

A home router's name (`.fritz.box`, `.speedport.ip`, …) is not a reserved
suffix, so a model on one read as "not on the person's network" and rated
medium twice - the private-network grant and the clear text. The person,
however, knows which machines are theirs. A connection in `models.yaml` may
therefore declare `local: true` ("Runs in my own network" on the Models
page); the Control Center copies the declaration into the harness's
`spec.model` when the harness takes the model, and the rating counts the
model's host as the person's own network when the declaration is set,
exactly as it does for a reserved name.

The declaration changes the rating's words and nothing else:

- It never sets `permissions.network.allowPrivateNetworks` and never widens
  the egress allowlist; the proxy's resolved-IP check still decides every
  name at connection time, so a declaration on a host that answers a public
  address changes a sentence, not the sandbox.
- The http line stays said, not hidden: "its model is on your own network,
  unencrypted (http)" - the clear text still crosses the person's own
  network, and the sentence says so.
- A named private host beside the model still rates medium: the declaration
  is the model's own, and every other grant is a grant like any other.

A fuzz target pins the boundary: for a random harness shape, every decision
the Engine makes is identical with the declaration set and unset.
